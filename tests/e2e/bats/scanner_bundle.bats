#!/usr/bin/env bats

@test "only explicitly labeled PR deployments configure the minimal bundle" {
    source "$BATS_TEST_DIRNAME/../lib.sh"
    local config="$BATS_TEST_TMPDIR/config.yaml"
    is_in_PR_context() { [[ "$in_pr" == true ]]; }
    pr_has_label() { [[ "$1" == "$label" ]]; }

    for in_pr in true false; do
        for label in ci-scanner-minimal-bundle ci-scanner-preview; do
            echo '{}' > "$config"
            configure_scanner_bundle_for_pr "$config"
            if [[ "$in_pr" == true && "$label" == ci-scanner-minimal-bundle ]]; then
                run yq '.central.spec.customize.envVars[] | select(.name == "ROX_SCANNER_V4_VULNERABILITY_BUNDLE_BASE_URL") | .value' "$config"
                [[ "$output" == https://definitions.stackrox.io/v4/vulnerability-bundles/ci-minimal ]]
            else
                [[ "$(cat "$config")" == '{}' ]]
            fi
        done
    done
}
