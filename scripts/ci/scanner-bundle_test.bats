#!/usr/bin/env bats

setup() {
    unset SCANNER_CI_BUNDLE_COMPARE SCANNER_V4_FULL_BUNDLE BUILD_TAG GITHUB_REF
    unset PULL_NUMBER PULL_PULL_SHA PULL_BASE_SHA JOB_SPEC CLONEREFS_OPTIONS
    source "$BATS_TEST_DIRNAME/scanner-bundle.sh"
    export GITHUB_EVENT_NAME=pull_request GITHUB_EVENT_PATH="$BATS_TEST_TMPDIR/event.json"
    HEAD_SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    BASE_SHA=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
    PREVIEW_STREAM="ci-preview-pr-23544-$HEAD_SHA"
}

write_pr() {
    jq -n --argjson number "${1:-23544}" --argjson labels "${2:-[]}" \
        --arg head "$HEAD_SHA" --arg base "$BASE_SHA" --arg head_repo "${3:-stackrox/stackrox}" \
        '{number: $number, pull_request: {state: "open", user: {login: "test-user"},
          head: {sha: $head, repo: {full_name: $head_repo}}, base: {sha: $base, repo: {full_name: "stackrox/stackrox"}}, labels: $labels}}' \
        > "$GITHUB_EVENT_PATH"
}

@test "only a labeled same-repository PR gets an explicit preview selection" {
    write_pr 23544 '[{"name":"ci-scanner-preview"}]'
    [[ "$(SCANNER_CI_BUNDLE_COMPARE=preview scanner_ci_bundle_stream)" == "$PREVIEW_STREAM" ]]

    write_pr 23545 '[{"name":"ci-scanner-preview"}]'
    [[ "$(SCANNER_CI_BUNDLE_COMPARE=preview scanner_ci_bundle_stream)" == "ci-preview-pr-23545-$HEAD_SHA" ]]
    write_pr 23545
    [[ -z "$(scanner_ci_bundle_stream)" ]]
    write_pr 23544 '[]' user/stackrox
    [[ -z "$(scanner_ci_bundle_stream)" ]]
    SCANNER_CI_BUNDLE_COMPARE=preview run scanner_ci_bundle_stream
    [[ "$status" -ne 0 ]]
}

@test "ingestion uses production while its separate comparison can use preview" {
    write_pr 23544 '[{"name":"ci-scanner-preview"}]'
    scanner_ci_ingestion_changed() { return 0; }
    [[ -z "$(scanner_ci_bundle_stream)" ]]
    [[ "$(SCANNER_CI_BUNDLE_COMPARE=preview scanner_ci_bundle_stream)" == "$PREVIEW_STREAM" ]]
    [[ "$(SCANNER_CI_BUNDLE_COMPARE=production scanner_ci_bundle_stream)" == production ]]

    write_pr 23544 '[{"name":"ci-scanner-preview"},{"name":"ci-scanner-full-bundle"}]'
    [[ -z "$(scanner_ci_bundle_stream)" ]]
    [[ "$(SCANNER_CI_BUNDLE_COMPARE=preview scanner_ci_bundle_stream)" == production ]]
    [[ "$(SCANNER_V4_FULL_BUNDLE=true SCANNER_CI_BUNDLE_COMPARE=preview scanner_ci_bundle_stream)" == production ]]
}

mock_preview_origin() {
    # Invoked by scanner_ci_prepare_stream in the Bats subprocess.
    # shellcheck disable=SC2317
    curl() {
        local headers output
        while (($#)); do
            case "$1" in
                --dump-header) headers="$2"; shift ;;
                --output) output="$2"; shift ;;
            esac
            shift
        done
        printf 'preview archive' > "$output"
        local digest expiry
        digest="$(sha256sum "$output")"
        expiry="$(date -u -d "${MOCK_EXPIRY:-1 day}" +%FT%TZ)"
        printf '%s\r\n' 'HTTP/2 200' 'x-goog-meta-pr-number: 23544' \
            "x-goog-meta-pr-head-sha: ${MOCK_HEAD:-$HEAD_SHA}" "x-goog-meta-expires-at: $expiry" \
            "x-goog-meta-bundle-sha256: ${MOCK_DIGEST:-${digest%% *}}" > "$headers"
        printf 200
    }
}

@test "preview preflight verifies the exact head, digest and three-day expiry" {
    mock_preview_origin
    run scanner_ci_prepare_stream "$PREVIEW_STREAM"
    [[ "$status" -eq 0 && "${lines[-1]}" =~ ^[0-9a-f]{64}$ ]]

    MOCK_EXPIRY='yesterday' run scanner_ci_prepare_stream "$PREVIEW_STREAM"
    [[ "$status" -ne 0 && "$output" == *'Push a new PR head'* ]]
    MOCK_EXPIRY='4 days' run scanner_ci_prepare_stream "$PREVIEW_STREAM"
    [[ "$status" -ne 0 && "$output" == *'three-day expiry'* ]]
    MOCK_HEAD=wrong run scanner_ci_prepare_stream "$PREVIEW_STREAM"
    [[ "$status" -ne 0 && "$output" == *'mismatched PR provenance'* ]]
    MOCK_DIGEST="$(printf '0%.0s' {1..64})" run scanner_ci_prepare_stream "$PREVIEW_STREAM"
    [[ "$status" -ne 0 && "$output" == *'does not match'* ]]
}

@test "Central compares the published digest after a completed matcher import" {
    export API_ENDPOINT=central-test:443 ROX_ADMIN_PASSWORD=secret
    curl_cfg() { printf '%s\n' 'mocked credentials'; }
    curl() {
        case "${*: -1}" in
            https://central-test:443/v1/metadata) printf '{"releaseBuild": false}' ;;
            https://central-test:443/api/extensions/scannerdefinitions?version=*)
                [[ " $* " == *'X-Scanner-V4-Accept: application/vnd.stackrox.scanner-v4.multi-bundle+zip'* ]]
                printf 'preview archive'
                ;;
            *) return 1 ;;
        esac
    }
    kubectl() {
        case " $* " in
            *' logs deployment/scanner-v4-matcher '*)
                printf '%s\n' 'msg="starting update"' \
                    "msg=\"fetching vuln update\" url=https://central.stackrox.svc/api/extensions/scannerdefinitions?version=$MOCK_FETCH_STREAM" \
                    'msg="update imported" kind=vulnerability'
                if [[ "${MOCK_FAILED:-false}" == true ]]; then
                    printf '%s\n' 'msg="errors encountered during updater run"'
                fi
                printf '%s\n' 'msg="completed update"'
                ;;
            *) return 1 ;;
        esac
    }
    local digest
    digest="$(printf 'preview archive' | sha256sum)"
    digest="${digest%% *}"
    MOCK_FETCH_STREAM="$PREVIEW_STREAM" run scanner_ci_verify_central stackrox "$PREVIEW_STREAM" "$digest"
    [[ "$status" -eq 0 && "$output" == *"$digest"* && "$output" != *secret* ]]

    local wrong_digest
    wrong_digest="$(printf '0%.0s' {1..64})"
    MOCK_FETCH_STREAM="$PREVIEW_STREAM" run scanner_ci_verify_central stackrox "$PREVIEW_STREAM" "$wrong_digest"
    [[ "$status" -ne 0 && "$output" == *"expected $wrong_digest"* ]]

    MOCK_FETCH_STREAM="$PREVIEW_STREAM" MOCK_FAILED=true SCANNER_CI_IMPORT_WAIT_SECONDS=1 \
        run scanner_ci_verify_central stackrox "$PREVIEW_STREAM" "$digest"
    [[ "$status" -ne 0 && "$output" == *'No completed'* ]]

    MOCK_FETCH_STREAM=dev run scanner_ci_verify_central stackrox production ""
    [[ "$status" -eq 0 && "$output" == *'version=dev'* ]]
}

@test "Roxie comparison deploys a single matcher and imports every member" {
    source "$BATS_TEST_DIRNAME/../../tests/e2e/lib-yaml.sh"
    local config="$BATS_TEST_TMPDIR/roxie.yaml"
    printf '%s\n' 'central: {spec: {customize: {envVars: [{name: SCANNER_V4_MATCHER_VULN_BUNDLE_ALLOWLIST, value: manual}]}}}' > "$config"
    scanner_ci_configure_roxie "$config" "$PREVIEW_STREAM"
    [[ "$(yq eval '.central.spec.scannerV4.matcher.scaling.replicas' "$config")" == 1 ]]
    [[ "$(yq eval '.central.spec.scannerV4.matcher.scaling.autoScaling' "$config")" == Disabled ]]
    [[ "$(yq eval '.central.spec.customize.envVars[].value' "$config")" == "$PREVIEW_STREAM" ]]
}
