#!/usr/bin/env bash
# @language: bash
#
# FRAMEWORK: stand up StackRox Central + N secured clusters for multi-cluster
# e2e, on kind-ocp clusters (github.com/guzalv/kind-ocp) that this script does
# NOT create. Prow only ever gives us a single OpenShift cluster, so
# multi-cluster scenarios (cross-cluster scan fan-out, per-cluster result
# attribution, N independent CO integrations, ...) have nowhere else to run as
# an automated test. Compliance is the FIRST user
# (tests/compliance_operator_v2_multicluster_test.go); the harness itself is
# suite-agnostic.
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
#   - This script installs a real Compliance Operator via OLM on every cluster
#     (CatalogSource + OperatorGroup + Subscription, the same way OpenShift
#     installs it -- kind-ocp's OLM layer has already installed OLM itself),
#     deploys StackRox through roxie, and gates on compliance readiness
#     (every cluster registered in Central, CO integration HEALTHY, a real
#     profile synced). The actual test assertions live in the Go e2e test.
#
# Topology: contexts are taken from MC_CLUSTER_CONTEXTS (or derived from
# MC_CLUSTER_PREFIX + MC_CLUSTER_COUNT as kind-ocp names them: <prefix>-<i>).
# The FIRST context hosts Central (with a co-located SecuredCluster); the rest
# are additional secured clusters. Every secured cluster also runs the CO.
#
# Exit codes: 0 = all clusters verified; non-zero = a step or assertion failed.
#
# USAGE:
#   setup-multicluster-compliance-ci.sh up        # CO + StackRox + verify
#   setup-multicluster-compliance-ci.sh verify    # re-run verification only
#
# KEY ENV (all have defaults; override in CI):
#   MC_CLUSTER_CONTEXTS="kind-a kind-b"  contexts (first = Central cluster)
#                                       (default: kind-<prefix>-<1..N>)
#   MC_CLUSTER_PREFIX=co-ci             kind-ocp cluster name prefix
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
#   CO_CATALOG_IMAGE=...@sha256:...     CO catalog pin. The operator (CSV) and
#                                       content (ProfileBundle) images both
#                                       come from this catalog's CSV, so the
#                                       digest is the single determinism knob.
#   ROXIE=scripts/roxie.sh              roxie binary or wrapper (repo-pinned)
#   ROX_ADMIN_PASSWORD=<pw>             Central admin password (roxie generates
#                                       one if unset)
#   WORK=...                            state/work dir (charts, kubeconfigs,
#                                       admin password, proof.json)
#   TIMEOUT_ROLLOUT=900  TIMEOUT_RESULTS=600  seconds
#
# REQUIRES: kubectl, roxie (or scripts/roxie.sh + network to fetch it), jq,
#           openssl, yq is NOT needed. kind-ocp and cloud-provider-kind are
#           only needed OUTSIDE (to create the clusters and their LB support).
#
# See tests/e2e/kind-compliance/README.md for the framework framing and the
# local-run recipe.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"

MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-co-ci}"
MC_CLUSTER_COUNT="${MC_CLUSTER_COUNT:-2}"
MC_CLUSTER_CONTEXTS="${MC_CLUSTER_CONTEXTS:-}"
MC_IMAGE_REGISTRY="${MC_IMAGE_REGISTRY:-quay.io/stackrox-io}"
CO_CATALOG_IMAGE="${CO_CATALOG_IMAGE:-ghcr.io/complianceascode/compliance-operator-catalog@sha256:b5ad7b09f3fa12d99821b7768d6af54eba02e9328feb71c5aee7624401d5a3e8}"
MAIN_IMAGE_TAG="${MAIN_IMAGE_TAG:-}"
ROXIE="${ROXIE:-$REPO_ROOT/scripts/roxie.sh}"
ROX_ADMIN_PASSWORD="${ROX_ADMIN_PASSWORD:-}"
WORK="${WORK:-${TMPDIR:-/tmp}/kind-co-ci/${MC_CLUSTER_PREFIX}}"
TIMEOUT_ROLLOUT="${TIMEOUT_ROLLOUT:-900}"
TIMEOUT_RESULTS="${TIMEOUT_RESULTS:-600}"
CO_NS="openshift-compliance"
ROX_NS="stackrox"
# A real profile to gate readiness on, once it has synced to Central.
REAL_PROFILE_NAME="${REAL_PROFILE_NAME:-ocp4-cis}"

STATE_DIR="$WORK/state"; mkdir -p "$STATE_DIR" "$WORK/kc"

# Logs go to stderr so functions whose stdout is captured via $(...) are not
# corrupted by log lines.
log()  { printf '>> %s\n' "$*" >&2; }
warn() { printf '!! %s\n' "$*" >&2; }
die()  { printf 'XX %s\n' "$*" >&2; exit 1; }

require_tools() {
  local t
  for t in kubectl jq openssl; do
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

# ---------------------------------------------------------------------------
# Compliance Operator (full OpenShift fidelity, via kind-ocp's OLM)
# ---------------------------------------------------------------------------
# Runs with KUBECONFIG pointing at exactly one cluster.
# dummy serving-cert secret (OpenShift's service-ca normally injects it;
# without it the operator os.Exit(1)s in addMetrics on OpenShift platforms).
create_serving_cert() {
  log "creating serving-cert secret (service-ca shim)"
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/co-metrics.key" -out "$WORK/co-metrics.crt" \
    -days 365 -subj "/CN=metrics.${CO_NS}.svc" >/dev/null 2>&1
  kubectl create secret tls compliance-operator-serving-cert -n "$CO_NS" \
    --cert="$WORK/co-metrics.crt" --key="$WORK/co-metrics.key" \
    --dry-run=client -o yaml | kubectl apply -f -
}

# Install the Compliance Operator via OLM: a CatalogSource in OLM's global
# catalog namespace (olm -- NOT openshift-marketplace; kind-ocp's OLM only
# resolves Subscriptions against CatalogSources in its own namespace), an
# OperatorGroup + Subscription in $CO_NS, then wait for the resolved CSV to
# succeed and the operator Deployment to roll out. The operator Deployment,
# its RBAC, and its own CRDs all come from this catalog's CSV bundle.
# Content-image determinism is a side effect of pinning CO_CATALOG_IMAGE by
# digest: the catalog's CSV ignores the Subscription's config.env
# PLATFORM/RELATED_IMAGE_PROFILE overrides, so whatever operator+content image
# pair that CSV bundles is what runs.
install_co_olm() {
  log "installing Compliance Operator via OLM (catalog=$CO_CATALOG_IMAGE)"
  kubectl create namespace "$CO_NS" --dry-run=client -o yaml | kubectl apply -f -
  kubectl apply -f - <<EOF
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
  name: compliance-operator
  namespace: olm
spec:
  sourceType: grpc
  image: ${CO_CATALOG_IMAGE}
  displayName: Compliance Operator (kind-compliance)
---
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: compliance-operator
  namespace: ${CO_NS}
spec:
  targetNamespaces:
  - ${CO_NS}
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: compliance-operator-sub
  namespace: ${CO_NS}
spec:
  channel: alpha
  name: compliance-operator
  source: compliance-operator
  sourceNamespace: olm
  installPlanApproval: Automatic
EOF
  log "waiting for Subscription/compliance-operator-sub to resolve a CSV"
  local deadline="" csv phase
  deadline=$(( $(date +%s) + TIMEOUT_ROLLOUT ))
  csv=""
  while [[ -z "$csv" ]]; do
    csv="$(kubectl -n "$CO_NS" get subscription compliance-operator-sub -o jsonpath='{.status.currentCSV}' 2>/dev/null || true)"
    # Tolerate a catalog whose declared channel head name does not match the
    # actual CSV it ships (seen in practice: status.currentCSV pointed at a CSV
    # that was never created because the bundle's embedded CSV uses a newer
    # name than the catalog's own channel/package metadata). Fall back to
    # whatever compliance-operator CSV object OLM actually installed.
    if [[ -z "$csv" ]] || ! kubectl -n "$CO_NS" get csv "$csv" >/dev/null 2>&1; then
      csv="$(kubectl -n "$CO_NS" get csv -o name 2>/dev/null | sed -n 's#.*/\(compliance-operator\..*\)#\1#p' | head -1)"
    fi
    [[ -n "$csv" ]] && break
    (( $(date +%s) >= deadline )) && die "Subscription/compliance-operator-sub did not resolve an installable CSV"
    sleep 5
  done
  log "waiting for CSV/$csv to reach phase Succeeded"
  while :; do
    phase="$(kubectl -n "$CO_NS" get csv "$csv" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == "Succeeded" ]] && break
    (( $(date +%s) >= deadline )) && die "CSV/$csv did not reach Succeeded (last: ${phase:-none})"
    sleep 10
  done
  log "CSV/$csv Succeeded"
  kubectl -n "$CO_NS" rollout status deploy/compliance-operator --timeout="${TIMEOUT_ROLLOUT}s"
}

# Wait for the operator-created ProfileBundles to parse the content image and
# become VALID. Runs with KUBECONFIG pointing at one cluster.
wait_profilebundles_valid() {
  local pb deadline st
  for pb in ocp4 rhcos4; do
    log "waiting for ProfileBundle/$pb to become VALID"
    deadline=$(( $(date +%s) + TIMEOUT_ROLLOUT ))
    while :; do
      st="$(kubectl -n "$CO_NS" get profilebundle "$pb" -o jsonpath='{.status.dataStreamStatus}' 2>/dev/null || true)"
      [[ "$st" == "VALID" ]] && { log "  ProfileBundle/$pb VALID"; break; }
      (( $(date +%s) >= deadline )) && die "ProfileBundle/$pb did not become VALID (last: ${st:-none})"
      sleep 10
    done
  done
}

install_co() {
  kubectl create namespace "$CO_NS" --dry-run=client -o yaml | kubectl apply -f -
  create_serving_cert
  install_co_olm
  wait_profilebundles_valid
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
    # The compliance suite needs no scanner; skipping it saves ~2 GiB RAM per
    # runner and several minutes of vuln-bundle loading.
    scannerV4:
      scannerComponent: Disabled
    # kind-ocp serves the OpenShift API surface, so the operator renders
    # OpenShift-mode Central (a service-ca-annotated central-ocp Service plus
    # central-ocp-tls/central-monitoring-tls secret mounts). Real OpenShift's
    # service-ca operator fills those secrets; kind-ocp has none, so Central
    # would block forever on FailedMount. Disable OpenShift monitoring: the
    # suite reads Central's metrics from no Prometheus.
    monitoring:
      openshift:
        enabled: false
    central:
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
    # No runtime collection in this suite; the compliance checks do not need
    # it and collector would not schedule on a kind node anyway.
    perNode:
      collector:
        collection: NoCollection
    # No local Scanner V4 on secured clusters either (the PR's
    # scannerV4.disable=true equivalent): this suite scans nothing, and a
    # scanner-v4 DB + indexer per cluster is ~1 GiB RAM + a PVC wasted.
    scannerV4:
      scannerComponent: Disabled
    # kind-ocp serves config.openshift.io, so the chart auto-senses OpenShift
    # and renders service-ca mounts for metrics (sensor-monitoring-tls,
    # admission-control-monitoring-tls). Real OpenShift's service-ca operator
    # fills those; kind-ocp has none yet. Metrics are not read by this suite.
    monitoring:
      openshift:
        enabled: false
EOF
}

# service-ca shim for the sensor proxy: the operator-path chart auto-senses
# OpenShift on kind-ocp clusters and mounts secret sensor-proxy-tls (gated on
# the default-enabled ROX_OCP_CONSOLE_INTEGRATION feature flag -- there is no
# CR knob to turn it off). On real OpenShift the service-ca operator injects
# that secret from the sensor-proxy Service's serving-cert annotation.
# SHORTCUT: remove this once kind-ocp ships a service-ca layer -- it is the
# second (with create_serving_cert) of exactly two service-ca gaps.
create_sensor_proxy_cert() {
  if kubectl -n "$ROX_NS" get secret sensor-proxy-tls >/dev/null 2>&1; then
    return 0
  fi
  log "creating sensor-proxy-tls secret (service-ca shim)"
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$WORK/sensor-proxy.key" -out "$WORK/sensor-proxy.crt" \
    -days 365 -subj "/CN=sensor-proxy.${ROX_NS}.svc" >/dev/null 2>&1
  kubectl -n "$ROX_NS" create secret tls sensor-proxy-tls \
    --cert="$WORK/sensor-proxy.crt" --key="$WORK/sensor-proxy.key" \
    --dry-run=client -o yaml | kubectl apply -f -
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
    # Must exist before the sensor pod starts mounting it (see the shortcut
    # note in create_sensor_proxy_cert).
    kubectl create namespace "$ROX_NS" --dry-run=client -o yaml | kubectl apply -f -
    create_sensor_proxy_cert
    export ROX_ADMIN_PASSWORD ROX_CA_CERT_FILE="${ROX_CA_CERT_FILE:-}"
    "$ROXIE" deploy secured-cluster --config "$WORK/roxie-spoke-${name}.yaml"
  )
}

# ---------------------------------------------------------------------------
# Verification: the secured clusters are registered + compliance-ready in Central
# ---------------------------------------------------------------------------
central_api() {
  # $1 = METHOD, $2 = path, $3 = optional json body
  local method="$1" path="$2" body="${3:-}"
  local -a curlargs=(-sk -u "admin:${ROX_ADMIN_PASSWORD}" -X "$method" "https://${API_ENDPOINT}${path}")
  [[ -n "$body" ]] && curlargs+=(-H 'Content-Type: application/json' -d "$body")
  curl "${curlargs[@]}"
}

cluster_id_for() {
  local name="$1"
  central_api GET /v1/clusters | jq -r \
    --arg n "$name" '.clusters[] | select(.name==$n) | .id' | head -1
}

# Readiness gate for one secured cluster: it is registered in Central, its CO
# integration is HEALTHY, and the real ocp4-cis profile has synced to Central.
# The actual scan + per-cluster result round-trip is asserted by the Go e2e
# test (tests/compliance_operator_v2_multicluster_test.go). We deliberately do
# NOT create a scan here: Central rejects a second scan configuration reusing
# a profile already bound on a cluster, so a local scan would collide with the
# Go test's.
cluster_ready() {
  local name="$1" deadline cid status profiles
  log "waiting for cluster '$name' to be compliance-ready in Central"
  deadline=$(( $(date +%s) + TIMEOUT_RESULTS ))
  while :; do
    cid="$(cluster_id_for "$name" 2>/dev/null || true)"
    if [[ -n "$cid" ]]; then
      status="$(central_api GET /v2/compliance/integrations 2>/dev/null \
        | jq -r --arg c "$cid" '.integrations[]? | select(.clusterId==$c) | .status' | head -1)"
      profiles="$(central_api GET "/v2/compliance/profiles/cluster?clusterId=$cid" 2>/dev/null \
        | jq -r '.profiles[]?.name' 2>/dev/null)"
      if [[ "$status" == "HEALTHY" ]] && echo "$profiles" | grep -qx "$REAL_PROFILE_NAME"; then
        log "  cluster '$name' ($cid): CO HEALTHY, profiles synced"
        return 0
      fi
    fi
    (( $(date +%s) >= deadline )) && { warn "cluster '$name' not ready (cid=${cid:-none}, CO=${status:-none})"; return 1; }
    sleep 10
  done
}

# ---------------------------------------------------------------------------
# Orchestration
# ---------------------------------------------------------------------------
up() {
  require_tools
  derive_contexts
  resolve_kubeconfig
  stage_kubeconfigs
  (( MC_CLUSTER_COUNT >= 1 )) || die "MC_CLUSTER_COUNT must be >= 1"
  local n_ctx; n_ctx=$(wc -w <<<"$MC_CLUSTER_CONTEXTS")
  (( n_ctx == MC_CLUSTER_COUNT )) || die "MC_CLUSTER_CONTEXTS has $n_ctx contexts, MC_CLUSTER_COUNT=$MC_CLUSTER_COUNT"

  # 1. Compliance Operator on every cluster. Each phase runs in a subshell
  # with KUBECONFIG pointing at exactly one cluster.
  local name
  for name in $(cluster_names); do
    log "[kind-${name}] installing Compliance Operator"
    (
      # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
      export KUBECONFIG="$WORK/kc/$name"
      install_co
    )
  done

  # 2. Central on the first cluster (LB endpoint via cloud-provider-kind).
  deploy_central_roxie

  # 3. SecuredCluster on every cluster (incl. the Central one: co-located).
  # roxie talks to Central over $API_ENDPOINT for the init bundle, and every
  # Sensor reaches Central at the same LB endpoint.
  for name in $(cluster_names); do
    deploy_spoke_roxie "$name"
  done

  verify
}

verify() {
  [[ -s "$STATE_DIR/api-endpoint" ]] || die "no api-endpoint state; run 'up' first"
  API_ENDPOINT="$(cat "$STATE_DIR/api-endpoint")"
  ROX_ADMIN_PASSWORD="$(cat "$STATE_DIR/admin-password")"
  local rc=0 name names
  names="$(cluster_names)"
  [[ -n "$names" ]] || die "no clusters to verify (empty MC_CLUSTER_CONTEXTS / MC_CLUSTER_COUNT)"
  echo '{"clusters":[]}' >"$STATE_DIR/proof.json"
  for name in $names; do
    if cluster_ready "$name"; then
      jq --arg n "$name" '.clusters += [{"name":$n,"ready":true}]' "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
    else
      rc=1
      jq --arg n "$name" '.clusters += [{"name":$n,"ready":false}]' "$STATE_DIR/proof.json" >"$STATE_DIR/proof.json.tmp"
    fi
    mv "$STATE_DIR/proof.json.tmp" "$STATE_DIR/proof.json"
  done
  log "proof written: $STATE_DIR/proof.json"; cat "$STATE_DIR/proof.json"
  if (( rc != 0 )); then
    warn "readiness FAILED for one or more clusters"
    return 1
  fi
  log "ALL secured clusters compliance-ready in Central (run the Go e2e test next)"
}

main() {
  local cmd="${1:-up}"
  case "$cmd" in
    up)     up ;;
    verify) derive_contexts; verify ;;
    *) die "unknown command '$cmd' (use: up | verify)" ;;
  esac
}
main "$@"
