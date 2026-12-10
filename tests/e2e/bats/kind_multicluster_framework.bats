#!/usr/bin/env bats

# Tests for the identity-binding logic of the multi-cluster e2e framework
# (tests/e2e/kind-multicluster/setup-multicluster-ci.sh): duplicate context
# rejection, and verify() failing when one live cluster would count as two --
# including via Central records whose reported systemNamespaceId does not
# match the staged cluster's live UID. The framework is sourced with a
# stubbed kubectl and an overridden Central API seam, so no real cluster or
# Central is needed.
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

# Override central_record_state -- the only Central API seam verify touches
# -- with a canned "<id><TAB><systemNamespaceId>" record per cluster
# ($1 = cluster a's record, $2 = cluster b's, written with $'...\t...';
# empty = no record with that name).
stub_central() {
    central_state_a="${1}"
    central_state_b="${2}"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    central_record_state() {
        case "$1" in
            a) printf '%s' "${central_state_a}" ;;
            b) printf '%s' "${central_state_b}" ;;
            *) return 1 ;;
        esac
    }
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
    stub_central $'cid-a\tuid-same' $'cid-b\tuid-same'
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
    stub_central $'cid-same\tuid-a' $'cid-same\tuid-b'
    run verify
    assert_failure
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "same Central cluster id as 'a'"
}

@test "verify fails when no Central record appears" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="0"
    stub_kubectl "uid-a" "uid-b"
    stub_central "" ""
    run verify
    assert_failure
    run jq -c '[.clusters[] | [.name, .ready, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",false,""],["b",false,""]]'
    run jq -r '.clusters[0].error' "${STATE_DIR}/proof.json"
    assert_output --partial "no Central record named 'a' appeared"
}

@test "verify fails and keeps every row when a UID lookup keeps failing" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="0"
    stub_kubectl "uid-a" "FAIL"
    stub_central $'cid-a\tuid-a' ""
    run verify
    assert_failure
    # The failed lookup on the second cluster must not abort verification:
    # both rows are present, the failing one not-ready with the reason.
    run jq -c '[.clusters[] | [.name, .ready, .kubeSystemUid]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",true,"uid-a"],["b",false,""]]'
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "kube-system UID lookup failed for 'b'"
}

@test "verify fails when Central records report swapped live identities" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="0"
    stub_kubectl "uid-a" "uid-b"
    # A name-only join cannot catch this: distinct records with distinct
    # ids, but each bound to the OTHER cluster's live UID.
    stub_central $'cid-a\tuid-b' $'cid-b\tuid-a'
    run verify
    assert_failure
    run jq -c '[.clusters[] | [.name, .ready, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",false,""],["b",false,""]]'
    # Each failing row must carry BOTH the observed live UID and the
    # Central-reported one.
    run jq -r '.clusters[0].error' "${STATE_DIR}/proof.json"
    assert_output --partial "reports systemNamespaceId 'uid-b'"
    assert_output --partial "live kube-system UID is 'uid-a'"
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "reports systemNamespaceId 'uid-a'"
    assert_output --partial "live kube-system UID is 'uid-b'"
}

@test "verify tolerates the record's UID appearing only after sensor connect" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    # Cluster b's record exists at once, but its systemNamespaceId is
    # populated only after Sensor's first successful connect. The record
    # state lives in a file because the stub runs inside a command
    # substitution: each poll is a fresh subshell, so shell variables set
    # in one poll do not survive to the next.
    b_state_file="${BATS_TEST_TMPDIR}/b_record_state"
    printf '%s' $'cid-b\t' >"${b_state_file}"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    central_record_state() {
        case "$1" in
            a) printf '%s' $'cid-a\tuid-a' ;;
            b)
                local current
                current="$(cat "${b_state_file}")"
                # Sensor connects before the next poll.
                printf '%s' $'cid-b\tuid-b' >"${b_state_file}"
                printf '%s' "${current}"
                ;;
            *) return 1 ;;
        esac
    }
    run verify
    assert_success
    run jq -c '[.clusters[] | [.name, .ready, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",true,"cid-a"],["b",true,"cid-b"]]'
}

@test "verify fails when the cluster_ready gate fails" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    cluster_ready() { return 1; }
    run verify
    assert_failure
    run jq -r '.clusters[0].error' "${STATE_DIR}/proof.json"
    assert_output --partial "readiness gate (cluster_ready) failed"
}

@test "verify passes and records live and Central identities per cluster" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    run verify
    assert_success
    run jq -c '[.clusters[] | [.name, .kubeSystemUid, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a","uid-a","cid-a"],["b","uid-b","cid-b"]]'
}
