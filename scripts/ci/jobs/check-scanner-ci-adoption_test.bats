#!/usr/bin/env bats

setup() {
    check="$BATS_TEST_DIRNAME/check-scanner-ci-adoption.sh"
    cd "$BATS_TEST_TMPDIR" || return 1
    git init --quiet
}

track() {
    mkdir -p "$(dirname "$1")"
    printf '%s\n' "$2" > "$1"
    git add -- "$1"
}

@test "the trial preview URL blocks a merge" {
    track qa-tests-backend/scripts/run-part-1.sh 'https://definitions.stackrox.io/v4/vulnerability-bundles/ci-preview-pr-23544-example/vulnerabilities.zip'
    run "$check"
    [ "$status" -eq 1 ]
}

@test "a deployment without the trial pin can merge" {
    track qa-tests-backend/scripts/run-part-1.sh 'deploy_stackrox'
    run "$check"
    [ "$status" -eq 0 ]
}
