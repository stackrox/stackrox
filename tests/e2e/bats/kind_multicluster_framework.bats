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
# controls the scanner-v4-matcher deployment query for the scanning gate:
# unset/ok answers a current-rollout Available deployment; "fail" exits 1
# (a failed poll must count as not serving). Deployment branches match
# only the -o json queries; the -o wide and logs diagnostics fall through
# to the generic scanner-v4 branch.
stub_kubectl() {
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    cat >"${stub_dir}/kubectl" <<EOF
#!/usr/bin/env bash
case "\$*" in
    *"get deployment scanner-v4-indexer -o json"*)
        echo '{"metadata":{"generation":1},"status":{"observedGeneration":1,"replicas":1,"updatedReplicas":1,"availableReplicas":1,"conditions":[{"type":"Available","status":"True"}]}}'
        exit 0 ;;
    *"get deployment scanner-v4-matcher -o json"*)
        [[ "${3:-ok}" == "fail" ]] && exit 1
        echo '{"metadata":{"generation":1},"status":{"observedGeneration":1,"replicas":1,"updatedReplicas":1,"availableReplicas":1,"conditions":[{"type":"Available","status":"True"}]}}'
        exit 0 ;;
    *scanner-v4*)
        exit 0 ;;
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

# roxcurl override for the scan probe. roxcurl is a shell function
# (scripts/lib.sh) and functions shadow PATH binaries, so a PATH stub
# would be ignored — the real one must be replaced in kind: $1 = "ok"
# (default) answers a scan result carrying indexer= and matcher=
# attribution; "noattr" answers without matcher attribution (the probe
# must reject it); anything else fails the call outright.
stub_roxcurl() {
    ROXCURL_MODE="${1:-ok}"
    # shellcheck disable=SC2155  # override visible to verify's subshell
    roxcurl() {
        case "$ROXCURL_MODE" in
            ok)
                printf '%s\n' '{"scan":{"scanTime":"2026-12-18T21:00:00Z","scannerVersion":"indexer=5.1.0&matcher=5.1.0"}}'
                return 0 ;;
            noattr)
                printf '%s\n' '{"scan":{"scanTime":"2026-12-18T21:00:00Z","scannerVersion":"indexer=5.1.0"}}'
                return 0 ;;
            *)
                return 1 ;;
        esac
    }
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
    # Values are stubs: only the scannerV4 block is asserted. Real envsubst,
    # and yq (the repo's established YAML tool) asserts exact paths — a
    # moved block, a swapped value, or a wrong replica count anywhere in
    # the file fails.
    MAIN_IMAGE_TAG=stub-tag MC_IMAGE_REGISTRY=stub-registry ROX_NS=stackrox \
      write_central_config
    local C="$WORK/roxie-central.yaml"
    [[ -s "$C" ]]
    run yq '.central.spec.scannerV4.scannerComponent' "$C"
    assert_output "Enabled"
    # Exactly one entry per name, with the exact value: a duplicate or a
    # moved entry fails the count or the splat.
    run yq '.central.spec.customize.envVars | map(select(.name == "SCANNER_V4_MATCHER_READINESS")) | length' "$C"
    assert_output "1"
    run yq '.central.spec.customize.envVars[] | select(.name == "SCANNER_V4_MATCHER_READINESS") | .value' "$C"
    assert_output "vulnerability"
    run yq '.central.spec.customize.envVars | map(select(.name == "SCANNER_V4_MATCHER_VULNERABILITY_VERSION")) | length' "$C"
    assert_output "1"
    run yq '.central.spec.customize.envVars[] | select(.name == "SCANNER_V4_MATCHER_VULNERABILITY_VERSION") | .value' "$C"
    assert_output "ci-minimal-bab3cec6e362f74bbe0c4f6a2e552ce1bac983feb836c449929f20cfd88bf4ce"
    run yq '.central.spec.scannerV4.indexer.scaling.replicas' "$C"
    assert_output "1"
    run yq '.central.spec.scannerV4.indexer.resources.requests.cpu' "$C"
    assert_output "400m"
    run yq '.central.spec.scannerV4.indexer.resources.requests.memory' "$C"
    assert_output "300Mi"
    run yq '.central.spec.scannerV4.matcher.scaling.autoScaling' "$C"
    assert_output "Disabled"
    run yq '.central.spec.scannerV4.matcher.scaling.replicas' "$C"
    assert_output "1"
    run yq '.central.spec.scannerV4.matcher.resources.requests.cpu' "$C"
    assert_output "400m"
    run yq '.central.spec.scannerV4.matcher.resources.requests.memory' "$C"
    assert_output "300Mi"
    run yq '.central.spec.scannerV4.db.resources.requests.cpu' "$C"
    assert_output "250m"
    run yq '.central.spec.scannerV4.db.resources.requests.memory' "$C"
    assert_output "400Mi"
    run yq '.central.spec.scannerV4.db.persistence.persistentVolumeClaim.size' "$C"
    assert_output "10Gi"
    # The pre-existing central overrides must survive the new block.
    run yq '.central.spec.central.resources.requests.cpu' "$C"
    assert_output "500m"
    run yq '.central.spec.central.resources.requests.memory' "$C"
    assert_output "1Gi"
    run yq '.central.spec.central.db.resources.requests.cpu' "$C"
    assert_output "250m"
    run yq '.central.spec.central.db.resources.requests.memory' "$C"
    assert_output "1Gi"
    run yq '.central.spec.central.exposure.loadBalancer.enabled' "$C"
    assert_output "true"
}

@test "write_secured_cluster_config keeps the local scanner disabled" {
    MAIN_IMAGE_TAG=stub-tag MC_IMAGE_REGISTRY=stub-registry ROX_NS=stackrox \
      CLUSTER_NAME=a CENTRAL_ENDPOINT=https://stub \
      write_secured_cluster_config a https://stub
    run yq '.securedCluster.spec.scannerV4.scannerComponent' "$WORK/roxie-secured-cluster-a.yaml"
    assert_output "Disabled"
}

@test "verify fails when the matcher deployment query keeps failing" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    # Long enough for a few poll iterations, so the failing matcher query
    # is retried and the deadline arithmetic is exercised.
    TIMEOUT_RESULTS="25"
    stub_kubectl "uid-a" "uid-b" "fail"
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
    stub_roxcurl ok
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
    stub_roxcurl ok
    run verify
    assert_success
    run jq -c '[.clusters[] | [.name, .kubeSystemUid, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a","uid-a","cid-a"],["b","uid-b","cid-b"]]'
}

@test "verify fails when the probe scan keeps failing" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="25"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    # Deployments report healthy; every probe call fails outright.
    stub_roxcurl fail
    run verify
    assert_failure
    assert_output --partial "scanning gate (verify_scanning) failed"
}

@test "verify fails when the probe result lacks matcher attribution" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="20"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    # The scan answers without matcher= attribution; the probe must
    # reject it and retry to the deadline.
    stub_roxcurl noattr
    run verify
    assert_failure
    assert_output --partial "scanning gate (verify_scanning) failed"
}
