#!/usr/bin/env bats

# Tests for the identity-binding logic of the multi-cluster e2e framework
# (tests/e2e/kind-multicluster/setup-multicluster-ci.sh), sourced with a
# stubbed kubectl and Central API: duplicate-context rejection, and verify()
# failing when one live cluster would count as two.
#
# This test suite can be run using:
#
#   bats tests/e2e/bats/kind_multicluster_framework.bats

# shellcheck disable=SC1091
load "../../../scripts/test_helpers.bats"

FRAMEWORK="${BATS_TEST_DIRNAME}/../kind-multicluster/setup-multicluster-ci.sh"

setup() {
    # WORK must be set before sourcing: sourcing applies the MC_* defaults.
    WORK="${BATS_TEST_TMPDIR}/work"
    export WORK
    # shellcheck source=../kind-multicluster/setup-multicluster-ci.sh
    source "${FRAMEWORK}"
    # Fake staged kubeconfigs for clusters "a" and "b" (contexts kind-a/kind-b).
    touch "$WORK/kc/a" "$WORK/kc/b"
    echo "central.example.com" >"${STATE_DIR}/api-endpoint"
    echo "test-password" >"${STATE_DIR}/admin-password"
}

# kubectl stub answering kube-system UID queries with a fixed UID per staged
# kubeconfig ($1 = uid of cluster a, $2 = uid of b); "FAIL" makes that
# cluster's lookup exit 1, to exercise the cluster_uid retry path. $3
# overrides the scanner-v4-matcher Availability answer (default True) for
# the scanning gate: "False" makes the matcher never Available.
stub_kubectl() {
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    cat >"${stub_dir}/kubectl" <<EOF
#!/usr/bin/env bash
case "\$*" in
    *scanner-v4-matcher*) echo "${3:-True}"; exit 0 ;;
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

# Override central_record_state (the only Central API seam verify touches)
# with a canned "<id><TAB><systemNamespaceId>" record per cluster
# ($1 = cluster a's record, $2 = cluster b's; empty = no record).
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

@test "verify fails when fewer contexts than expected are provided" {
    MC_CLUSTER_COUNT=2
    MC_CLUSTER_CONTEXTS="kind-a"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    run verify
    assert_failure
    assert_output --partial "MC_CLUSTER_CONTEXTS has 1 contexts, MC_CLUSTER_COUNT=2"
}

@test "deploy derives default contexts and refuses without staged kubeconfigs" {
    # A roxie stub that records its invocation: reaching roxie fails the
    # test.
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    printf '#!/usr/bin/env bash\ntouch "%s/roxie-called"\n' "${BATS_TEST_TMPDIR}" >"${stub_dir}/roxie"
    chmod +x "${stub_dir}/roxie"
    PATH="${stub_dir}:${PATH}"
    export PATH ROXIE="${stub_dir}/roxie" MAIN_IMAGE_TAG=stub-tag

    # Default derivation (prefix mc-ci, count 2) + guard: no kubeconfig
    # staged for mc-ci-1, so deploy must die before the first roxie call.
    run main deploy

    assert_failure
    assert_output --partial "no staged kubeconfig for 'mc-ci-1'"
    [[ ! -e "${BATS_TEST_TMPDIR}/roxie-called" ]]
}

@test "write_central_config renders Scanner V4 enabled on the minimal bundle" {
    # Values are stubs: only the scannerV4 block is asserted. Real envsubst.
    # Adjacent-line assertions: a swapped env value or a setting moved to the
    # wrong component must fail, unlike independent greps.
    MAIN_IMAGE_TAG=stub-tag MC_IMAGE_REGISTRY=stub-registry ROX_NS=stackrox \
      write_central_config
    [[ -s "$WORK/roxie-central.yaml" ]]
    run grep -A1 "name: SCANNER_V4_MATCHER_READINESS" "$WORK/roxie-central.yaml"
    assert_output --partial "value: vulnerability"
    run grep -A1 "name: SCANNER_V4_MATCHER_VULNERABILITY_VERSION" "$WORK/roxie-central.yaml"
    assert_output --partial "value: ci-minimal-bab3cec6e362f74bbe0c4f6a2e552ce1bac983feb836c449929f20cfd88bf4ce"
    run grep -A3 "matcher:" "$WORK/roxie-central.yaml"
    assert_output --partial "autoScaling: Disabled"
    assert_output --partial "replicas: 1"
    run grep -A3 "indexer:" "$WORK/roxie-central.yaml"
    assert_output --partial "replicas: 1"
    run grep -B2 -A3 "scannerComponent" "$WORK/roxie-central.yaml"
    assert_output --partial "Enabled"
}

@test "write_secured_cluster_config keeps the local scanner disabled" {
    MAIN_IMAGE_TAG=stub-tag MC_IMAGE_REGISTRY=stub-registry ROX_NS=stackrox \
      CLUSTER_NAME=a CENTRAL_ENDPOINT=https://stub \
      write_secured_cluster_config a https://stub
    run grep -A1 "scannerComponent" "$WORK/roxie-secured-cluster-a.yaml"
    assert_output --partial "Disabled"
}

@test "verify fails when the scanner-v4-matcher never becomes Available" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="0"
    stub_kubectl "uid-a" "uid-b" "False"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    run verify
    assert_failure
    assert_output --partial "scanning gate (verify_scanning) failed"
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
    # The failed lookup must not abort verification: both rows are present.
    run jq -c '[.clusters[] | [.name, .ready, .kubeSystemUid]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",true,"uid-a"],["b",false,""]]'
    run jq -r '.clusters[1].error' "${STATE_DIR}/proof.json"
    assert_output --partial "kube-system UID lookup failed for 'b'"
}

@test "verify fails when Central records report swapped live identities" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="0"
    stub_kubectl "uid-a" "uid-b"
    # Distinct records with distinct ids, each bound to the OTHER cluster's
    # live UID: a name-only join cannot catch this.
    stub_central $'cid-a\tuid-b' $'cid-b\tuid-a'
    run verify
    assert_failure
    run jq -c '[.clusters[] | [.name, .ready, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a",false,""],["b",false,""]]'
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
    # Cluster b's record exists at once but its systemNamespaceId appears
    # only after Sensor's first connect. The state lives in a file because
    # the stub runs in a command substitution: each poll is a fresh subshell,
    # so variables set in one poll do not survive to the next.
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
