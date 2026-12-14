#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../../scripts/test_helpers.bats"

function setup() {
    export SHARED_DIR="${BATS_TEST_TMPDIR}"
    source "${BATS_TEST_DIRNAME}/../lib.sh"

    function save_junit_success() {
        # shellcheck disable=SC2317
        >&2 echo "save_junit_success: $*"
        # shellcheck disable=SC2317
        true
    }
    function save_junit_failure() {
        # shellcheck disable=SC2317
        >&2 echo "save_junit_failure: $*"
        # shellcheck disable=SC2317
        true
    }
    function save_junit_skipped() {
        # shellcheck disable=SC2317
        >&2 echo "save_junit_skipped: $*"
        # shellcheck disable=SC2317
        true
    }
}

@test "record_progress_step: expects 4 args" {
    run record_progress_step a b c
    assert_failure
    assert_output --partial 'Missing args'
}

@test "record_progress_step: records success when both step files exist" {
    touch "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous"
    run record_progress_step "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous" \
        "my_class" "my description"
    assert_success
    assert_output --partial "save_junit_success: my_class my description"
}

@test "record_progress_step: records failure when previous exists but this does not" {
    touch "${BATS_TEST_TMPDIR}/previous"
    run record_progress_step "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous" \
        "my_class" "my description"
    assert_success
    assert_output --partial "save_junit_failure: my_class my description See build.log"
}

@test "record_progress_step: records failure instead of dying when this exists but previous does not" {
    # Regression: this branch used to die, aborting post-test processing (and
    # losing the usually more informative StackRox_Deployment record) whenever
    # a prerequisite step such as the deploy of the earlier central failed.
    touch "${BATS_TEST_TMPDIR}/this"
    run record_progress_step "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous" \
        "my_class" "my description"
    assert_success
    assert_output --partial "save_junit_failure: my_class my description"
    assert_output --partial "prerequisite"
    assert_output --partial "${BATS_TEST_TMPDIR}/this"
    assert_output --partial "${BATS_TEST_TMPDIR}/previous"
}

@test "record_progress_step: records skipped when neither step file exists" {
    run record_progress_step "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous" \
        "my_class" "my description"
    assert_success
    assert_output --partial "save_junit_skipped: my_class my description"
}

@test "handle_e2e_progress_failures: deploy failure with inconsistent step state still records StackRox_Deployment" {
    # The end-to-end property this PR restores: when the deploy of the earlier
    # central fails, the step-state inconsistency must be recorded as a junit
    # failure AND post-test processing must continue far enough to also save
    # the StackRox_Deployment record with the deploy-wait details. Previously
    # the die aborted processing before the StackRox_Deployment record, so
    # the run produced no test-level junit failures at all and was filed as a
    # synthetic infrastructure failure.
    export CI_JOB_NAME="gke-upgrade-tests-postgres"
    touch "${STATE_IMAGES_AVAILABLE}" "${UPGRADE_PROGRESS_POSTGRES_PREP}"
    echo "deployment/central: timed out waiting for condition" > "${QA_DEPLOY_WAIT_INFO}"

    run handle_e2e_progress_failures
    assert_success
    # step-state inconsistency recorded, not fatal
    assert_output --partial "save_junit_failure: postgres_run Preparation for postgres testing"
    # ... and the informative deploy record is saved as well, with its details
    # (this branch of handle_e2e_progress_failures passes class + wait-info + hint)
    assert_output --partial "save_junit_failure: Stackrox_Deployment deployment/central: timed out waiting for condition Check the build log"
}
