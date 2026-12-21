#!/usr/bin/env bash
# @language: bash
#
# Compliance suite on the multi-cluster kind-ocp framework: sources
# ../kind-multicluster/setup-multicluster-ci.sh (prechecks, kubeconfig
# staging, roxie deploy, verify) and adds the compliance half -- a real
# Compliance Operator installed via OLM per cluster, and a compliance
# readiness gate (registered in Central, CO integration HEALTHY, a real
# profile synced). The test assertions live in
# tests/compliance_operator_v2_multicluster_test.go.
#
# USAGE:
#   setup-multicluster-compliance-ci.sh up        # CO + StackRox + verify
#   setup-multicluster-compliance-ci.sh verify    # re-run verification only
#
# KEY ENV added by THIS script (the framework's env -- MC_CLUSTER_CONTEXTS,
# MC_CLUSTER_COUNT, KUBECONFIG, MAIN_IMAGE_TAG, MC_IMAGE_REGISTRY, ROXIE,
# ROX_ADMIN_PASSWORD, TIMEOUT_RESULTS -- is documented in the framework
# script; all have defaults; override in CI):
#   MC_CLUSTER_PREFIX=co-ci             kind-ocp cluster name prefix (this
#                                       suite's own default, so its clusters
#                                       and $WORK never collide with the
#                                       framework's mc-ci ones)
#   WORK=<tmp>/kind-co-ci/<prefix>      state/work dir (charts, kubeconfigs,
#                                       admin password, proof.json)
#   CO_CATALOG_IMAGE=...@sha256:...     CO catalog pin. The operator (CSV) and
#                                       content (ProfileBundle) images both
#                                       come from this catalog's CSV, so this
#                                       digest is the deliberate pin -- it
#                                       pins the catalog, not the mutable-tag
#                                       images the CSV references (see the
#                                       suite README's known limitations).
#   REAL_PROFILE_NAME=ocp4-cis          a real profile to gate readiness on,
#                                       once it has synced to Central
#   TIMEOUT_ROLLOUT=900                 seconds (CO install + rollout waits)
#
# REQUIRES: kubectl, roxie (or scripts/roxie.sh + network to fetch it), jq,
#           envsubst.
#           kind-ocp (>= v0.3.0) and cloud-provider-kind are only needed
#           OUTSIDE, to create the clusters and their LB support.
#
# See tests/e2e/kind-compliance/README.md for the local-run recipe.
set -euo pipefail

SUITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Suite env before sourcing: the framework assigns its defaults via
# ${VAR:-...} at source time.
MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-co-ci}"
WORK="${WORK:-${TMPDIR:-/tmp}/kind-co-ci/${MC_CLUSTER_PREFIX}}"

# shellcheck source=../kind-multicluster/setup-multicluster-ci.sh
source "$SUITE_DIR/../kind-multicluster/setup-multicluster-ci.sh"

CO_CATALOG_IMAGE="${CO_CATALOG_IMAGE:-ghcr.io/complianceascode/compliance-operator-catalog@sha256:b5ad7b09f3fa12d99821b7768d6af54eba02e9328feb71c5aee7624401d5a3e8}"
CO_NS="openshift-compliance"
REAL_PROFILE_NAME="${REAL_PROFILE_NAME:-ocp4-cis}"
TIMEOUT_ROLLOUT="${TIMEOUT_ROLLOUT:-900}"

# ---------------------------------------------------------------------------
# Compliance Operator (full OpenShift fidelity, via kind-ocp's OLM)
# ---------------------------------------------------------------------------

# Install via OLM: CatalogSource + OperatorGroup + Subscription, then wait for
# the resolved CSV to succeed and the operator Deployment to roll out. The
# CatalogSource lives in the `olm` namespace, NOT openshift-marketplace:
# kind-ocp's OLM resolves Subscriptions only against CatalogSources in its
# own namespace.
install_co_olm() {
  info "installing Compliance Operator via OLM (catalog=$CO_CATALOG_IMAGE)"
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
  info "waiting for Subscription/compliance-operator-sub to resolve a CSV"
  # Every kubectl poll carries --request-timeout so a stalled request
  # cannot outlive the deadline check below it.
  local deadline="" csv phase
  deadline=$(( $(date +%s) + TIMEOUT_ROLLOUT ))
  csv=""
  while [[ -z "$csv" ]]; do
    csv="$(kubectl --request-timeout=30s -n "$CO_NS" get subscription compliance-operator-sub -o jsonpath='{.status.currentCSV}' 2>/dev/null || true)"
    # Fallback: the catalog's declared channel head name may not match the
    # CSV it actually ships; use whatever compliance-operator CSV OLM
    # installed. The lookup stays retryable so a transient kubectl failure
    # cannot abort setup before the deadline below.
    if [[ -z "$csv" ]] || ! kubectl --request-timeout=30s -n "$CO_NS" get csv "$csv" >/dev/null 2>&1; then
      csv="$(kubectl --request-timeout=30s -n "$CO_NS" get csv -o name 2>/dev/null \
        | sed -n 's#.*/\(compliance-operator\..*\)#\1#p' | head -1 || true)"
    fi
    [[ -n "$csv" ]] && break
    (( $(date +%s) >= deadline )) && die "Subscription/compliance-operator-sub did not resolve an installable CSV"
    sleep 5
  done
  info "waiting for CSV/$csv to reach phase Succeeded"
  while :; do
    phase="$(kubectl --request-timeout=30s -n "$CO_NS" get csv "$csv" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == "Succeeded" ]] && break
    (( $(date +%s) >= deadline )) && die "CSV/$csv did not reach Succeeded (last: ${phase:-none})"
    sleep 10
  done
  info "CSV/$csv Succeeded"
  kubectl -n "$CO_NS" rollout status deploy/compliance-operator --timeout="${TIMEOUT_ROLLOUT}s"
}

# Wait for the operator-created ProfileBundles to parse the content image and
# become VALID.
wait_profilebundles_valid() {
  local pb deadline st
  for pb in ocp4 rhcos4; do
    info "waiting for ProfileBundle/$pb to become VALID"
    deadline=$(( $(date +%s) + TIMEOUT_ROLLOUT ))
    while :; do
      st="$(kubectl --request-timeout=30s -n "$CO_NS" get profilebundle "$pb" -o jsonpath='{.status.dataStreamStatus}' 2>/dev/null || true)"
      [[ "$st" == "VALID" ]] && { info "  ProfileBundle/$pb VALID"; break; }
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
# Scanner opt-out and Central sizing (overrides of the framework's
# extendable hooks; verify()/deploy() call them)
# ---------------------------------------------------------------------------
# The suite's central config disables Scanner V4 (see yaml/roxie-central.yaml
# for why). The compliance fan-out never scans images; the scanner trio's
# ~1.3 CPU of requests on the Central cluster starves the co-located sensor
# pod (the last component scheduled) into Pending with "Insufficient cpu"
# on the shared 4-vCPU runner.
write_central_config() {
  MAIN_IMAGE_TAG="$MAIN_IMAGE_TAG" MC_IMAGE_REGISTRY="$MC_IMAGE_REGISTRY" ROX_NS="$ROX_NS" \
    envsubst "$CENTRAL_TEMPLATE_VARS" \
    <"$SUITE_DIR/yaml/roxie-central.yaml" >"$WORK/roxie-central.yaml"
}

# Framework hook contract: a suite that deploys no scanner overrides
# verify_scanning to return 0 (the framework's gate would otherwise wait
# for scanner-v4 indexer/matcher pods this deploy never creates).
verify_scanning() {
  info "scanning gate skipped: the compliance suite deploys no scanner"
  return 0
}

# ---------------------------------------------------------------------------
# Compliance readiness gate (override of the framework's extendable
# cluster_ready; verify() calls it per cluster)
# ---------------------------------------------------------------------------
# No scan is created here: Central rejects a second scan configuration
# reusing a profile already bound on a cluster, so a setup-side scan would
# collide with the Go test's -- the test creates its own.
cluster_ready() {
  local name="$1" cid="${2:-}" deadline status profiles
  info "waiting for cluster '$name' to be compliance-ready in Central"
  # The framework's verify passes the Central record id already validated
  # against the cluster's live identity; no name->id lookup is needed here.
  [[ -n "$cid" ]] || die "cluster_ready needs the validated Central cluster id"
  deadline=$(( $(date +%s) + TIMEOUT_RESULTS ))
  while :; do
    status="$(roxcurl /v2/compliance/integrations --connect-timeout 10 --max-time 30 2>/dev/null \
      | jq -r --arg c "$cid" '.integrations[]? | select(.clusterId==$c) | .status' | head -1)"
    profiles="$(roxcurl "/v2/compliance/profiles/cluster?clusterId=$cid" --connect-timeout 10 --max-time 30 2>/dev/null \
      | jq -r '.profiles[]?.name' 2>/dev/null)"
    if [[ "$status" == "HEALTHY" ]] && echo "$profiles" | grep -qx "$REAL_PROFILE_NAME"; then
      info "  cluster '$name' ($cid): CO HEALTHY, profiles synced"
      return 0
    fi
    (( $(date +%s) >= deadline )) && { warn "cluster '$name' not ready (cid=${cid:-none}, CO=${status:-none})"; return 1; }
    sleep 10
  done
}

up() {
  stage

  local name
  for name in $(cluster_names); do
    info "[kind-${name}] installing Compliance Operator"
    (
      # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
      export KUBECONFIG="$WORK/kc/$name"
      install_co
    )
  done

  deploy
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
