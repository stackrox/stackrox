#!/usr/bin/env bash
# @language: bash
#
# Compliance suite on the multi-cluster kind-ocp framework: stand up StackRox
# Central + N secured clusters (the FRAMEWORK's job, see
# tests/e2e/kind-multicluster/setup-multicluster-ci.sh), each running a real
# Compliance Operator installed via OLM, and gate on compliance readiness
# (every cluster registered in Central, CO integration HEALTHY, a real profile
# synced). The actual test assertions live in the Go e2e test
# (tests/compliance_operator_v2_multicluster_test.go).
#
# This script COMPOSES with the framework rather than duplicating it: it
# sources the framework script (which brings prechecks, kubeconfig staging,
# the roxie deploy, and the generic verify loop) and adds only the compliance
# half -- the CO install, the CO constants, and a compliance-flavored
# readiness gate. See the "Adding a suite on top" section of
# tests/e2e/kind-multicluster/README.md for the composition contract.
#
# Exit codes: 0 = all clusters verified; non-zero = a step or assertion failed.
#
# USAGE:
#   setup-multicluster-compliance-ci.sh up        # CO + StackRox + verify
#   setup-multicluster-compliance-ci.sh verify    # re-run verification only
#
# KEY ENV added by THIS script (the framework's env -- MC_CLUSTER_CONTEXTS,
# MC_CLUSTER_COUNT, KUBECONFIG, MAIN_IMAGE_TAG, MC_IMAGE_REGISTRY, ROXIE,
# ROX_ADMIN_PASSWORD, TIMEOUT_RESULTS, ... -- is documented in the framework
# script; all have defaults; override in CI):
#   MC_CLUSTER_PREFIX=co-ci             kind-ocp cluster name prefix (this
#                                       suite's own default, so its clusters
#                                       and $WORK never collide with the
#                                       framework's mc-ci ones)
#   WORK=<tmp>/kind-co-ci/<prefix>      state/work dir (charts, kubeconfigs,
#                                       admin password, proof.json)
#   CO_CATALOG_IMAGE=...@sha256:...     CO catalog pin. The operator (CSV) and
#                                       content (ProfileBundle) images both
#                                       come from this catalog's CSV, so the
#                                       digest is the single determinism knob.
#   REAL_PROFILE_NAME=ocp4-cis          a real profile to gate readiness on,
#                                       once it has synced to Central
#   TIMEOUT_ROLLOUT=900                 seconds (CO install + rollout waits)
#
# REQUIRES: kubectl, roxie (or scripts/roxie.sh + network to fetch it), jq.
#           kind-ocp (>= v0.3.0, for the service-ca layer) and
#           cloud-provider-kind are only needed OUTSIDE (to create the
#           clusters and their LB support).
#
# See tests/e2e/kind-compliance/README.md for the local-run recipe.
set -euo pipefail

SUITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Suite env BEFORE sourcing: the framework assigns its own defaults via
# ${VAR:-...} at source time, so pre-set values win. (derive_contexts runs
# later, inside stage/verify, so a post-source assignment would also work --
# pre-source is the documented composition order and needs no reasoning about
# when each variable is read.)
MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-co-ci}"
WORK="${WORK:-${TMPDIR:-/tmp}/kind-co-ci/${MC_CLUSTER_PREFIX}}"

# shellcheck source=../kind-multicluster/setup-multicluster-ci.sh
source "$SUITE_DIR/../kind-multicluster/setup-multicluster-ci.sh"

# CO constants the (suite-agnostic) framework does not carry.
CO_CATALOG_IMAGE="${CO_CATALOG_IMAGE:-ghcr.io/complianceascode/compliance-operator-catalog@sha256:b5ad7b09f3fa12d99821b7768d6af54eba02e9328feb71c5aee7624401d5a3e8}"
CO_NS="openshift-compliance"
# A real profile to gate readiness on, once it has synced to Central.
REAL_PROFILE_NAME="${REAL_PROFILE_NAME:-ocp4-cis}"
TIMEOUT_ROLLOUT="${TIMEOUT_ROLLOUT:-900}"

# ---------------------------------------------------------------------------
# Compliance Operator (full OpenShift fidelity, via kind-ocp's OLM)
# ---------------------------------------------------------------------------
# Runs with KUBECONFIG pointing at exactly one cluster. The operator's
# serving-cert secret (compliance-operator-serving-cert) is minted by
# kind-ocp's service-ca layer from the annotation the operator itself puts on
# its metrics Service; the operator may crash-loop once or twice until the
# secret appears -- that is the same behavior as on real OpenShift.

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
    # whatever compliance-operator CSV object OLM actually installed. The
    # lookup must stay retryable: with set -e + pipefail, a transient kubectl
    # failure here would abort setup before the deadline below.
    if [[ -z "$csv" ]] || ! kubectl -n "$CO_NS" get csv "$csv" >/dev/null 2>&1; then
      csv="$(kubectl -n "$CO_NS" get csv -o name 2>/dev/null \
        | sed -n 's#.*/\(compliance-operator\..*\)#\1#p' | head -1 || true)"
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
  install_co_olm
  wait_profilebundles_valid
}

# ---------------------------------------------------------------------------
# Compliance readiness gate (overrides the framework's cluster_ready -- the
# documented extension point: the framework's verify() calls it per cluster)
# ---------------------------------------------------------------------------
# Readiness gate for one secured cluster: it is registered in Central, its CO
# integration is HEALTHY, and the real ocp4-cis profile has synced to Central.
# Contract: cluster_ready <name> [centralId]. The framework passes the
# UID-validated Central record id as the second argument once the framework
# change lands (#24611); older frameworks call it with the name only, so when
# the id is empty fall back to resolving it from Central by cluster name.
# The actual scan + per-cluster result round-trip is asserted by the Go e2e
# test (tests/compliance_operator_v2_multicluster_test.go). We deliberately do
# NOT create a scan here: Central rejects a second scan configuration reusing
# a profile already bound on a cluster, so a local scan would collide with the
# Go test's.
cluster_ready() {
  local name="$1" cid="${2:-}" deadline status profiles
  log "waiting for cluster '$name' to be compliance-ready in Central"
  deadline=$(( $(date +%s) + TIMEOUT_RESULTS ))
  while :; do
    if [[ -z "$cid" ]]; then
      cid="$(cluster_id_for "$name" 2>/dev/null || true)"
    fi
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
# Orchestration: framework stage -> CO per cluster -> framework deploy ->
# framework verify (which uses the overridden cluster_ready gate above).
# ---------------------------------------------------------------------------
up() {
  stage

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

  # 2. Central + SecuredClusters (roxie owns it all).
  deploy

  # 3. Compliance readiness gate per cluster + proof.json.
  verify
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
