#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../../scripts/test_helpers.bats"

function setup() {
    export SHARED_DIR="${BATS_TEST_TMPDIR}"
    export QA_DEPLOY_WAIT_INFO="${BATS_TEST_TMPDIR}/wait-for-kubectl-object"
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
    # Regression: this branch used to die, aborting the progress-reporting
    # subprocess (and losing the usually more informative StackRox_Deployment
    # record) whenever a prerequisite step such as the deploy of the earlier
    # central failed. It now records a junit failure AND returns 1 so the
    # ordering-change tripwire still fails the job; callers keep processing.
    touch "${BATS_TEST_TMPDIR}/this"
    run record_progress_step "${BATS_TEST_TMPDIR}/this" "${BATS_TEST_TMPDIR}/previous" \
        "my_class" "my description"
    assert_failure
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
    # failure AND the StackRox_Deployment record must still be saved afterwards
    # (previously the die aborted the reporting subprocess before it). The
    # check itself fails, which is intended: the job is already red from the
    # test step in this scenario.
    export CI_JOB_NAME="gke-upgrade-tests-postgres"
    touch "${STATE_IMAGES_AVAILABLE}" "${UPGRADE_PROGRESS_POSTGRES_PREP}"
    echo "deployment/central: timed out waiting for condition" > "${QA_DEPLOY_WAIT_INFO}"

    run handle_e2e_progress_failures
    assert_failure
    # step-state inconsistency recorded, not fatal mid-way
    assert_output --partial "save_junit_failure: postgres_run Preparation for postgres testing"
    # ... and the informative deploy record is saved as well, with its details
    # (this branch of handle_e2e_progress_failures passes class + wait-info + hint)
    assert_output --partial "save_junit_failure: Stackrox_Deployment deployment/central: timed out waiting for condition Check the build log"
}

@test "handle_e2e_progress_failures: green deployment with a mid-chain step-state inconsistency still fails the check" {
    # The ordering-change tripwire: everything deployed and all steps ran except
    # one middle step was skipped/reordered, so a later step file exists without
    # its predecessor. All records are still written, but the check (and thus
    # the job) must fail - a green run must not hide an execution-order change.
    export CI_JOB_NAME="gke-upgrade-tests-central"
    touch "${STATE_IMAGES_AVAILABLE}" "${STATE_DEPLOYED}" \
        "${UPGRADE_PROGRESS_POSTGRES_PREP}" "${UPGRADE_PROGRESS_POSTGRES_EARLIER_CENTRAL}" \
        "${UPGRADE_PROGRESS_POSTGRES_CENTRAL_BOUNCE}" "${UPGRADE_PROGRESS_POSTGRES_CENTRAL_DB_BOUNCE}" \
        "${UPGRADE_PROGRESS_POSTGRES_MIGRATIONS}" "${UPGRADE_PROGRESS_POSTGRES_SMOKE_TESTS}"
    # ROLLBACK state file deliberately missing while its successor exists.

    run handle_e2e_progress_failures
    assert_failure
    # the skipped middle step is recorded as a failure...
    assert_output --partial "save_junit_failure: postgres_run Test rollback to earlier postgres See build.log"
    # ... the inconsistent successor is recorded as a failure ...
    assert_output --partial "save_junit_failure: postgres_run Smoke tests"
    assert_output --partial "prerequisite"
    # ... deployment itself is recorded as successful ...
    assert_output --partial "save_junit_success: Stackrox_Deployment"
}

@test "handle_e2e_progress_failures: central-job deploy failure records the central-only step chain too" {
    # Same deploy-failure scenario as above but for gke-upgrade-tests-central,
    # which additionally records the migrations/rollback/smoke steps: those must
    # be recorded (skipped) and the check must still fail after everything is
    # written.
    export CI_JOB_NAME="gke-upgrade-tests-central"
    touch "${STATE_IMAGES_AVAILABLE}" "${UPGRADE_PROGRESS_POSTGRES_PREP}"
    echo "deployment/central: timed out waiting for condition" > "${QA_DEPLOY_WAIT_INFO}"

    run handle_e2e_progress_failures
    assert_failure
    assert_output --partial "save_junit_failure: postgres_run Preparation for postgres testing"
    assert_output --partial "save_junit_skipped: postgres_run Test migrations with an upgrade to current"
    assert_output --partial "save_junit_skipped: postgres_run Smoke tests"
    assert_output --partial "save_junit_failure: Stackrox_Deployment"
}
