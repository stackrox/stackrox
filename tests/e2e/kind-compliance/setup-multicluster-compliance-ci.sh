#!/usr/bin/env bash
# @language: bash
set -euo pipefail
umask 077

die() { printf '%s\n' "$*" >&2; exit 1; }

[[ $# -eq 0 ]] || die "usage: ${0##*/}"
: "${CLUSTERS_FILE:?set CLUSTERS_FILE to the kind-ocp inventory}"
: "${WORK:?set WORK to a fresh private directory}"
: "${MAIN_IMAGE_TAG:?set MAIN_IMAGE_TAG to the StackRox image tag}"
WORK="$(CDPATH='' cd -- "$WORK" && pwd -P)"

SUITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROXIE="$SUITE_DIR/../../../scripts/roxie.sh"
CO_NS=openshift-compliance

# KUBECONFIG is a single file, not a colon-separated list.
inventory="$(jq -ces '
  if length == 1 then .[0] else empty end
  | select(type == "object" and length == 2)
  | select(all(to_entries[];
      (.key | test("\\A[a-z0-9][a-z0-9-]*\\z"))
      and .value.context == ("kind-" + .key)
      and (.value.kubeconfig | type == "string" and length > 0
           and (test("[:\u0000\r\n]") | not))
    ))
' -- "$CLUSTERS_FILE")" || die "expected two kind-ocp inventory entries with kubeconfigs and matching contexts"
mapfile -t names < <(jq -r 'keys[]' <<<"$inventory")
kubeconfigs=()
for name in "${names[@]}"; do
  kubeconfig="$(jq -r --arg name "$name" '.[$name].kubeconfig' <<<"$inventory")"
  [[ -f "$kubeconfig" ]] || die "missing kubeconfig for $name"
  [[ ! "$kubeconfig" -ef "${kubeconfigs[0]:-}" ]] || die "clusters must use distinct kubeconfigs"
  [[ "$(kubectl --kubeconfig="$kubeconfig" config current-context)" == "kind-$name" ]] \
    || die "unexpected current context in kubeconfig for $name"
  kubectl --kubeconfig="$kubeconfig" --request-timeout=30s get --raw /readyz >/dev/null
  kubeconfigs+=("$kubeconfig")
done

install_co() {
  local csv phase pb status remaining
  kubectl create namespace "$CO_NS" --dry-run=client -o yaml | kubectl --request-timeout=30s apply -f -
  kubectl --request-timeout=30s apply -f "$SUITE_DIR/yaml/compliance-operator.yaml"

  echo "waiting for the Compliance Operator CSV"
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

  echo "waiting for CSV/$csv to reach Succeeded"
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
    echo "waiting for ProfileBundle/$pb to become VALID"
    while :; do
      status="$(kubectl --request-timeout=30s -n "$CO_NS" get profilebundle "$pb" \
        -o jsonpath='{.status.dataStreamStatus}' 2>/dev/null || true)"
      [[ "$status" == VALID ]] && break
      (( SECONDS < co_deadline )) || die "ProfileBundle/$pb did not become VALID (last: ${status:-none})"
      sleep 10
    done
  done
}

# Share the budget across both installs so the setup step still has time for roxie.
co_deadline=$((SECONDS + 25 * 60))
for i in "${!names[@]}"; do
  echo "installing Compliance Operator on ${names[i]}"
  KUBECONFIG="${kubeconfigs[i]}" install_co
done

roxie_args=(--skip-user-config --tag "$MAIN_IMAGE_TAG" --set roxie.imageRegistry=quay.io/stackrox-io)
echo "deploying Central on ${names[0]}"
# Keep roxie's CA with the envrc so both are available to later steps.
# Disconnect stdin so roxie does not print the password in a local terminal.
KUBECONFIG="${kubeconfigs[0]}" TMPDIR="$WORK" "$ROXIE" deploy central "${roxie_args[@]}" \
  --config "$SUITE_DIR/yaml/roxie-central.yaml" --envrc "$WORK/roxie.envrc" </dev/null
# shellcheck source=/dev/null
source "$WORK/roxie.envrc"
: "${API_ENDPOINT:?roxie did not provide API_ENDPOINT}"
: "${ROX_ADMIN_PASSWORD:?roxie did not provide ROX_ADMIN_PASSWORD}"

for i in "${!names[@]}"; do
  echo "deploying SecuredCluster on ${names[i]}"
  KUBECONFIG="${kubeconfigs[i]}" "$ROXIE" deploy secured-cluster "${roxie_args[@]}" \
    --config "$SUITE_DIR/yaml/roxie-secured-cluster.yaml" \
    --set "securedCluster.spec.clusterName=${names[i]}" \
    --set "securedCluster.spec.centralEndpoint=$API_ENDPOINT" </dev/null
done
