#!/usr/bin/env bash
# @language: bash
set -euo pipefail
umask 077

SUITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=../../../scripts/lib.sh
source "$SUITE_DIR/../../../scripts/lib.sh"

[[ $# -eq 0 ]] || die "usage: ${0##*/}"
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
  [[ -f "$kubeconfig" ]] || die "missing kubeconfig for $name"
  kubectl --kubeconfig="$kubeconfig" --request-timeout=30s get --raw /readyz >/dev/null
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

roxie_args=(--skip-user-config --tag "$MAIN_IMAGE_TAG" --set roxie.imageRegistry=quay.io/stackrox-io)
# roxie applies --config and --set in argv order, so the Central overrides
# must follow the --config flag in the invocation below or the config file's
# values win.
central_overrides=()

# Lean fixture for cases that need neither a Compliance Operator nor a
# scanner (e.g. the sensor-recovery case): skip the CO install and disable
# Central Scanner V4 so the fixture pulls no scanner images.
if [[ "${LEAN_FIXTURE:-}" == "true" ]]; then
  info "LEAN_FIXTURE=true: skipping the Compliance Operator install and disabling Central Scanner V4"
  central_overrides+=(--set "central.spec.scannerV4.scannerComponent=Disabled")
else
  # Share the budget across both installs so the setup step still has time for roxie.
  co_deadline=$((SECONDS + 25 * 60))
  for i in "${!names[@]}"; do
    KUBECONFIG="${kubeconfigs[i]}" install_group "Installing Compliance Operator on ${names[i]}" install_co
  done
fi

# Keep roxie's CA with the envrc so both are available to later steps.
# Disconnect stdin so roxie does not print the password in a local terminal.
KUBECONFIG="${kubeconfigs[0]}" TMPDIR="$WORK" install_group "Deploying Central on ${names[0]}" \
  "$ROXIE" deploy central --config "$SUITE_DIR/yaml/roxie-central.yaml" \
  "${roxie_args[@]}" "${central_overrides[@]}" --envrc "$WORK/roxie.envrc" </dev/null
# shellcheck source=/dev/null
source "$WORK/roxie.envrc"
: "${API_ENDPOINT:?roxie did not provide API_ENDPOINT}"
: "${ROX_ADMIN_PASSWORD:?roxie did not provide ROX_ADMIN_PASSWORD}"

for i in "${!names[@]}"; do
  KUBECONFIG="${kubeconfigs[i]}" install_group "Deploying SecuredCluster on ${names[i]}" \
    "$ROXIE" deploy secured-cluster "${roxie_args[@]}" \
    --config "$SUITE_DIR/yaml/roxie-secured-cluster.yaml" \
    --set "securedCluster.spec.clusterName=${names[i]}" \
    --set "securedCluster.spec.centralEndpoint=$API_ENDPOINT" </dev/null
done
