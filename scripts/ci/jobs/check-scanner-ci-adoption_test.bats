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

@test "temporary adoption marker blocks a merge" {
    track scanner/updater/ci/temporary-adoption 'Combined trial PR #23544'
    run "$check"
    [ "$status" -eq 1 ]
    [[ "$output" == *"Temporary Scanner CI adoption"* ]]
}

@test "literal preview URLs and generation pins block a merge" {
    prefix=https://definitions.stackrox.io/v4/vulnerability-bundles
    track .github/workflows/trial.yaml "$prefix/ci-preview-pr-23544-0123456789abcdef0123456789abcdef01234567/vulnerabilities.zip"
    track deploy/ci/env.yaml "$prefix/ci-minimal/vulnerabilities.zip?generation=123456"
    track tests/e2e/trial.sh 'gs://definitions.stackrox.io/v4/vulnerability-bundles/ci-minimal/vulnerabilities.zip#123456'
    track Makefile 'export SCANNER_CI_BUNDLE_COMPARE := preview'
    track .github/workflows/comparison.yaml 'scanner-bundle-comparison: preview'
    track qa-tests-backend/Makefile "export SCANNER_CI_BUNDLE_URL := $prefix/ci-minimal/vulnerabilities.zip?generation=123456"
    run "$check"
    [ "$status" -eq 1 ]
    [[ "$output" == *"literal Scanner bundle preview or generation pins"* ]]
    [[ "$output" == *".github/workflows/trial.yaml"* ]]
    [[ "$output" == *"deploy/ci/env.yaml"* ]]
    [[ "$output" == *"tests/e2e/trial.sh"* ]]
    [[ "$output" == *$'\nMakefile\n'* ]]
    [[ "$output" == *".github/workflows/comparison.yaml"* ]]
    [[ "$output" == *"qa-tests-backend/Makefile"* ]]
}

@test "tracked bundle archives block a merge" {
    track scanner/image/scanner/bundles/ci-minimal/vulnerabilities.zip 'test archive'
    track ci-minimal.zip 'test archive at repository root'
    run "$check"
    [ "$status" -eq 1 ]
    [[ "$output" == *"generated Scanner CI bundle archives"* ]]
    [[ "$output" == *"scanner/image/scanner/bundles/ci-minimal/vulnerabilities.zip"* ]]
    [[ "$output" == *$'\nci-minimal.zip\n'* ]]
}

# The sample files contain literal expressions for the deployment to expand.
# shellcheck disable=SC2016
@test "runtime references, rolling URLs, and unrelated archives can merge" {
    track .github/workflows/ci.yaml 'URL: ${{ needs.preview.outputs.bundle-url }}'
    track .github/workflows/qa.yaml 'SCANNER_CI_BUNDLE_COMPARE=${{ inputs.scanner-bundle-comparison }}'
    track scripts/ci/deploy.sh 'url=https://definitions.stackrox.io/v4/vulnerability-bundles/ci-minimal/vulnerabilities.zip'
    track scripts/ci/source.sh 'url="https://definitions.stackrox.io/v4/vulnerability-bundles/dev/vulnerabilities.zip?generation=$generation"'
    track scanner/enricher/nvd/testdata/feed.zip 'test data'
    run "$check"
    [ "$status" -eq 0 ]
}
