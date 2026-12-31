#!/usr/bin/env bats
# shellcheck disable=SC1091,SC2030,SC2031,SC2329

load "../test_helpers.bats"

function setup() {
    export CLUSTER_NAME="rox-ci-test-123"
    export BYODB_TEST=true
    export MOCK_GCLOUD_LOG="${BATS_TEST_TMPDIR}/gcloud.log"
    export MOCK_TIMEOUT_LOG="${BATS_TEST_TMPDIR}/timeout.log"
    export MOCK_CLEANUP_STATUS=0

    source "${BATS_TEST_DIRNAME}/gke.sh"

    function setup_gcp() {
        :
    }

    function create_log_explorer_links() {
        :
    }
}

function gcloud() {
    printf '%s\n' "$*" >> "${MOCK_GCLOUD_LOG}"
}

function timeout() {
    printf '%s\n' "$*" >> "${MOCK_TIMEOUT_LOG}"
    return "${MOCK_CLEANUP_STATUS}"
}

@test "BYODB teardown bounds PVC cleanup and continues after a timeout" {
    export MOCK_CLEANUP_STATUS=124

    run teardown_gke_cluster false

    assert_success
    assert_output --partial "Deployment cleanup failed with status 124"
    run grep -F "120 ${BATS_TEST_DIRNAME}/cleanup-deployment.sh" "${MOCK_TIMEOUT_LOG}"
    assert_success
    run grep -F "container clusters delete rox-ci-test-123 --async" "${MOCK_GCLOUD_LOG}"
    assert_success
}
