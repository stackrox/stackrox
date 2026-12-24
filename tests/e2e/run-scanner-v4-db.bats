#!/usr/bin/env bats

# Tests Scanner V4 DB behavior against an existing operator deployment.
# Reconciliation must already be paused, as it is in tests/e2e/run.sh.
#
# Run locally:
#   NAMESPACE=stackrox bats --print-output-on-failure tests/e2e/run-scanner-v4-db.bats

setup() {
    ROOT="$(cd "$(dirname "$BATS_TEST_FILENAME")"/../.. && pwd)"
    load "$ROOT/scripts/test_helpers.bats"
    export BATS_TEST_TIMEOUT=1500
    NAMESPACE="${NAMESPACE:-stackrox}"
    version_file=/var/lib/postgresql/data/pgdata/.scanner-db-version
    original_build_tag=""

    # Do not let the operator undo the override, or change the shared deployment's
    # reconciliation state when cleaning up.
    run kubectl_in_namespace get central stackrox-central-services \
        -o 'jsonpath={.metadata.annotations.stackrox\.io/pause-reconcile}'
    assert_success
    assert_output "true"
    kubectl_in_namespace wait central/stackrox-central-services --for=condition=Paused --timeout=120s
}

kubectl_in_namespace() {
    "$ROOT/scripts/retry-kubectl.sh" </dev/null -n "$NAMESPACE" "$@"
}

set_build_tag() {
    local tag="$1"
    kubectl_in_namespace patch deploy/scanner-v4-db --type=strategic \
        -p '{"spec":{"template":{"spec":{"initContainers":[{"name":"init-db","env":[{"name":"BUILD_TAG","value":"'"${tag}"'"}]}]}}}}'
}

teardown() {
    if [[ "${BATS_TEST_COMPLETED:-}" != "1" ]]; then
        kubectl_in_namespace get pods -l app=scanner-v4-db -o wide || true
        kubectl_in_namespace logs deploy/scanner-v4-db -c init-db || true
    fi

    if [[ -n "$original_build_tag" ]]; then
        set_build_tag "$original_build_tag"
        kubectl_in_namespace rollout status deploy/scanner-v4-db --timeout=600s
        run kubectl_in_namespace exec deploy/scanner-v4-db -c db -- cat "$version_file"
        assert_success
        assert_output "$original_version"
    fi
}

@test "Scanner V4 DB reinitializes on version downgrade (ROX-36223)" {
    kubectl_in_namespace rollout status deploy/scanner-v4-db --timeout=600s
    run kubectl_in_namespace exec deploy/scanner-v4-db -c db -- cat "$version_file"
    assert_success
    assert_output --regexp '^[0-9]+\.[0-9]+$'
    original_version="$output"

    run kubectl_in_namespace get deploy/scanner-v4-db \
        -o 'jsonpath={.spec.template.spec.initContainers[?(@.name=="init-db")].env[?(@.name=="BUILD_TAG")].value}'
    assert_success
    [[ -n "$output" ]]
    original_build_tag="$output"

    set_build_tag "1.2.3"
    kubectl_in_namespace rollout status deploy/scanner-v4-db --timeout=600s

    run kubectl_in_namespace logs deploy/scanner-v4-db -c init-db
    assert_success
    assert_output --partial "downgrade detected"

    run kubectl_in_namespace exec deploy/scanner-v4-db -c db -- cat "$version_file"
    assert_success
    assert_output "1.2"
}
