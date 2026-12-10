#!/usr/bin/env bats

# Tests for the inventory-integrity logic of the multi-cluster e2e framework
# (tests/e2e/kind-multicluster/setup-multicluster-ci.sh): duplicate context
# rejection, and verify() failing when one live cluster would count as two.
# The framework is sourced with a stubbed kubectl and overridden cluster
# queries, so no real cluster or Central is needed.
#
# This test suite can be run using:
#
#   bats tests/e2e/bats/kind_multicluster_framework.bats

# shellcheck disable=SC1091
load "../../../scripts/test_helpers.bats"

FRAMEWORK="${BATS_TEST_DIRNAME}/../kind-multicluster/setup-multicluster-ci.sh"

setup() {
    # Sourcing applies set -euo pipefail and the MC_* defaults; WORK must be
    # set before so the state lands in the per-test tmpdir.
    WORK="${BATS_TEST_TMPDIR}/work"
    export WORK
    # shellcheck source=../kind-multicluster/setup-multicluster-ci.sh
    source "${FRAMEWORK}"
    # Fake staged kubeconfigs for clusters "a" and "b" (contexts kind-a/kind-b).
    touch "$WORK/kc/a" "$WORK/kc/b"
    echo "central.example.com" >"${STATE_DIR}/api-endpoint"
    echo "test-password" >"${STATE_DIR}/admin-password"
}

# Put a kubectl stub first on PATH that answers kube-system UID queries with
# a fixed UID per staged kubeconfig ($1 = uid of cluster a, $2 = uid of b);
# "FAIL" makes the lookup for that cluster exit 1, to exercise the
# cluster_uid retry path.
stub_kubectl() {
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    cat >"${stub_dir}/kubectl" <<EOF
#!/usr/bin/env bash
case "\$*" in
    */kc/a*) uid="${1}" ;;
    */kc/b*) uid="${2}" ;;
    *) uid="uid-other" ;;
esac
if [[ "\$uid" == "FAIL" ]]; then
    exit 1
fi
echo "\$uid"
EOF
    chmod +x "${stub_dir}/kubectl"
    PATH="${stub_dir}:${PATH}"
    export PATH
}

@test "require_unique_contexts rejects duplicate entries" {
    MC_CLUSTER_CONTEXTS="kind-a kind-a"
    run require_unique_contexts
    assert_failure
    assert_output --partial "duplicate context 'kind-a'"
}

@test "require_unique_contexts accepts distinct entries" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    run require_unique_contexts
    assert_success
}

@test "verify fails when two contexts alias one live cluster" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-same" "uid-same"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 0; }
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_id_for() { echo "cid-${1}"; }
    run verify
    assert_failure
    run jq -c '[.clusters[] | [.name, .ready]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",true],["b",false]]'
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "same live cluster as 'a'"
}

@test "verify fails when two clusters share one Central cluster id" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 0; }
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_id_for() { echo "cid-same"; }
    run verify
    assert_failure
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "same Central cluster id as 'a'"
}

@test "verify fails when a cluster never registers in Central" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 1; }
    run verify
    assert_failure
    run jq -c '[.clusters[] | [.name, .ready, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",false,""],["b",false,""]]'
}

@test "verify fails and keeps every row when a UID lookup keeps failing" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS=0
    stub_kubectl "uid-a" "FAIL"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 0; }
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_id_for() { echo "cid-${1}"; }
    run verify
    assert_failure
    # The failed lookup on the second cluster must not abort verification:
    # both rows are present, the failing one not-ready with the reason.
    run jq -c '[.clusters[] | [.name, .ready, .kubeSystemUid]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",true,"uid-a"],["b",false,""]]'
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "kube-system UID lookup failed for 'b'"
}

@test "verify passes and records live and Central identities per cluster" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 0; }
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_id_for() { echo "cid-${1}"; }
    run verify
    assert_success
    run jq -c '[.clusters[] | [.name, .kubeSystemUid, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a","uid-a","cid-a"],["b","uid-b","cid-b"]]'
}
