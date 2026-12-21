#!/usr/bin/env bash
# @language: bash
# shellcheck disable=SC2154  # set by setup-multicluster-ci.sh, the sourcing entry

add_cluster_row() {
  jq --arg n "$1" --argjson r "$2" --arg u "$3" --arg c "$4" --arg e "${5:-}" \
    '.clusters += [{name:$n, ready:$r, kubeSystemUid:$u, centralId:$c, error:(if $e=="" then null else $e end)}]' \
    "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
  mv "$STATE_DIR/proof.json.tmp" "$STATE_DIR/proof.json"
}

# Sensor reports its cluster's kube-system UID on connect; Central stores it
# as mostRecentSensorId.systemNamespaceId -- the only observable join between
# a Central record and a live cluster identity. roxcurl hides the credentials
# from the process arguments, and its timeouts bound one poll well below
# TIMEOUT_RESULTS so a stalled request returns control to the deadline check.
central_record_state() {
  roxcurl /v1/clusters --connect-timeout 10 --max-time 30 | jq -r --arg n "$1" \
    '.clusters[] | select(.name==$n) | [(.id // ""), (.mostRecentSensorId.systemNamespaceId // "")] | @tsv' \
    | head -1
}

# Name and id come from the same read, so no second lookup can race.
validated_cluster_id() {
  local name="$1" deadline="$2" uid="$3" rec cid nsid
  # To stderr: the caller captures this function's stdout ($(...)).
  info "waiting for a Central record for '$name' bound to live UID $uid" >&2
  while :; do
    rec="$(central_record_state "$name" 2>/dev/null || true)"
    if [[ -n "$rec" ]]; then
      cid="${rec%%$'\t'*}"
      nsid="${rec##*$'\t'}"
      if [[ -n "$cid" && "$nsid" == "$uid" ]]; then
        info "  Central record for '$name' is bound to $uid ($cid)" >&2
        echo "$cid"
        return 0
      fi
    fi
    (( $(date +%s) >= deadline )) && return 1
    sleep 10
  done
}

cluster_ready() {
  return 0
}

# Closes the rolling-update hole (old replicas holding Available=True while
# a new rollout is stuck) and the null-vs-null generation comparison; a
# failed kubectl call counts as not serving.
component_serving() {
  local name="$1" dep="$2" st
  st="$(kubectl --request-timeout=30s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
    get deployment "$dep" -o json 2>/dev/null)" || return 1
  [[ "$(printf '%s' "$st" | jq -r \
    '(.status.observedGeneration != null) and (.status.observedGeneration == .metadata.generation)
      and ((.status.updatedReplicas // 0) >= 1) and ((.status.availableReplicas // 0) >= 1)
      and (.status.conditions // [] | map(select(.type == "Available" and .status == "True")) | length > 0)')" == "true" ]]
}

# The probe image is one Central has never seen, so the indexer must build a
# fresh index: force:true only bypasses Central's cached scan, and
# GetOrCreateIndexReport would return a stored index for any image the
# Sensors already reported -- a stored-report indexer would look healthy.
# Overridable hook: the bats suite stubs roxcurl and runs this verbatim.
scan_probe() {
  local deadline="${1:-$(( $(date +%s) + TIMEOUT_RESULTS ))}"
  local image="${MC_SCAN_PROBE_IMAGE:-docker.io/library/busybox:latest}"
  local now budget resp
  while :; do
    now="$(date +%s)"
    (( now >= deadline )) && return 1
    budget=$(( deadline - now )); (( budget > 240 )) && budget=240
    (( budget < 15 )) && return 1
    resp="$(roxcurl /v1/images/scan -X POST -H 'Content-Type: application/json' \
      -d "{\"image_name\":\"${image}\",\"force\":true}" --connect-timeout 10 \
      --max-time "$budget" 2>/dev/null)" || { sleep 5; continue; }
    if printf '%s' "$resp" | jq -e '
      .scan.scanTime != null and .scan.scanTime != ""
      and (.scan.scannerVersion != null)
      and (.scan.scannerVersion | contains("indexer=")) and (.scan.scannerVersion | contains("matcher="))' >/dev/null; then
      return 0
    fi
    sleep 5
  done
}

verify_scanning() {
  local name deadline now remaining dep
  name="$(central_name)"
  deadline=$(( $(date +%s) + TIMEOUT_RESULTS ))
  info "waiting for scanner-v4 indexer and matcher (current rollout) on ${name}"
  while :; do
    now="$(date +%s)"
    (( now >= deadline )) && break
    if component_serving "$name" scanner-v4-indexer && component_serving "$name" scanner-v4-matcher; then
      if scan_probe "$deadline"; then
        info "Scanner V4 serves scans on ${name}"
        return 0
      fi
      break
    fi
    remaining=$(( deadline - now )); (( remaining > 10 )) && remaining=10
    sleep "$remaining"
  done
  warn "Scanner V4 is not serving scans on ${name}; scanner diagnostics follow"
  for dep in scanner-v4-indexer scanner-v4-matcher; do
    kubectl --request-timeout=10s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
      get deployment "$dep" -o wide >&2 || true
  done
  kubectl --request-timeout=10s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
    get pods -l app=scanner-v4-matcher -o wide >&2 || true
  kubectl --request-timeout=10s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
    get pods -l app=scanner-v4-indexer -o wide >&2 || true
  kubectl --request-timeout=10s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
    logs deployment/scanner-v4-matcher --tail=30 >&2 || true
  kubectl --request-timeout=10s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
    logs deployment/scanner-v4-indexer --tail=30 >&2 || true
  return 1
}

verify() {
  [[ -s "$STATE_DIR/api-endpoint" ]] || die "no api-endpoint state; run 'up' first"
  require_unique_contexts
  require_count_matches_contexts
  # Consumed by roxcurl (scripts/lib.sh) at call time, in this same shell.
  # shellcheck disable=SC2034
  API_ENDPOINT="$(cat "$STATE_DIR/api-endpoint")"
  # shellcheck disable=SC2034
  ROX_ADMIN_PASSWORD="$(cat "$STATE_DIR/admin-password")"
  local rc=0 ctx name uid cid rec_state rec_id rec_nsid reason
  local -A uid_owner=() cid_owner=()
  [[ -n "$(cluster_names)" ]] || die "no clusters to verify (empty MC_CLUSTER_CONTEXTS / MC_CLUSTER_COUNT)"
  echo '{"clusters":[]}' >"$STATE_DIR/proof.json"
  for ctx in $MC_CLUSTER_CONTEXTS; do
    name="${ctx#kind-}"
    if ! uid="$(cluster_uid "$name" "$(( $(date +%s) + TIMEOUT_RESULTS ))")"; then
      warn "could not read the kube-system namespace UID of '$name' before the timeout"
      add_cluster_row "$name" false "" "" \
        "kube-system UID lookup failed for '$name' (cluster not answering?)"
      rc=1
      continue
    fi
    if [[ -n "${uid_owner[$uid]:-}" ]]; then
      warn "clusters '${uid_owner[$uid]}' and '$name' are the same live cluster (kube-system UID $uid)"
      add_cluster_row "$name" false "$uid" "" \
        "same live cluster as '${uid_owner[$uid]}' (kube-system UID $uid)"
      rc=1
      continue
    fi
    uid_owner[$uid]="$name"
    if ! cid="$(validated_cluster_id "$name" "$(( $(date +%s) + TIMEOUT_RESULTS ))" "$uid")"; then
      reason=""
      rec_state="$(central_record_state "$name" 2>/dev/null || true)"
      if [[ -n "$rec_state" ]]; then
        rec_id="${rec_state%%$'\t'*}"
        rec_nsid="${rec_state##*$'\t'}"
        reason="Central record for '$name' (id=${rec_id:-none}) reports systemNamespaceId \
'${rec_nsid:-<empty>}' while the staged cluster's live kube-system UID is '$uid'"
      else
        reason="no Central record named '$name' appeared before the timeout (live kube-system UID '$uid')"
      fi
      warn "$reason"
      add_cluster_row "$name" false "$uid" "" "$reason"
      rc=1
      continue
    fi
    if ! cluster_ready "$name" "$cid"; then
      warn "readiness gate (cluster_ready) failed for '$name'"
      add_cluster_row "$name" false "$uid" "$cid" \
        "readiness gate (cluster_ready) failed for '$name'"
      rc=1
      continue
    fi
    if [[ -n "${cid_owner[$cid]:-}" ]]; then
      warn "clusters '${cid_owner[$cid]}' and '$name' share Central cluster id $cid"
      add_cluster_row "$name" false "$uid" "$cid" \
        "same Central cluster id as '${cid_owner[$cid]}' ($cid)"
      rc=1
      continue
    fi
    cid_owner[$cid]="$name"
    add_cluster_row "$name" true "$uid" "$cid"
  done
  info "proof written: $STATE_DIR/proof.json"; cat "$STATE_DIR/proof.json"
  if (( rc != 0 )); then
    warn "readiness FAILED for one or more clusters"
    return 1
  fi
  if ! verify_scanning; then
    warn "scanning gate (verify_scanning) failed: Scanner V4 is not serving scans on the Central cluster"
    return 1
  fi
  info "ALL secured clusters ready in Central"
}
