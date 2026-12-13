#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../../scripts/test_helpers.bats"

function setup() {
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
