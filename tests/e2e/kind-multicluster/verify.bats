#!/usr/bin/env bats

setup_file() {
  : "${WORK:?set WORK to the private suite workspace}"
  umask 077
  rm -f -- "$WORK/cluster-ids.json"
}

setup() {
  # shellcheck source=../../../scripts/lib.sh
  source "$BATS_TEST_DIRNAME/../../../scripts/lib.sh"
  # shellcheck source=../kind-compliance/verify-helpers.bash
  source "$BATS_TEST_DIRNAME/../kind-compliance/verify-helpers.bash"

  inventory="$(verify_inventory "${CLUSTERS_FILE:?set CLUSTERS_FILE to the kind-ocp inventory}")"
  timeout="${TIMEOUT_RESULTS:-600}"
  [[ "$timeout" =~ ^[1-9][0-9]*$ ]] || die "TIMEOUT_RESULTS must be a positive integer"
  unset API_ENDPOINT ROX_ADMIN_PASSWORD
  # shellcheck source=/dev/null
  source "$WORK/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" && -n "${ROX_ADMIN_PASSWORD:-}" ]] \
    || die "roxie.envrc must supply API_ENDPOINT and ROX_ADMIN_PASSWORD"
}

# Reuses the compliance suite's live kube-system UID-to-Central-ID check to
# produce the verified cluster IDs that TestMultiClusterSensorRecovery loads.
@test "Live clusters are registered in Central" {
  local ids
  ids="$(verify_clusters "$inventory" "$timeout")"
  echo "Verified Central cluster IDs: $ids"
  printf '%s\n' "$ids" >"$WORK/cluster-ids.json.tmp"
  mv -- "$WORK/cluster-ids.json.tmp" "$WORK/cluster-ids.json"
}

# The first inventory entry hosts Central; LEAN_FIXTURE disables its Scanner
# V4, so no scanner deployment may exist there. The inventory read is
# bounded like the helpers' own requests.
@test "Lean fixture runs Central without a scanner" {
  local central deployments
  central="$(jq -c '.[0]' <<<"$inventory")"
  deployments="$(verify_kubectl "$central" -n "${ROX_NS:-stackrox}" --request-timeout=30s \
    get deployments -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')" || return 1
  if grep -q '^scanner' <<<"$deployments"; then
    echo "scanner deployments must not exist in the lean fixture:" >&2
    grep '^scanner' <<<"$deployments" >&2
    return 1
  fi
}
