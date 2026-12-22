#!/usr/bin/env bats

# shellcheck disable=SC1091
load "../../../scripts/test_helpers.bats"

FRAMEWORK="${BATS_TEST_DIRNAME}/../kind-multicluster/setup-multicluster-ci.sh"

setup() {
    # WORK must be set before sourcing: sourcing applies the MC_* defaults.
    WORK="${BATS_TEST_TMPDIR}/work"
    export WORK
    # shellcheck source=../kind-multicluster/setup-multicluster-ci.sh
    source "${FRAMEWORK}"
    touch "$WORK/kc/a" "$WORK/kc/b"
    echo "central.example.com" >"${STATE_DIR}/api-endpoint"
    echo "test-password" >"${STATE_DIR}/admin-password"
}

stage_cleanup_workspace() {
    stub_kubectl "uid-a" "uid-b"
    run env -u WORK TMPDIR="${2:-$BATS_TEST_TMPDIR}" MC_CLUSTER_PREFIX="$1" \
        MC_CLUSTER_COUNT=1 MC_CLUSTER_CONTEXTS=kind-a KUBECONFIG="$WORK/kc/a" \
        MAIN_IMAGE_TAG=stub-tag ROXIE="$BASH" make -C "$(dirname "$FRAMEWORK")" stage
    assert_success
}

@test "make clean removes only generated files for the selected prefix and contexts" {
    local root="$BATS_TEST_TMPDIR/kind-mc-ci"
    local selected="$root/selected"
    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" MC_CLUSTER_PREFIX=selected \
        make -C "$(dirname "$FRAMEWORK")" clean
    assert_success
    [[ ! -e "$selected" ]]

    stage_cleanup_workspace selected
    [[ -s "$selected/kc/a" ]]
    mkdir -p "$selected/previous/state" "$root/previous/state"
    touch "$selected"/{state/admin-password,state/report.xml,roxie-central.yaml,roxie-secured-cluster-a.yaml}
    touch "$selected"/{notes,kc/previous,state/notes,previous/state/admin-password} \
        "$root/previous/state/admin-password"

    local _attempt
    for _attempt in 1 2; do
        run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" MC_CLUSTER_PREFIX=selected MC_CLUSTER_CONTEXTS=kind-a \
            make -C "$(dirname "$FRAMEWORK")" clean
        assert_success
    done
    [[ ! -e "$selected/kc/a" && ! -e "$selected/state/admin-password" ]]
    [[ ! -e "$selected/state/report.xml" ]]
    [[ ! -e "$selected/roxie-central.yaml" && ! -e "$selected/roxie-secured-cluster-a.yaml" ]]
    [[ -f "$selected/notes" && -f "$selected/kc/previous" && -f "$selected/state/notes" ]]
    [[ -f "$root/previous/state/admin-password" && -f "$selected/previous/state/admin-password" ]]
}

@test "make clean refuses an existing workspace even after staging" {
    local selected="$BATS_TEST_TMPDIR/kind-mc-ci/selected"
    mkdir -p "$selected/state"
    touch "$selected/state/admin-password" "$selected/roxie-central.yaml"
    stage_cleanup_workspace selected
    [[ -s "$selected/kc/a" ]]

    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" MC_CLUSTER_PREFIX=selected MC_CLUSTER_CONTEXTS=kind-a \
        make -C "$(dirname "$FRAMEWORK")" clean

    assert_failure
    assert_output --partial "refusing to clean an unclaimed workspace"
    [[ -s "$selected/kc/a" && -f "$selected/state/admin-password" && -f "$selected/roxie-central.yaml" ]]
}

@test "make clean refuses a symlink above TMPDIR" {
    local tmp="$BATS_TEST_TMPDIR/real/tmp"
    mkdir -p "$tmp"
    stage_cleanup_workspace selected "$tmp"
    ln -s "$BATS_TEST_TMPDIR/real" "$BATS_TEST_TMPDIR/redirect"

    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR/redirect/tmp" MC_CLUSTER_PREFIX=selected \
        MC_CLUSTER_CONTEXTS=kind-a make -C "$(dirname "$FRAMEWORK")" clean

    assert_failure
    assert_output --partial "refusing to clean through a symlink"
    [[ -s "$tmp/kind-mc-ci/selected/kc/a" ]]
}

@test "make clean rejects blank prefixes and defaults only when omitted" {
    local state="$BATS_TEST_TMPDIR/kind-mc-ci/mc-ci/state"
    local prefix
    stage_cleanup_workspace mc-ci
    touch "$state/admin-password"

    for prefix in "" $' \t '; do
        run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" make -C "$(dirname "$FRAMEWORK")" clean \
            MC_CLUSTER_PREFIX="$prefix"
        assert_failure
        assert_output --partial "MC_CLUSTER_PREFIX must be non-empty"
        [[ -f "$state/admin-password" ]]
    done

    run env -u WORK -u MC_CLUSTER_PREFIX TMPDIR="$BATS_TEST_TMPDIR" \
        make -C "$(dirname "$FRAMEWORK")" clean
    assert_success
    [[ ! -e "$state/admin-password" ]]
}

@test "make clean refuses inherited and command-line WORK directories" {
    local fixture="$BATS_TEST_TMPDIR/unrelated"
    mkdir -p "$fixture"
    touch "$fixture/keep"

    run env WORK="$fixture" TMPDIR="$BATS_TEST_TMPDIR" make -C "$(dirname "$FRAMEWORK")" clean
    assert_failure
    assert_output --partial "refusing to clean a custom WORK directory"
    [[ -f "$fixture/keep" ]]

    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" make -C "$(dirname "$FRAMEWORK")" clean WORK="$fixture"
    assert_failure
    assert_output --partial "refusing to clean a custom WORK directory"
    [[ -f "$fixture/keep" ]]
}

@test "make clean refuses paths outside the selected prefix" {
    local root="$BATS_TEST_TMPDIR/kind-mc-ci"
    local fixture="$BATS_TEST_TMPDIR/unrelated"
    mkdir -p "$root/selected" "$fixture/state"
    touch "$fixture/state/admin-password"
    ln -s "$fixture/state" "$root/selected/state"

    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" MC_CLUSTER_PREFIX=selected \
        make -C "$(dirname "$FRAMEWORK")" clean
    assert_failure
    assert_output --partial "refusing to clean through a symlink"
    [[ -f "$fixture/state/admin-password" ]]

    run env -u WORK TMPDIR="$BATS_TEST_TMPDIR" MC_CLUSTER_PREFIX=../unrelated \
        make -C "$(dirname "$FRAMEWORK")" clean
    assert_failure
    assert_output --partial "MC_CLUSTER_PREFIX must be one directory name"
    [[ -f "$fixture/state/admin-password" ]]
}

stub_kubectl() {
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    export STUB_KUBECTL_UID_A="$1" STUB_KUBECTL_UID_B="$2" STUB_KUBECTL_MATCHER_STATE="${3:-}"
    mkdir -p "${stub_dir}"
    cp "${BATS_TEST_DIRNAME}/stubs/multicluster-kubectl" "${stub_dir}/kubectl"
    chmod +x "${stub_dir}/kubectl"
    PATH="${stub_dir}:${PATH}"
    export PATH
}

# The roxcurl function in scripts/lib.sh shadows executables on PATH.
stub_roxcurl() {
    export ROXCURL_MODE="${1:-ok}"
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

stub_central() {
    export central_state_a="${1}" central_state_b="${2}"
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
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    cp "${BATS_TEST_DIRNAME}/stubs/roxie-recording-stub" "${stub_dir}/roxie"
    chmod +x "${stub_dir}/roxie"
    PATH="${stub_dir}:${PATH}"
    export PATH ROXIE="${stub_dir}/roxie" MAIN_IMAGE_TAG=stub-tag
    export STUB_ROXIE_MARKER="${BATS_TEST_TMPDIR}/roxie-called"

    run main deploy

    assert_failure
    assert_output --partial "no staged kubeconfig for 'mc-ci-1'"
    [[ ! -e "${STUB_ROXIE_MARKER}" ]]
}

@test "write_central_config renders Scanner V4 enabled on the minimal bundle" {
    MAIN_IMAGE_TAG=stub-tag MC_IMAGE_REGISTRY=stub-registry ROX_NS=stackrox \
      write_central_config
    local C="$WORK/roxie-central.yaml"
    [[ -s "$C" ]]
    run yq '.central.spec.scannerV4.scannerComponent' "$C"
    assert_output "Enabled"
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
    # Long enough for a few poll iterations before the deadline.
    TIMEOUT_RESULTS="25"
    stub_kubectl "uid-a" "uid-b" "fail"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    run verify
    assert_failure
    assert_output --partial "scanning gate (verify_scanning) failed"
    grep -q '<failure' "$STATE_DIR/report.xml"
}

@test "Scanner V4 serving gate rejects a stalled rollout with an available old replica" {
    stub_kubectl "uid-a" "uid-b" "stalled"
    run component_serving a scanner-v4-matcher "$(( $(date +%s) + 10 ))"
    assert_failure
}

@test "Scanner V4 serving gate rejects scale-to-zero while replicas remain available" {
    stub_kubectl "uid-a" "uid-b" "scaling-to-zero"
    run component_serving a scanner-v4-matcher "$(( $(date +%s) + 10 ))"
    assert_failure
}

@test "Scanner V4 serving gate waits for excess replicas during scale-down" {
    stub_kubectl "uid-a" "uid-b" "scaling-to-one"
    run component_serving a scanner-v4-matcher "$(( $(date +%s) + 10 ))"
    assert_failure
}

@test "verify fails when two contexts alias one live cluster" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-same" "uid-same"
    stub_central $'cid-a\tuid-same' $'cid-b\tuid-same'
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    verify_scanning() { echo "scanner hook ran"; }
    run verify
    assert_failure
    refute_output --partial "scanner hook ran"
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
    # Each poll runs in a fresh subshell, so shell variables cannot retain state.
    export b_state_file="${BATS_TEST_TMPDIR}/b_record_state"
    printf '%s' $'cid-b\t' >"${b_state_file}"
    # shellcheck disable=SC2317  # invoked indirectly by verify()
    central_record_state() {
        case "$1" in
            a) printf '%s' $'cid-a\tuid-a' ;;
            b)
                local current
                current="$(cat "${b_state_file}")"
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
    MC_VERIFY_REPORT_DIR="$BATS_TEST_TMPDIR/junit"
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    stub_roxcurl ok
    run verify
    assert_success
    grep -q 'tests="1" failures="0"' "$MC_VERIFY_REPORT_DIR/report.xml"
    run jq -c '[.clusters[] | [.name, .kubeSystemUid, .centralId]]' "${STATE_DIR}/proof.json"
    assert_output '[["a","uid-a","cid-a"],["b","uid-b","cid-b"]]'
}

@test "verify runs overridden hooks with shared framework state" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
    cluster_ready() {
        [[ -d "$TEMPLATE_DIR" ]] || return 1
        VERIFIED_CLUSTER="$1"
    }
    verify_scanning() { [[ "$VERIFIED_CLUSTER" == b ]]; }

    run verify
    assert_success
}

@test "verify fails when the probe scan keeps failing" {
    MC_CLUSTER_CONTEXTS="kind-a kind-b"
    TIMEOUT_RESULTS="25"
    stub_kubectl "uid-a" "uid-b"
    stub_central $'cid-a\tuid-a' $'cid-b\tuid-b'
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
    stub_roxcurl noattr
    run verify
    assert_failure
    assert_output --partial "scanning gate (verify_scanning) failed"
}
