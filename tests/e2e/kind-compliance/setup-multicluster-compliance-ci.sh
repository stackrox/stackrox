#!/usr/bin/env bash
# @language: bash
set -euo pipefail
umask 077

SUITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=../../../scripts/lib.sh
source "$SUITE_DIR/../../../scripts/lib.sh"

[[ $# -le 1 ]] || die "usage: ${0##*/} [compliance|admission]"
suite="${1:-compliance}"
case "$suite" in
  compliance|admission) ;;
  *) die "unknown suite '$suite' (expected compliance or admission)" ;;
esac
: "${CLUSTERS_FILE:?set CLUSTERS_FILE to the kind-ocp inventory}"
: "${WORK:?set WORK to a fresh private directory}"
: "${MAIN_IMAGE_TAG:?set MAIN_IMAGE_TAG to the StackRox image tag}"
WORK="$(CDPATH='' cd -- "$WORK" && pwd -P)"

ROXIE="$SUITE_DIR/../../../scripts/roxie.sh"
CO_NS=openshift-compliance

# kind-ocp produces the inventory: exactly two clusters, kubeconfigs under
# its state tree, and kind's context already current in each kubeconfig.
mapfile -t names < <(jq -r 'keys[]' -- "$CLUSTERS_FILE")
(( ${#names[@]} == 2 )) || die "expected exactly two clusters in $CLUSTERS_FILE"
kubeconfigs=()
for name in "${names[@]}"; do
  kubeconfig="$(jq -r --arg name "$name" '.[$name].kubeconfig' -- "$CLUSTERS_FILE")"
  context_name="$(jq -r --arg name "$name" '.[$name].context' -- "$CLUSTERS_FILE")"
  [[ -f "$kubeconfig" ]] || die "missing kubeconfig for $name"
  # roxie deploys through the kubeconfig's current context, so the inventory
  # context must match it before any write.
  current="$(kubectl --kubeconfig="$kubeconfig" config current-context)"
  [[ "$current" == "$context_name" ]] \
    || die "kubeconfig for $name has current context '$current', expected inventory context '$context_name'"
  kubectl --kubeconfig="$kubeconfig" --context "$context_name" --request-timeout=30s get --raw /readyz >/dev/null
  kubeconfigs+=("$kubeconfig")
done

install_co() {
  local csv phase pb status remaining
  kubectl create namespace "$CO_NS" --dry-run=client -o yaml | kubectl --request-timeout=30s apply -f -
  kubectl --request-timeout=30s apply -f "$SUITE_DIR/yaml/compliance-operator.yaml"

  info "waiting for the Compliance Operator CSV"
  while :; do
    csv="$(kubectl --request-timeout=30s -n "$CO_NS" get subscription compliance-operator-sub \
      -o jsonpath='{.status.currentCSV}' 2>/dev/null || true)"
    # The catalog's declared channel head may not match the CSV it ships.
    if [[ -z "$csv" ]] || ! kubectl --request-timeout=30s -n "$CO_NS" get csv "$csv" >/dev/null 2>&1; then
      csv="$(kubectl --request-timeout=30s -n "$CO_NS" get csv -o name 2>/dev/null \
        | sed -n 's#.*/\(compliance-operator\..*\)#\1#p' | head -1 || true)"
    fi
    [[ -n "$csv" ]] && break
    (( SECONDS < co_deadline )) || die "Subscription/compliance-operator-sub did not resolve an installable CSV"
    sleep 5
  done

  info "waiting for CSV/$csv to reach Succeeded"
  while :; do
    phase="$(kubectl --request-timeout=30s -n "$CO_NS" get csv "$csv" \
      -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == Succeeded ]] && break
    (( SECONDS < co_deadline )) || die "CSV/$csv did not reach Succeeded (last: ${phase:-none})"
    sleep 10
  done
  remaining=$((co_deadline - SECONDS))
  (( remaining > 0 )) || die "timed out waiting for deployment/compliance-operator"
  kubectl -n "$CO_NS" rollout status deploy/compliance-operator --timeout="${remaining}s"

  for pb in ocp4 rhcos4; do
    info "waiting for ProfileBundle/$pb to become VALID"
    while :; do
      status="$(kubectl --request-timeout=30s -n "$CO_NS" get profilebundle "$pb" \
        -o jsonpath='{.status.dataStreamStatus}' 2>/dev/null || true)"
      [[ "$status" == VALID ]] && break
      (( SECONDS < co_deadline )) || die "ProfileBundle/$pb did not become VALID (last: ${status:-none})"
      sleep 10
    done
  done
}

install_group() (
  github_group "$1"
  shift
  trap github_endgroup EXIT
  "$@"
)

if [[ "$suite" == compliance ]]; then
  # Share the budget across both installs so the setup step still has time for roxie.
  co_deadline=$((SECONDS + 25 * 60))
  for i in "${!names[@]}"; do
    KUBECONFIG="${kubeconfigs[i]}" install_group "Installing Compliance Operator on ${names[i]}" install_co
  done
fi

roxie_args=(--skip-user-config --tag "$MAIN_IMAGE_TAG" --set roxie.imageRegistry=quay.io/stackrox-io)
central_args=()
if [[ "$suite" == admission ]]; then
  # The admission cases match only deployment metadata, so no scanner is provisioned.
  central_args+=(--set central.spec.scannerV4.scannerComponent=Disabled)
fi
# Keep roxie's CA with the envrc so both are available to later steps.
# Disconnect stdin so roxie does not print the password in a local terminal.
# The scanner opt-out must follow --config: roxie merges --config and --set in
# command-line order, so an earlier --set would be overridden by the file.
KUBECONFIG="${kubeconfigs[0]}" TMPDIR="$WORK" install_group "Deploying Central on ${names[0]}" \
  "$ROXIE" deploy central "${roxie_args[@]}" \
  --config "$SUITE_DIR/yaml/roxie-central.yaml" "${central_args[@]}" \
  --envrc "$WORK/roxie.envrc" </dev/null
# shellcheck source=/dev/null
source "$WORK/roxie.envrc"
: "${API_ENDPOINT:?roxie did not provide API_ENDPOINT}"
: "${ROX_ADMIN_PASSWORD:?roxie did not provide ROX_ADMIN_PASSWORD}"

secured_args=()
if [[ "$suite" == admission ]]; then
  # Fail-closed: an unavailable webhook rejects creates on both peers, so an
  # allowed create still proves the webhook was up and the policy is out of
  # scope instead of silently passing.
  secured_args+=(--set securedCluster.spec.admissionControl.failurePolicy=Fail)
fi

for i in "${!names[@]}"; do
  KUBECONFIG="${kubeconfigs[i]}" install_group "Deploying SecuredCluster on ${names[i]}" \
    "$ROXIE" deploy secured-cluster "${roxie_args[@]}" \
    --config "$SUITE_DIR/yaml/roxie-secured-cluster.yaml" \
    --set "securedCluster.spec.clusterName=${names[i]}" \
    --set "securedCluster.spec.centralEndpoint=$API_ENDPOINT" \
    "${secured_args[@]}" </dev/null
done
