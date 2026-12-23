#!/usr/bin/env bats
# shellcheck disable=SC1091,SC2016,SC2030,SC2031,SC2329

load "../test_helpers.bats"

function setup() {
    export CLUSTER_NAME="rox-ci-test-123"
    export BUILD_ID="123"
    export MOCK_GCLOUD_LOG="${BATS_TEST_TMPDIR}/gcloud.log"
    export MOCK_TIMEOUT_LOG="${BATS_TEST_TMPDIR}/timeout.log"
    export MOCK_CLEANUP_LOG="${BATS_TEST_TMPDIR}/cleanup.log"
    export MOCK_CLEANUP_STATUS=0
    export MOCK_CREATE_STATUS=0
    export MOCK_CLUSTER_STATUS=""
    export MOCK_CLUSTERS='[]'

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
    case "$1 $2 $3" in
        "compute zones list")
            printf 'us-east4-a\tus-east4\tUP\n'
            ;;
        "beta container clusters")
            return "${MOCK_CREATE_STATUS}"
            ;;
        "container clusters list")
            printf '%s\n' "${MOCK_CLUSTERS}"
            ;;
        "container clusters describe")
            printf '%s\n' "${MOCK_CLUSTER_STATUS}"
            ;;
    esac
}

function sleep() {
    printf '%s\n' "$*" >> "${BATS_TEST_TMPDIR}/sleep.log"
}

function timeout() {
    printf '%s\n' "$*" >> "${MOCK_TIMEOUT_LOG}"
    if [[ "${2:-}" == "gcloud" ]]; then
        shift
        "$@"
        return
    fi
    return "${MOCK_CLEANUP_STATUS}"
}

@test "lists only clusters owned by the current build" {
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-a",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        },
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-b",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "other"}
        },
        {
            "name": "different-name",
            "location": "us-east4-c",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run list_ci_cluster_locations

    assert_success
    assert_output "us-east4-a"
}

@test "deletes a failed create only in its explicit location" {
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-b",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run delete_ci_cluster_in_location "us-east4-b"

    assert_success
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-b" "${MOCK_GCLOUD_LOG}"
    assert_success
}

@test "ordinary create failures clean up before trying another zone" {
    export CI=true
    export OPENSHIFT_CI=true
    export JOB_NAME="gke-test"
    export MOCK_CREATE_STATUS=42
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-a",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run create_cluster

    assert_failure 1
    assert_output --partial "Cluster creation failed with status 42"
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-a" "${MOCK_GCLOUD_LOG}"
    assert_success
}

@test "does not delete a same-name cluster owned by another build" {
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-b",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "other"}
        }
    ]'

    run delete_ci_cluster_in_location "us-east4-b"

    assert_success
    run grep -F "container clusters delete" "${MOCK_GCLOUD_LOG}"
    assert_failure
}

@test "wait for an active cluster operation is bounded and location-specific" {
    export MOCK_CLUSTER_STATUS="PROVISIONING"

    run wait_for_ci_cluster_to_leave_active_state "us-east4-b"

    assert_success
    run grep -Fc "container clusters describe rox-ci-test-123 --location us-east4-b --format get(status)" \
        "${MOCK_GCLOUD_LOG}"
    assert_success
    assert_output "10"
    run grep -Fc "60" "${BATS_TEST_TMPDIR}/sleep.log"
    assert_success
    assert_output "10"
}

@test "teardown bounds PVC cleanup for BYODB jobs and deletes every location" {
    export BYODB_TEST=true
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-a",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        },
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-c",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run teardown_gke_cluster false

    assert_success
    run grep -F "120 ${BATS_TEST_DIRNAME}/cleanup-deployment.sh" "${MOCK_TIMEOUT_LOG}"
    assert_success
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-a --async" "${MOCK_GCLOUD_LOG}"
    assert_success
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-c --async" "${MOCK_GCLOUD_LOG}"
    assert_success
}

@test "normal teardown does not bound PVC cleanup" {
    local mock_scripts_root="${BATS_TEST_TMPDIR}/scripts-root"
    mkdir -p "${mock_scripts_root}/scripts/ci"
    printf '#!/usr/bin/env bash\nprintf "called\\n" > "${MOCK_CLEANUP_LOG}"\n' > \
        "${mock_scripts_root}/scripts/ci/cleanup-deployment.sh"
    chmod +x "${mock_scripts_root}/scripts/ci/cleanup-deployment.sh"
    export SCRIPTS_ROOT="${mock_scripts_root}"

    run teardown_gke_cluster false

    assert_success
    run grep -F "called" "${MOCK_CLEANUP_LOG}"
    assert_success
    run test ! -e "${MOCK_TIMEOUT_LOG}"
    assert_success
}

@test "canceled teardown skips PVC cleanup and submits cluster deletion" {
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-a",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run teardown_gke_cluster true

    assert_success
    assert_output --partial "Skipping deployment cleanup for canceled job"
    run test ! -e "${MOCK_TIMEOUT_LOG}"
    assert_success
    run grep -F "container clusters describe" "${MOCK_GCLOUD_LOG}"
    assert_failure
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-a --async" "${MOCK_GCLOUD_LOG}"
    assert_success
}

@test "teardown continues after PVC cleanup times out" {
    export BYODB_TEST=true
    export MOCK_CLEANUP_STATUS=124
    export MOCK_CLUSTERS='[
        {
            "name": "rox-ci-test-123",
            "location": "us-east4-a",
            "resourceLabels": {"stackrox-ci": "true", "stackrox-ci-build-id": "123"}
        }
    ]'

    run teardown_gke_cluster false

    assert_success
    assert_output --partial "Deployment cleanup failed with status 124"
    run grep -F "container clusters delete rox-ci-test-123 --location us-east4-a --async" "${MOCK_GCLOUD_LOG}"
    assert_success
}
