#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../test_helpers.bats"

baseline=scripts/ci/workflow-hygiene-baseline.txt

function setup() {
    root="$(mktemp -d)"
    mkdir -p "$root/.github/workflows" "$root/scripts/ci"
}

function teardown() {
    rm -rf "$root"
}

# Runs the check on a tree that only has the given fixture workflows.
check() {
    local name
    for name in "$@"; do
        cp "${BATS_TEST_DIRNAME}/fixtures/workflow-hygiene/${name}.yaml" "$root/.github/workflows/"
    done
    run "${BATS_TEST_DIRNAME}/../check-workflow-hygiene.sh" "$root"
}

@test "valid workflows pass" {
    check valid job-permissions runner-comment
    assert_success
    assert_output ""
}

@test "missing permissions fail" {
    check missing-permissions
    assert_failure 1
    assert_output --partial "missing-permissions.yaml: no permissions at top level or in every job"
}

@test "permissions in only some jobs fail" {
    check one-job-without-permissions
    assert_failure 1
    assert_output --partial "one-job-without-permissions.yaml: no permissions"
}

@test "quoted permissions key passes" {
    check quoted-permissions
    assert_success
    assert_output ""
}

@test "write-all fails at top level and in a job" {
    check write-all write-all-job
    assert_failure 1
    assert_line --partial "write-all.yaml: permissions: write-all"
    assert_line --partial "write-all-job.yaml: permissions: write-all"
}

@test "write-all fails in any case" {
    check write-all-upper write-all-mixed
    assert_failure 1
    assert_line --partial "write-all-upper.yaml: permissions: write-all"
    assert_line --partial "write-all-mixed.yaml: permissions: write-all"
}

@test "ubuntu-latest fails in every form of runs-on" {
    local name
    for name in runner-scalar runner-list runner-flow-list runner-multiline runner-matrix; do
        rm -f "$root"/.github/workflows/*
        check "$name"
        assert_failure 1
        assert_output --regexp "^\.github/workflows/${name}\.yaml:[0-9]+: runs-on uses ubuntu-latest[^"$'\n'"]*$"
    done
}

@test "reusable workflow job without runs-on passes" {
    check reusable
    assert_success
    assert_output ""
}

@test "baseline exempts a file from the permissions check only" {
    echo "missing-permissions .github/workflows/missing-permissions.yaml" > "$root/$baseline"
    check missing-permissions
    assert_success
    assert_output ""

    sed -i.bak 's/ubuntu-24.04/ubuntu-latest/' "$root/.github/workflows/missing-permissions.yaml"
    run "${BATS_TEST_DIRNAME}/../check-workflow-hygiene.sh" "$root"
    assert_failure 1
    assert_output --partial "runs-on uses ubuntu-latest"
    refute_output --partial "no permissions"
}

@test "missing-permissions baseline entry does not allow write-all" {
    echo "missing-permissions .github/workflows/write-all.yaml" > "$root/$baseline"
    check write-all
    assert_failure 1
    assert_output --partial "write-all.yaml: permissions: write-all"
}

@test "new file that is not in the baseline fails" {
    echo "missing-permissions .github/workflows/missing-permissions.yaml" > "$root/$baseline"
    check missing-permissions one-job-without-permissions
    assert_failure 1
    assert_output --partial "one-job-without-permissions.yaml: no permissions"
    refute_output --partial "/missing-permissions.yaml: no permissions"
}

@test "outdated baseline entries print a notice and pass" {
    printf '%s\n' \
        "missing-permissions .github/workflows/valid.yaml" \
        "write-all .github/workflows/valid.yaml" \
        "missing-permissions .github/workflows/deleted.yaml" > "$root/$baseline"
    check valid
    assert_success
    assert_line --partial "valid.yaml no longer needs its 'missing-permissions' entry"
    assert_line --partial "valid.yaml no longer needs its 'write-all' entry"
    assert_line --partial "deleted.yaml no longer exists"
}

@test "generated baseline makes existing violations pass" {
    check missing-permissions write-all
    assert_failure 1
    "${BATS_TEST_DIRNAME}/../check-workflow-hygiene.sh" --update-baseline "$root"
    check
    assert_success
    assert_output ""
    run grep -v '^#' "$root/$baseline"
    assert_output "missing-permissions .github/workflows/missing-permissions.yaml
write-all .github/workflows/write-all.yaml"
}

@test "invalid YAML fails" {
    echo "jobs: [" > "$root/.github/workflows/invalid.yaml"
    check valid
    assert_failure
}
