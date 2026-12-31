#!/usr/bin/env bats

# shellcheck disable=SC2030,SC2031 # Bats isolates each test's stub configuration.
# shellcheck disable=SC1091
load "../../../scripts/test_helpers.bats"

setup() {
    export WORK="$BATS_TEST_TMPDIR/work"
    export CLUSTERS_FILE="$WORK/clusters.json"
    export TIMEOUT_RESULTS=10
    mkdir -p "$WORK/bin"
    cp "$BATS_TEST_DIRNAME/stubs/multicluster-kubectl" "$WORK/bin/kubectl"
    cp "$BATS_TEST_DIRNAME/stubs/multicluster-curl" "$WORK/bin/curl"
    export PATH="$WORK/bin:$PATH"
    # Catch accidental use of implicit kubectl configuration.
    export KUBECONFIG="$WORK/missing"
    export ROX_NS=stackrox
    cat >"$CLUSTERS_FILE" <<EOF
{"zulu-west":{"kubeconfig":"$WORK/kube config b","context":"context-a"},
 "alpha-east":{"kubeconfig":"$WORK/kube config a","context":"context-z"}}
EOF
    cat >"$WORK/roxie.envrc" <<'EOF'
export API_ENDPOINT=central.example.com
export ROX_ADMIN_PASSWORD=test-password
EOF
    # shellcheck source=../../../scripts/lib.sh
    source "$BATS_TEST_DIRNAME/../../../scripts/lib.sh"
    # shellcheck source=../kind-compliance/verify-helpers.bash
    source "$BATS_TEST_DIRNAME/../kind-compliance/verify-helpers.bash"
    # shellcheck source=/dev/null
    source "$WORK/roxie.envrc"

    row_a='{"name":"alpha-east","id":"cid-a","mostRecentSensorId":{"systemNamespaceId":"uid-a"}}'
    row_b='{"name":"zulu-west","id":"cid-b","mostRecentSensorId":{"systemNamespaceId":"uid-b"}}'
    export STUB_CENTRAL="{\"clusters\":[$row_a,$row_b]}"
    echo 0 >"$WORK/central-attempts"
    inventory="$(verify_inventory "$CLUSTERS_FILE")"
    central="$(jq -c '.[0]' <<<"$inventory")"
}

# Use a logical clock instead of making mock failures wait for the deadline.
sleep() {
    SECONDS=$((SECONDS + $1))
}

run_suite() {
    local suite="${1:-compliance}"
    export -f sleep
    run bats --print-output-on-failure --show-output-of-passing-tests \
        --report-formatter junit --output "$WORK" \
        --filter-tags "$suite" "$BATS_TEST_DIRNAME/../kind-compliance/verify.bats"
}

@test "both independent cases pass and publish exact upstream names for Go" {
    run_suite compliance
    assert_success
    grep -q 'tests="2" failures="0"' "$WORK/report.xml"
    run jq -cS . "$WORK/cluster-ids.json"
    assert_output '{"alpha-east":"cid-a","zulu-west":"cid-b"}'
    [[ "$(cat "$WORK/central-attempts")" == 1 ]]
}

@test "missing inventory entries fail and invalidate a previous Go handoff" {
    echo '{"old":"cid"}' >"$WORK/cluster-ids.json"
    jq 'del(.["zulu-west"])' "$CLUSTERS_FILE" >"$WORK/one-cluster.json"
    export CLUSTERS_FILE="$WORK/one-cluster.json"
    run_suite compliance
    assert_failure
    assert_output --partial "expected two named clusters"
    [[ ! -e "$WORK/cluster-ids.json" ]]
}

@test "a failed registration leaves no Go handoff but still runs Scanner V4" {
    echo '{"old":"cid"}' >"$WORK/cluster-ids.json"
    STUB_CENTRAL="${STUB_CENTRAL//uid-a/uid-b}"
    run_suite compliance
    assert_failure
    assert_output --partial 'reports systemNamespaceId "uid-b", live kube-system UID is "uid-a"'
    assert_output --partial "ok 2 Scanner V4 completes a functional image scan"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
    [[ ! -e "$WORK/cluster-ids.json" && -f "$WORK/scanner-called" ]]
}

@test "scanner failure retains the verified identities for diagnostics" {
    echo '{"old":"cid"}' >"$WORK/cluster-ids.json"
    export STUB_SCAN=missing-matcher
    run_suite compliance
    assert_failure
    assert_output --partial "ok 1 Live clusters are registered in Central"
    assert_output --partial "expected a completed scan with indexer and matcher versions"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
    run jq -cS . "$WORK/cluster-ids.json"
    assert_output '{"alpha-east":"cid-a","zulu-west":"cid-b"}'
}

@test "registration rejects live UID lookup failures and contexts aliasing a cluster" {
    export STUB_UID_B=FAIL
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "could not read the live kube-system UID for 'zulu-west'"

    STUB_UID_B="uid-a"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "duplicate live kube-system UIDs"
}

@test "registration rejects duplicate names, IDs and reported UIDs" {
    STUB_CENTRAL="{\"clusters\":[$row_a,$row_b,$row_a]}"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "expected one Central record for alpha-east, found 2"

    STUB_CENTRAL="{\"clusters\":[$row_a,${row_b/cid-b/cid-a}]}"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "duplicate Central ID cid-a"

    local other="${row_a/alpha-east/old-name}"
    STUB_CENTRAL="{\"clusters\":[$row_a,$row_b,${other/cid-a/cid-old}]}"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "duplicate Central records with live kube-system UID uid-a"
}

@test "registration rejects a missing Central ID and swapped UIDs" {
    STUB_CENTRAL="{\"clusters\":[${row_a/cid-a/},$row_b]}"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial "missing Central ID for alpha-east"

    STUB_CENTRAL="{\"clusters\":[${row_a/uid-a/uid-b},${row_b/uid-b/uid-a}]}"
    run verify_clusters "$inventory" 10
    assert_failure
    assert_output --partial 'reports systemNamespaceId "uid-b", live kube-system UID is "uid-a"'
}

@test "registration requires both live bindings in one Central read" {
    export STUB_FIRST_CENTRAL="{\"clusters\":[$row_a]}"
    STUB_CENTRAL="{\"clusters\":[$row_b]}"
    run verify_clusters "$inventory" 20
    assert_failure
    assert_output --partial "expected one Central record for zulu-west, found 0"
    assert_output --partial "expected one Central record for alpha-east, found 0"
    [[ "$(cat "$WORK/central-attempts")" == 2 ]]
}

@test "registration retries until Sensor reports its live UID" {
    export STUB_FIRST_CENTRAL="{\"clusters\":[$row_a,${row_b/uid-b/}]}"
    run verify_clusters "$inventory" 20
    assert_success
    assert_output --partial '{"alpha-east":"cid-a","zulu-west":"cid-b"}'
    [[ "$(cat "$WORK/central-attempts")" == 2 ]]
}

@test "Scanner V4 requires current completed rollouts with nonzero replicas" {
    local state
    for state in unreachable stale stalled failed zero downscaling; do
        export STUB_MATCHER="$state"
        run verify_scanning "$central" quay.io/prometheus/busybox:latest 5
        assert_failure
        assert_output --partial "matcher rollout is not serving"
        assert_output --partial "scanner diagnostics: logs deployment/scanner-v4-matcher"
        [[ ! -e "$WORK/scanner-called" ]]
    done
}

@test "Scanner V4 rejects failed, incomplete and unattributed scans" {
    local state
    for state in fail incomplete missing-matcher empty-indexer; do
        export STUB_SCAN="$state"
        run verify_scanning "$central" quay.io/prometheus/busybox:latest 5
        assert_failure
        assert_output --partial "scan of 'quay.io/prometheus/busybox:latest' failed"
        [[ -f "$WORK/scanner-called" ]]
    done
}

@test "admission mode shares the registration case and checks both webhooks" {
    run_suite admission
    assert_success
    grep -q 'tests="2" failures="0"' "$WORK/report.xml"
    assert_output --partial "fail-closed policyeval webhook intercepts Deployment creates on alpha-east"
    assert_output --partial "fail-closed policyeval webhook intercepts Deployment creates on zulu-west"
    run jq -cS . "$WORK/cluster-ids.json"
    assert_output '{"alpha-east":"cid-a","zulu-west":"cid-b"}'
    [[ "$(cat "$WORK/central-attempts")" == 1 ]]
}

@test "admission mode fails when a cluster lacks the policyeval webhook" {
    export STUB_WEBHOOK=nopolicyeval
    run_suite admission
    assert_failure
    assert_output --partial "ok 1 Live clusters are registered in Central"
    assert_output --partial "not ok 2 Both validating webhooks are fail-closed for Deployment creates"
    assert_output --partial "expected exactly one policyeval.stackrox.io webhook, found 0"
    assert_output --partial "webhook diagnostics for 'alpha-east'"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
}

@test "admission mode fails when a webhook is fail-open" {
    export STUB_WEBHOOK=failopen
    run_suite admission
    assert_failure
    assert_output --partial "policyeval.stackrox.io is not fail-closed (failurePolicy Ignore)"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
}

@test "admission mode fails when the selector could exclude test namespaces" {
    export STUB_WEBHOOK=excludens
    run_suite admission
    assert_failure
    assert_output --partial "policyeval.stackrox.io has an unexpected namespaceSelector shape"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
}

@test "admission mode fails when a webhook has no ready endpoints" {
    export STUB_ENDPOINTS=empty
    run_suite admission
    assert_failure
    assert_output --partial "service admission-control has no ready endpoints"
    assert_output --partial "webhook diagnostics for 'zulu-west'"
    grep -q 'tests="2" failures="1"' "$WORK/report.xml"
}
