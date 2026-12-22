#!/usr/bin/env bats

setup_file() {
  : "${WORK:?set WORK to the private suite workspace}"
  umask 077
  rm -f -- "$WORK/cluster-ids.json"
}

setup() {
  # shellcheck source=../../../scripts/lib.sh
  source "$BATS_TEST_DIRNAME/../../../scripts/lib.sh"
  # shellcheck source=../kind-multicluster/verify.sh
  source "$BATS_TEST_DIRNAME/../kind-multicluster/verify.sh"

  inventory="$(verify_inventory "${CLUSTERS_FILE:?set CLUSTERS_FILE to the kind-ocp inventory}")"
  timeout="${TIMEOUT_RESULTS:-600}"
  [[ "$timeout" =~ ^[1-9][0-9]*$ ]] || die "TIMEOUT_RESULTS must be a positive integer"
  unset API_ENDPOINT ROX_ADMIN_PASSWORD
  # shellcheck source=/dev/null
  source "$WORK/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" && -n "${ROX_ADMIN_PASSWORD:-}" ]] \
    || die "roxie.envrc must supply API_ENDPOINT and ROX_ADMIN_PASSWORD"
}

teardown_file() {
  # Publish for Go only when both independent cases passed.
  if [[ -s "$BATS_FILE_TMPDIR/cluster-ids.json" && -f "$BATS_FILE_TMPDIR/scanner-ok" ]]; then
    mv -- "$BATS_FILE_TMPDIR/cluster-ids.json" "$WORK/cluster-ids.json"
  fi
}

@test "Live clusters are registered in Central" {
  local ids
  ids="$(verify_clusters "$inventory" "$timeout")"
  echo "Verified Central cluster IDs: $ids"
  printf '%s\n' "$ids" >"$BATS_TEST_TMPDIR/cluster-ids.json"
  mv -- "$BATS_TEST_TMPDIR/cluster-ids.json" "$BATS_FILE_TMPDIR/cluster-ids.json"
}

@test "Scanner V4 completes a functional image scan" {
  local central
  central="$(jq -c '.[0]' <<<"$inventory")"
  verify_scanning "$central" quay.io/prometheus/busybox:latest "$timeout"
  touch "$BATS_FILE_TMPDIR/scanner-ok"
}
