#!/usr/bin/env bash
# @language: bash
#
# Stand up StackRox Central + N secured clusters for multi-cluster e2e on the
# kind-ocp clusters (github.com/guzalv/kind-ocp) created OUTSIDE this script
# (CI: .github/actions/create-kind-ocp-clusters; locally: see README.md).
# Suite-agnostic: suites source this file and compose the stages around their
# own setup (README.md, "Adding a suite on top").
#
# USAGE:
#   setup-multicluster-ci.sh up        # stage + deploy + verify
#   setup-multicluster-ci.sh stage     # prechecks + kubeconfig staging only
#   setup-multicluster-ci.sh verify    # re-run verification only
#
# KEY ENV (defaults in parentheses; set before sourcing to override):
#   MC_CLUSTER_CONTEXTS="kind-a kind-b"  contexts, first = Central cluster
#                                       (derived as kind-<prefix>-<1..N>;
#                                       each entry must be a distinct live
#                                       cluster)
#   MC_CLUSTER_PREFIX=mc-ci             kind-ocp cluster name prefix
#   MC_CLUSTER_COUNT=2                  number of secured clusters (>=1)
#   KUBECONFIG=...                      must resolve every context (unset +
#                                       kind-ocp on PATH => built from
#                                       kind-ocp's state root)
#   MAIN_IMAGE_TAG=<tag>                REQUIRED: roxie derives every image
#                                       from it; must exist on
#                                       quay.io/stackrox-io
#   MC_IMAGE_REGISTRY=quay.io/stackrox-io  registry roxie deploys StackRox
#                                       images from (public: no credentials
#                                       needed to pull or verify)
#   ROXIE=scripts/roxie.sh              roxie binary or wrapper (repo-pinned)
#   ROX_ADMIN_PASSWORD=<pw>             Central admin password (roxie
#                                       generates one if unset)
#   WORK=...                            state/work dir (${TMPDIR:-/tmp}/
#                                       kind-mc-ci/<prefix>)
#   TIMEOUT_RESULTS=600                 seconds, per-cluster verify budget
#
# REQUIRES: kubectl, jq, roxie (or scripts/roxie.sh + network to fetch it);
# kind-ocp and cloud-provider-kind are only needed outside, to create the
# clusters.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"

MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-mc-ci}"
MC_CLUSTER_COUNT="${MC_CLUSTER_COUNT:-2}"
MC_CLUSTER_CONTEXTS="${MC_CLUSTER_CONTEXTS:-}"
MC_IMAGE_REGISTRY="${MC_IMAGE_REGISTRY:-quay.io/stackrox-io}"
MAIN_IMAGE_TAG="${MAIN_IMAGE_TAG:-}"
ROXIE="${ROXIE:-$REPO_ROOT/scripts/roxie.sh}"
ROX_ADMIN_PASSWORD="${ROX_ADMIN_PASSWORD:-}"
WORK="${WORK:-${TMPDIR:-/tmp}/kind-mc-ci/${MC_CLUSTER_PREFIX}}"
TIMEOUT_RESULTS="${TIMEOUT_RESULTS:-600}"
ROX_NS="stackrox"

# Everything under WORK is cluster credentials, and the roxie children write
# theirs there too (envrc with the admin password); chmod is needed because
# mkdir -p keeps the mode of dirs left by a pre-umask run.
umask 077
STATE_DIR="$WORK/state"
mkdir -p "$STATE_DIR" "$WORK/kc"
chmod 0700 "$STATE_DIR" "$WORK/kc"

# To stderr, so stdout captured via $( ... ) is never corrupted by log lines.
log()  { printf '>> %s\n' "$*" >&2; }
warn() { printf '!! %s\n' "$*" >&2; }
die()  { printf 'XX %s\n' "$*" >&2; exit 1; }

require_tools() {
  local t
  for t in kubectl jq; do
    command -v "$t" >/dev/null 2>&1 || die "required tool '$t' not found on PATH"
  done
  [[ -n "$MAIN_IMAGE_TAG" ]] || die "MAIN_IMAGE_TAG is required (roxie derives all images from it)"
  [[ -x "$ROXIE" || -n "$(command -v "$ROXIE" 2>/dev/null || true)" ]] \
    || die "roxie ('$ROXIE') not found/executable"
}

derive_contexts() {
  [[ -n "$MC_CLUSTER_CONTEXTS" ]] && return 0
  local i ctxs=()
  for (( i=1; i<=MC_CLUSTER_COUNT; i++ )); do
    ctxs+=("kind-${MC_CLUSTER_PREFIX}-${i}")
  done
  MC_CLUSTER_CONTEXTS="${ctxs[*]}"
  log "derived contexts from prefix: ${MC_CLUSTER_CONTEXTS}"
}

resolve_kubeconfig() {
  [[ -n "${KUBECONFIG:-}" ]] && return 0
  command -v kind-ocp >/dev/null 2>&1 \
    || die "KUBECONFIG is unset and no kind-ocp binary on PATH to derive it"
  local ctx paths=() p
  for ctx in $MC_CLUSTER_CONTEXTS; do
    p="$(kind-ocp kubeconfig --config '' --prefix "$MC_CLUSTER_PREFIX" "${ctx#kind-}")" \
      || die "kind-ocp could not resolve a kubeconfig for ${ctx}"
    paths+=("$p")
  done
  KUBECONFIG="$(IFS=:; echo "${paths[*]}")"
  export KUBECONFIG
  log "derived KUBECONFIG from kind-ocp state: $KUBECONFIG"
}

# One self-contained kubeconfig per cluster, so per-cluster phases run in a
# subshell with KUBECONFIG pointing at exactly one cluster.
stage_kubeconfigs() {
  local ctx name
  for ctx in $MC_CLUSTER_CONTEXTS; do
    name="${ctx#kind-}"
    kubectl config get-contexts "$ctx" >/dev/null 2>&1 \
      || die "context '$ctx' not found in KUBECONFIG (created the clusters?)"
    kubectl config view --raw --minify --flatten --context "$ctx" >"$WORK/kc/$name"
    kubectl --kubeconfig "$WORK/kc/$name" get --raw /readyz >/dev/null 2>&1 \
      || die "cluster for context '$ctx' is not answering (kind-ocp create finished?)"
    log "staged kubeconfig for $name"
  done
}

# Contexts are kind-<cluster-name>: strip the prefix to get cluster names.
cluster_names() { local ctx; for ctx in $MC_CLUSTER_CONTEXTS; do echo "${ctx#kind-}"; done; }
# shellcheck disable=SC2086  # deliberate word-splitting of the context list
central_name() { set -- $MC_CLUSTER_CONTEXTS; echo "${1#kind-}"; }

require_unique_contexts() {
  local -A seen=()
  local ctx
  for ctx in $MC_CLUSTER_CONTEXTS; do
    if [[ -n "${seen[$ctx]:-}" ]]; then
      die "duplicate context '$ctx' in MC_CLUSTER_CONTEXTS (each entry must be a distinct cluster)"
    fi
    seen[$ctx]=1
  done
}

# The kube-system namespace UID is the live cluster identity: minted once at
# bootstrap, never reused, so two contexts answering the same UID are one
# live cluster counted twice. $1 = name, $2 = epoch deadline; returns 1 with
# no output on expiry, so the caller records a failed row instead of
# aborting verification.
cluster_uid() {
  local name="$1" deadline="$2" uid=""
  [[ -f "$WORK/kc/$name" ]] \
    || die "no staged kubeconfig for '$name' ($WORK/kc/$name); run 'stage' first"
  while :; do
    uid="$(kubectl --request-timeout=30s --kubeconfig "$WORK/kc/$name" get ns kube-system \
      -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    [[ -n "$uid" ]] && { echo "$uid"; return 0; }
    (( $(date +%s) >= deadline )) && return 1
    sleep 10
  done
}

add_cluster_row() {
  jq --arg n "$1" --argjson r "$2" --arg u "$3" --arg c "$4" --arg e "${5:-}" \
    '.clusters += [{name:$n, ready:$r, kubeSystemUid:$u, centralId:$c, error:(if $e=="" then null else $e end)}]' \
    "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
  mv "$STATE_DIR/proof.json.tmp" "$STATE_DIR/proof.json"
}

write_central_config() {
  cat >"$WORK/roxie-central.yaml" <<EOF
roxie:
  version: "${MAIN_IMAGE_TAG}"
  imageRegistry: "${MC_IMAGE_REGISTRY}"
central:
  namespace: ${ROX_NS}
  resourceProfile: ci
  spec:
    # No suite scans anything; a scanner here would cost ~2 GiB RAM plus
    # minutes of vuln-bundle loading.
    scannerV4:
      scannerComponent: Disabled
    central:
      # ci-profile requests starve central-db into Pending next to the
      # kind-ocp layers on a 4-vCPU GHA runner. Requests affect scheduling
      # only; the profile's limits stay.
      resources:
        requests:
          cpu: 500m
          memory: 1Gi
      db:
        resources:
          requests:
            cpu: 250m
            memory: 1Gi
      exposure:
        loadBalancer:
          enabled: true
EOF
}

write_spoke_config() {
  local name="$1" endpoint="$2"
  cat >"$WORK/roxie-spoke-${name}.yaml" <<EOF
roxie:
  version: "${MAIN_IMAGE_TAG}"
  imageRegistry: "${MC_IMAGE_REGISTRY}"
securedCluster:
  namespace: ${ROX_NS}
  resourceProfile: ci
  spec:
    clusterName: ${name}
    centralEndpoint: ${endpoint}
    # No suite needs runtime collection, and collector would not schedule on
    # a kind node anyway.
    perNode:
      collector:
        collection: NoCollection
    # Same no-scanning reason as the Central side (a scanner-v4 DB+indexer is
    # ~1 GiB RAM + a PVC per cluster).
    scannerV4:
      scannerComponent: Disabled
    # Same runner-capacity reason as the Central side.
    admissionControl:
      replicas: 1
    sensor:
      resources:
        requests:
          cpu: 250m
          memory: 512Mi
EOF
}

deploy_central_roxie() {
  local name; name="$(central_name)"
  log "deploying Central on ${name} via roxie (resourceProfile=ci, LB exposure)"
  write_central_config
  (
    # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
    export KUBECONFIG="$WORK/kc/$name"
    "$ROXIE" deploy central --config "$WORK/roxie-central.yaml" \
      --envrc "$STATE_DIR/roxie.envrc"
  )
  # roxie's envrc carries API_ENDPOINT, ROX_ADMIN_PASSWORD, ROX_CA_CERT_FILE.
  # shellcheck source=/dev/null
  source "$STATE_DIR/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" ]] || die "roxie envrc did not provide API_ENDPOINT"
  echo "$API_ENDPOINT" >"$STATE_DIR/api-endpoint"
  echo "${ROX_ADMIN_PASSWORD:-}" >"$STATE_DIR/admin-password"
  # Persist the CA: spoke deploys must not depend on wherever roxie dropped it.
  if [[ -n "${ROX_CA_CERT_FILE:-}" && -f "$ROX_CA_CERT_FILE" ]]; then
    cp -f "$ROX_CA_CERT_FILE" "$STATE_DIR/ca.crt"
    ROX_CA_CERT_FILE="$STATE_DIR/ca.crt"
  fi
  log "Central endpoint: $API_ENDPOINT"
}

deploy_spoke_roxie() {
  local name="$1"
  log "deploying SecuredCluster on ${name} via roxie"
  write_spoke_config "$name" "$API_ENDPOINT"
  (
    # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
    export KUBECONFIG="$WORK/kc/$name"
    export ROX_ADMIN_PASSWORD ROX_CA_CERT_FILE="${ROX_CA_CERT_FILE:-}"
    "$ROXIE" deploy secured-cluster --config "$WORK/roxie-spoke-${name}.yaml"
  )
}

central_api() {
  # $1 = METHOD, $2 = path, $3 = optional json body.
  local method="$1" path="$2" body="${3:-}"
  # Bounded well below TIMEOUT_RESULTS so a stalled Central returns control
  # to the caller's deadline check.
  local -a curlargs=(-sk --connect-timeout 10 --max-time 30 -u "admin:${ROX_ADMIN_PASSWORD}" -X "$method" "https://${API_ENDPOINT}${path}")
  [[ -n "$body" ]] && curlargs+=(-H 'Content-Type: application/json' -d "$body")
  curl "${curlargs[@]}"
}

cluster_id_for() {
  local name="$1"
  central_api GET /v1/clusters | jq -r \
    --arg n "$name" '.clusters[] | select(.name==$n) | .id' | head -1
}

# "<id><TAB><systemNamespaceId>" of the Central record named $1, empty when
# absent. Sensor reports its cluster's kube-system namespace UID on connect
# and Central stores it as mostRecentSensorId.systemNamespaceId: the only
# observable join between a Central record and a live cluster identity.
central_record_state() {
  central_api GET /v1/clusters | jq -r --arg n "$1" \
    '.clusters[] | select(.name==$n) | [(.id // ""), (.mostRecentSensorId.systemNamespaceId // "")] | @tsv' \
    | head -1
}

# Poll until the record named $1 reports a systemNamespaceId equal to $3 (the
# staged cluster's live UID; the field appears once the sensor first
# connects), then echo that record's cluster id. Name and id come from the
# same read, so no second lookup can race. Returns 1 on deadline expiry.
validated_cluster_id() {
  local name="$1" deadline="$2" uid="$3" rec cid nsid
  log "waiting for a Central record for '$name' bound to live UID $uid"
  while :; do
    rec="$(central_record_state "$name" 2>/dev/null || true)"
    if [[ -n "$rec" ]]; then
      cid="${rec%%$'\t'*}"
      nsid="${rec##*$'\t'}"
      if [[ -n "$cid" && "$nsid" == "$uid" ]]; then
        log "  Central record for '$name' is bound to $uid ($cid)"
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

stage() {
  require_tools
  derive_contexts
  require_unique_contexts
  resolve_kubeconfig
  stage_kubeconfigs
  (( MC_CLUSTER_COUNT >= 1 )) || die "MC_CLUSTER_COUNT must be >= 1"
  local n_ctx; n_ctx=$(wc -w <<<"$MC_CLUSTER_CONTEXTS")
  (( n_ctx == MC_CLUSTER_COUNT )) || die "MC_CLUSTER_CONTEXTS has $n_ctx contexts, MC_CLUSTER_COUNT=$MC_CLUSTER_COUNT"
}

deploy() {
  deploy_central_roxie
  # Every cluster, including the Central one: the SecuredCluster is
  # co-located there.
  local name
  for name in $(cluster_names); do
    deploy_spoke_roxie "$name"
  done
}

up() {
  stage
  deploy
  verify
}

verify() {
  [[ -s "$STATE_DIR/api-endpoint" ]] || die "no api-endpoint state; run 'up' first"
  require_unique_contexts
  API_ENDPOINT="$(cat "$STATE_DIR/api-endpoint")"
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
  log "proof written: $STATE_DIR/proof.json"; cat "$STATE_DIR/proof.json"
  if (( rc != 0 )); then
    warn "readiness FAILED for one or more clusters"
    return 1
  fi
  log "ALL secured clusters ready in Central"
}

main() {
  local cmd="${1:-up}"
  case "$cmd" in
    up)     up ;;
    stage)  stage ;;
    verify) derive_contexts; verify ;;
    *) die "unknown command '$cmd' (use: up | stage | verify)" ;;
  esac
}

# Runs only when executed: suite scripts source this file and drive the
# stages themselves.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
