#!/usr/bin/env bats

setup_file() {
  : "${WORK:?set WORK to the private suite workspace}"
  # The suite selects cases per mode via bats --filter-tags, added in 1.8.0.
  bats_require_minimum_version 1.8.0
  umask 077
  rm -f -- "$WORK/cluster-ids.json"
}

setup() {
  # shellcheck source=../../../scripts/lib.sh
  source "$BATS_TEST_DIRNAME/../../../scripts/lib.sh"
  # shellcheck source=verify-helpers.bash
  source "$BATS_TEST_DIRNAME/verify-helpers.bash"

  inventory="$(verify_inventory "${CLUSTERS_FILE:?set CLUSTERS_FILE to the kind-ocp inventory}")"
  timeout="${TIMEOUT_RESULTS:-600}"
  [[ "$timeout" =~ ^[1-9][0-9]*$ ]] || die "TIMEOUT_RESULTS must be a positive integer"
  unset API_ENDPOINT ROX_ADMIN_PASSWORD
  # shellcheck source=/dev/null
  source "$WORK/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" && -n "${ROX_ADMIN_PASSWORD:-}" ]] \
    || die "roxie.envrc must supply API_ENDPOINT and ROX_ADMIN_PASSWORD"
}

# bats test_tags=compliance,admission
@test "Live clusters are registered in Central" {
  local ids
  ids="$(verify_clusters "$inventory" "$timeout")"
  echo "Verified Central cluster IDs: $ids"
  printf '%s\n' "$ids" >"$WORK/cluster-ids.json.tmp"
  mv -- "$WORK/cluster-ids.json.tmp" "$WORK/cluster-ids.json"
}

# bats test_tags=compliance
@test "Scanner V4 completes a functional image scan" {
  local central
  central="$(jq -c '.[0]' <<<"$inventory")"
  verify_scanning "$central" quay.io/prometheus/busybox:latest "$timeout"
}

# bats test_tags=admission
@test "Both validating webhooks are fail-closed for Deployment creates" {
  verify_webhooks "$inventory" "$timeout"
}
