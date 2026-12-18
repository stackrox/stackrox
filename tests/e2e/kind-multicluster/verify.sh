#!/usr/bin/env bash
# @language: bash
#
# Readiness verification for the multi-cluster kind-ocp e2e framework: every
# staged cluster must be registered in Central AND bound to its live
# identity, recorded in $STATE_DIR/proof.json. Sourced by
# setup-multicluster-ci.sh (never executed directly); the MC_*, WORK and
# STATE_DIR variables are set by that entry before this file is sourced.
# shellcheck disable=SC2154  # set by setup-multicluster-ci.sh, the sourcing entry

add_cluster_row() {
  jq --arg n "$1" --argjson r "$2" --arg u "$3" --arg c "$4" --arg e "${5:-}" \
    '.clusters += [{name:$n, ready:$r, kubeSystemUid:$u, centralId:$c, error:(if $e=="" then null else $e end)}]' \
    "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
  mv "$STATE_DIR/proof.json.tmp" "$STATE_DIR/proof.json"
}

# "<id><TAB><systemNamespaceId>" of the Central record named $1, empty when
# absent. Sensor reports its cluster's kube-system namespace UID on connect
# and Central stores it as mostRecentSensorId.systemNamespaceId: the only
# observable join between a Central record and a live cluster identity.
# roxcurl (scripts/lib.sh) carries the credentials without exposing them in
# the process arguments; its timeouts bound one poll well below
# TIMEOUT_RESULTS, so a stalled request returns control to the deadline check.
central_record_state() {
  roxcurl /v1/clusters --connect-timeout 10 --max-time 30 | jq -r --arg n "$1" \
    '.clusters[] | select(.name==$n) | [(.id // ""), (.mostRecentSensorId.systemNamespaceId // "")] | @tsv' \
    | head -1
}

# Poll until the record named $1 reports a systemNamespaceId equal to $3 (the
# staged cluster's live UID; the field appears once the sensor first
# connects), then echo that record's cluster id. Name and id come from the
# same read, so no second lookup can race. Returns 1 on deadline expiry.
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

# Readiness-gate hook, called by verify as `cluster_ready <name> <centralId>`
# with the Central record id already validated against the cluster's live
# kube-system UID. Default no-op (registration and identity binding are
# already proven); a suite overrides it after sourcing to add suite-specific
# readiness ($2 = the validated Central id, so suites need no name->id
# lookup of their own).
cluster_ready() {
  return 0
}

# Scanning-gate hook, called by verify after every cluster passed
# cluster_ready. The default deploy ships Scanner V4 on the ci-minimal
# bundle with SCANNER_V4_MATCHER_READINESS=vulnerability, so an Available
# scanner-v4-matcher deployment means the vulnerability store is loaded and
# serving; without this gate a dead feed or a Pending matcher would leave a
# green proof (registration is proven, scanning is not). A suite that
# disables the scanner overrides this to return 0. Fails with diagnostics.
verify_scanning() {
  local name deadline
  name="$(central_name)"
  deadline=$(( $(date +%s) + TIMEOUT_RESULTS ))
  info "waiting for scanner-v4-matcher to be Available on the Central cluster (readiness=vulnerability)"
  while :; do
    if [[ "$(kubectl --request-timeout=30s --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" \
      get deployment scanner-v4-matcher \
      -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null || true)" == "True" ]]; then
      info "scanner-v4-matcher is Available on ${name}"
      return 0
    fi
    (( $(date +%s) >= deadline )) && break
    sleep 10
  done
  warn "scanner-v4-matcher never became Available on ${name}; scanner diagnostics follow"
  kubectl --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" get deployment scanner-v4-matcher -o wide >&2 || true
  kubectl --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" describe deployment scanner-v4-matcher \
    | sed -n '/Conditions:/,/Events:/p' >&2 || true
  kubectl --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" get pods -l app=scanner-v4-matcher -o wide >&2 || true
  kubectl --kubeconfig "$WORK/kc/$name" -n "$ROX_NS" logs deployment/scanner-v4-matcher --tail=30 >&2 || true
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
    warn "scanning gate (verify_scanning) failed: Scanner V4 is not serving on the Central cluster"
    return 1
  fi
  info "ALL secured clusters ready in Central"
}
