#!/usr/bin/env bash
# @language: bash
#
# FRAMEWORK: stand up StackRox Central + N secured clusters for multi-cluster
# e2e, on kind-ocp clusters (github.com/guzalv/kind-ocp) that this script does
# NOT create. Prow only ever gives us a single OpenShift cluster, so
# multi-cluster scenarios (cross-cluster scan fan-out, per-cluster result
# attribution, N independent integrations, ...) have nowhere else to run as
# an automated test. The harness itself is suite-agnostic: suites that need
# setup of their own source this script and compose around its stages (see
# the "Adding a suite on top" section of the README next to it).
#
# Division of labor -- this script owns almost nothing:
#   - kind-ocp (run OUTSIDE this script, by CI or by you) creates the N kind
#     clusters and applies the OpenShift layers each needs: config.openshift.io
#     CRDs + singletons, node labels, upstream OLM, the 18 real openshift/api
#     CRDs, platform objects/SCCs, and the SCC-UID admission webhook. Nothing
#     OpenShift-related is emulated here.
#   - cloud-provider-kind (also started outside) gives Service
#     type=LoadBalancer a real IP on the shared kind Docker network, so
#     Central's LB endpoint is reachable from the host AND from every other
#     cluster's pods (that cross-cluster path is what Sensors use).
#   - roxie (repo-pinned via scripts/roxie.sh) deploys Central on cluster 1
#     and SecuredCluster on every cluster, waits for readiness, and wires
#     endpoints/credentials/init-bundles itself.
#   - This script deploys StackRox through roxie and gates on a GENERIC
#     readiness gate (every cluster registered in Central). Suite-specific
#     setup (operators, integrations, ...) and the actual test assertions
#     live in the suite scripts that source this one.
#
# Topology: contexts are taken from MC_CLUSTER_CONTEXTS (or derived from
# MC_CLUSTER_PREFIX + MC_CLUSTER_COUNT as kind-ocp names them: <prefix>-<i>).
# The FIRST context hosts Central (with a co-located SecuredCluster); the rest
# are additional secured clusters.
#
# Exit codes: 0 = all clusters verified; non-zero = a step or assertion failed.
#
# USAGE:
#   setup-multicluster-ci.sh up        # StackRox + verify
#   setup-multicluster-ci.sh stage     # prechecks + kubeconfig staging only
#   setup-multicluster-ci.sh verify    # re-run verification only
#
# KEY ENV (all have defaults; override in CI):
#   MC_CLUSTER_CONTEXTS="kind-a kind-b"  contexts (first = Central cluster);
#                                       entries must be distinct live clusters
#                                       (duplicates and contexts aliasing one
#                                       cluster are rejected at stage/verify)
#                                       (default: kind-<prefix>-<1..N>)
#   MC_CLUSTER_PREFIX=mc-ci             kind-ocp cluster name prefix
#   MC_CLUSTER_COUNT=2                  number of secured clusters (>=1)
#   KUBECONFIG=...                      must resolve every context. The CI
#                                       workflow sets it from the kind-ocp
#                                       action output. Locally, either
#                                       concatenate the per-cluster
#                                       kubeconfigs yourself, or leave it
#                                       unset with a `kind-ocp` binary on
#                                       PATH and the script builds it.
#   MAIN_IMAGE_TAG=<tag>                StackRox image tag to test (REQUIRED:
#                                       roxie derives every image from it;
#                                       must exist on quay.io/stackrox-io)
#   MC_IMAGE_REGISTRY=quay.io/stackrox-io  registry roxie deploys StackRox
#                                       images from (public, no credentials
#                                       needed to pull or verify)
#   ROXIE=scripts/roxie.sh              roxie binary or wrapper (repo-pinned)
#   ROX_ADMIN_PASSWORD=<pw>             Central admin password (roxie generates
#                                       one if unset)
#   WORK=...                            state/work dir (charts, kubeconfigs,
#                                       admin password, proof.json)
#   TIMEOUT_RESULTS=600                 seconds
#
# REQUIRES: kubectl, roxie (or scripts/roxie.sh + network to fetch it), jq.
#           kind-ocp (>= v0.3.0, for the service-ca layer) and
#           cloud-provider-kind are only needed OUTSIDE (to create the
#           clusters and their LB support).
#
# See tests/e2e/kind-multicluster/README.md for the framework framing and the
# local-run recipe.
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

# Kubeconfigs, roxie's envrc and the Central admin password under WORK are
# cluster credentials: private umask for everything this script (and the
# roxie children it runs) writes, and 0700 on the dirs because mkdir -p
# keeps the mode of dirs that already exist from a pre-umask run.
umask 077
STATE_DIR="$WORK/state"
mkdir -p "$STATE_DIR" "$WORK/kc"
chmod 0700 "$STATE_DIR" "$WORK/kc"

# Logs go to stderr so functions whose stdout is captured via $(...) are not
# corrupted by log lines.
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

# ---------------------------------------------------------------------------
# Cluster inventory: contexts -> per-cluster kubeconfigs (Central = first)
# ---------------------------------------------------------------------------
# Derive MC_CLUSTER_CONTEXTS from the kind-ocp naming scheme if not given.
derive_contexts() {
  [[ -n "$MC_CLUSTER_CONTEXTS" ]] && return 0
  local i ctxs=()
  for (( i=1; i<=MC_CLUSTER_COUNT; i++ )); do
    ctxs+=("kind-${MC_CLUSTER_PREFIX}-${i}")
  done
  MC_CLUSTER_CONTEXTS="${ctxs[*]}"
  log "derived contexts from prefix: ${MC_CLUSTER_CONTEXTS}"
}

# If KUBECONFIG is unset, build it from kind-ocp's state root (local runs).
resolve_kubeconfig() {
  [[ -n "${KUBECONFIG:-}" ]] && return 0
  command -v kind-ocp >/dev/null 2>&1 \
    || die "KUBECONFIG is unset and no kind-ocp binary on PATH to derive it"
  local ctx paths=() p
  for ctx in $MC_CLUSTER_CONTEXTS; do
    # kind-ocp names clusters <prefix>-<i>; contexts are kind-<name>.
    p="$(kind-ocp kubeconfig --config '' --prefix "$MC_CLUSTER_PREFIX" "${ctx#kind-}")" \
      || die "kind-ocp could not resolve a kubeconfig for ${ctx}"
    paths+=("$p")
  done
  KUBECONFIG="$(IFS=:; echo "${paths[*]}")"
  export KUBECONFIG
  log "derived KUBECONFIG from kind-ocp state: $KUBECONFIG"
}

# One minified, self-contained kubeconfig per cluster under $WORK/kc/, so each
# per-cluster phase can run in a subshell with KUBECONFIG pointing at exactly
# one cluster (lib-style ambient kubectl usage, no context juggling).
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

cluster_names() { local ctx; for ctx in $MC_CLUSTER_CONTEXTS; do echo "${ctx#kind-}"; done; }
# shellcheck disable=SC2086  # deliberate word-splitting of the context list
central_name() { set -- $MC_CLUSTER_CONTEXTS; echo "${1#kind-}"; }

# One live cluster must never count as two. A repeated MC_CLUSTER_CONTEXTS
# entry would stage the same cluster twice and verify as N ready rows for one
# real cluster, so reject repeats before anything is staged.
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

# Live identity of a staged cluster: the kube-system namespace UID, minted
# once per cluster at bootstrap and never reused. Two staged kubeconfigs
# answering with the same UID are one live cluster counted twice (e.g. two
# context names aliasing the same cluster), which no name-based check can
# catch.
#
# $1 = name, $2 = epoch deadline (same budget as cluster_ready). Each
# attempt is bordered (--request-timeout) so a stalled request cannot
# outlive the budget; retries until the lookup succeeds or the deadline
# expires, then returns 1 with no output so the caller records the row and
# fails verification instead of aborting it.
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

# Append one cluster's verification row (context -> live identity -> Central
# cluster id) to the readiness artifact.
# $1 name, $2 ready (true/false), $3 kube-system UID, $4 Central cluster id,
# $5 reason when not ready (empty otherwise).
add_cluster_row() {
  jq --arg n "$1" --argjson r "$2" --arg u "$3" --arg c "$4" --arg e "${5:-}" \
    '.clusters += [{name:$n, ready:$r, kubeSystemUid:$u, centralId:$c, error:(if $e=="" then null else $e end)}]' \
    "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
  mv "$STATE_DIR/proof.json.tmp" "$STATE_DIR/proof.json"
}

# ---------------------------------------------------------------------------
# StackRox deploy: roxie owns it (operator + CRs + readiness + credentials)
# ---------------------------------------------------------------------------
write_central_config() {
  cat >"$WORK/roxie-central.yaml" <<EOF
roxie:
  version: "${MAIN_IMAGE_TAG}"
  # The public opensource registry: PR builds publish main/central-db/
  # operator there, and no registry credentials are needed to pull or verify.
  imageRegistry: "${MC_IMAGE_REGISTRY}"
central:
  namespace: ${ROX_NS}
  resourceProfile: ci
  spec:
    # No scanner by default: no framework suite scans anything, and skipping
    # it saves ~2 GiB RAM per runner and several minutes of vuln-bundle
    # loading.
    scannerV4:
      scannerComponent: Disabled
    central:
      # The 4-vCPU GHA runner node cannot fit the ci-profile scheduling
      # requests next to kind-ocp's layers (central 1500m + db 1 CPU starved
      # central-db into Pending on the first CI run). Requests only affect
      # scheduling: the profile's generous limits stay, so runtime behavior
      # is unchanged on any machine with headroom.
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
    # No runtime collection by default: no framework suite needs it and
    # collector would not schedule on a kind node anyway.
    perNode:
      collector:
        collection: NoCollection
    # No local Scanner V4 on secured clusters either (the
    # scannerV4.disable=true equivalent): no framework suite scans anything,
    # and a scanner-v4 DB + indexer per cluster is ~1 GiB RAM + a PVC wasted.
    scannerV4:
      scannerComponent: Disabled
    # Same runner-capacity reason as the Central side: shrink the scheduling
    # footprint of what this suite never exercises (admission control at 1
    # replica instead of 3) and of sensor requests.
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
  # Persist the credentials the spoke deploys and the test step need (the
  # envrc carries API_ENDPOINT, ROX_ADMIN_PASSWORD, ROX_CA_CERT_FILE, ...).
  # shellcheck source=/dev/null
  source "$STATE_DIR/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" ]] || die "roxie envrc did not provide API_ENDPOINT"
  echo "$API_ENDPOINT" >"$STATE_DIR/api-endpoint"
  echo "${ROX_ADMIN_PASSWORD:-}" >"$STATE_DIR/admin-password"
  # Re-point the CA at our persisted copy so spoke deploys do not depend on
  # wherever roxie happened to drop the original file.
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

# ---------------------------------------------------------------------------
# Verification: the secured clusters are registered in Central, and each
# Central record is bound to its cluster's live identity
# ---------------------------------------------------------------------------
central_api() {
  # $1 = METHOD, $2 = path, $3 = optional json body
  local method="$1" path="$2" body="${3:-}"
  # Timeouts return control to the callers' deadline checks when Central
  # stalls; 30s total is well below TIMEOUT_RESULTS (default 600s).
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
# no such record exists. One read; mostRecentSensorId.systemNamespaceId is
# what Sensor reports as its cluster's kube-system namespace UID on the most
# recent successful connection (sensor .../deployment_identification.go),
# stored on the record by central's connection manager -- the only observable
# join between a Central record and a live cluster identity.
central_record_state() {
  central_api GET /v1/clusters | jq -r --arg n "$1" \
    '.clusters[] | select(.name==$n) | [(.id // ""), (.mostRecentSensorId.systemNamespaceId // "")] | @tsv' \
    | head -1
}

# Resolve the Central record bound to a staged cluster's live identity:
# $1 = name, $2 = epoch deadline, $3 = the staged cluster's live kube-system
# UID. Polls until the record named $1 reports a systemNamespaceId equal to
# $3 (the field appears once the sensor has successfully connected), then
# echoes THAT record's cluster id -- the name and the id come from the same
# read, so no second lookup can race. Returns 1 on deadline expiry without
# echoing (the record does not exist, or is bound to a different cluster).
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

# Readiness gate hook, called by verify as `cluster_ready <name> <centralId>`
# once the UID-validated Central record is resolved. The default is a no-op:
# by the time it runs, the cluster is registered in Central AND its record is
# bound to the cluster's live kube-system UID (validated_cluster_id), which
# is strictly stronger than the old "has a cluster id" gate. A suite may
# override this after sourcing to add suite-specific readiness (an
# integration going HEALTHY, a profile syncing, ...); $2 is the validated
# Central record id, so suites do not need their own name->id lookup.
cluster_ready() {
  return 0
}

# ---------------------------------------------------------------------------
# Orchestration. `up` = stage + deploy + verify; a suite that needs its own
# setup between the stages sources this script and calls the stages itself
# (see the README's "Adding a suite on top").
# ---------------------------------------------------------------------------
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
  # 1. Central on the first cluster (LB endpoint via cloud-provider-kind).
  deploy_central_roxie

  # 2. SecuredCluster on every cluster (incl. the Central one: co-located).
  # roxie talks to Central over $API_ENDPOINT for the init bundle, and every
  # Sensor reaches Central at the same LB endpoint.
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
    # Bind the Central record to the observed live identity: the record's
    # reported systemNamespaceId must equal the staged cluster's live UID,
    # and the cluster id comes from that same validated record.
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

# Run only when executed, not sourced: suite scripts source this file for the
# helpers and drive the stages themselves.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
