#!/usr/bin/env bash
# shellcheck disable=SC1091

set -euo pipefail

# Runs operator e2e tests.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)"

source "$ROOT/scripts/lib.sh"
source "$ROOT/scripts/ci/lib.sh"

# Determine which OLM deployment target to use based on OCP version
get_olm_deploy_target() {
    local olm_version
    if ! olm_version=$(get_olm_version); then
        die "Failed to determine OLM version"
    fi
    echo "deploy-previous-via-olm${olm_version}"
}

test_operator_e2e() {
    operator_cluster_type="$1"

    info "Starting operator e2e tests"

    require_environment "KUBECONFIG"

    read -r -d '' kuttl_help <<- _EO_KUTTL_HELP_ || true
See log and/or kuttl JUnit output for error details.
Reading operator/tests/TROUBLESHOOTING_E2E_TESTS.md may also be helpful.
_EO_KUTTL_HELP_

    local FAILED=0

    info "Fetching kuttl binary"
    junit_wrap fetch-kuttl \
               "Download kuttl binary." \
               "See log for error details." \
               "make" "-C" "operator" "kuttl"

    image_prefetcher_prebuilt_await

    info "Deploying operator"
    if [[ $operator_cluster_type == openshift4 ]]; then
        local olm_target
        olm_target=$(get_olm_deploy_target)
        info "Using OLM deployment target: ${olm_target}"
        junit_wrap deploy-previous-operator \
                   "Deploy previously released version of the operator using OLM." \
                   "${kuttl_help}" \
                   "make" "-C" "operator" "${olm_target}" TEST_NAMESPACE="rhacs-operator-system" IGNORE_UNSAFE_RBAC=true
   else
        junit_wrap deploy-previous-operator \
                   "Deploy previous version of the operator using helm chart." \
                   "${kuttl_help}" \
                   "env" "ROX_PRODUCT_BRANDING=RHACS_BRANDING" \
                   "make" "-C" "operator" "deploy-previous-via-chart" TEST_NAMESPACE="rhacs-operator-system"
        info "Preparing current operator helm chart"
        junit_wrap prepare-operator-helm-chart \
                   "Prepare operator helm chart." \
                   "${kuttl_help}" \
                   "env" "ROX_PRODUCT_BRANDING=RHACS_BRANDING" "ROX_OPERATOR_SKIP_PROTO_GENERATED_SRCS=true" \
                   "make" "-C" "operator" "chart"
   fi

    image_prefetcher_system_await

    local scanner_ci_bundle_base_url
    if scanner_ci_bundle_base_url=$(minimal_scanner_bundle_base_url); then
        # KUTTL reads these manifests directly, including through symlinks in test steps.
        local fixture
        operator_fixture_backup="$(mktemp -d)"
        local fixtures=(
            operator/tests/common/central-cr.yaml
            operator/tests/common/central-cr-with-scanner-v4-enabled-explicitly.yaml
            operator/tests/common/central-cr-without-scanner-v4.yaml
            operator/tests/central/central-misc/010-central-cr.yaml
        )
        cp --parents "${fixtures[@]}" "$operator_fixture_backup"
        trap 'cp -a "$operator_fixture_backup/operator/." "$ROOT/operator/" && rm -rf "$operator_fixture_backup"' EXIT
        for fixture in "${fixtures[@]}"; do
            VALUE="$scanner_ci_bundle_base_url" yq -i \
                '.spec.customize.envVars += [{"name": "ROX_SCANNER_V4_VULNERABILITY_BUNDLE_BASE_URL", "value": strenv(VALUE)}]' "$fixture"
        done
    fi

    info "Executing operator upgrade test"
    junit_wrap test-upgrade \
               "Test operator upgrade from previously released version to the current one." \
               "${kuttl_help}" \
               "env" "OPERATOR_CLUSTER_TYPE=${operator_cluster_type}" TEST_NAMESPACE="rhacs-operator-system" \
               "make" "-C" "operator" "test-upgrade" || FAILED=1
    store_test_results "operator/build/kuttl-test-artifacts-upgrade" "kuttl-test-artifacts-upgrade"
    if junit_contains_failure "$(stored_test_results "kuttl-test-artifacts-upgrade")"; then
        # Prevent double-reporting
        remove_junit_record test-upgrade
    fi
    [[ $FAILED = 0 ]] || die "operator upgrade tests failed"

    info "Executing operator e2e tests"
    junit_wrap test-e2e \
               "Run operator E2E tests." \
               "${kuttl_help}" \
               "make" "-C" "operator" "test-e2e-deployed" TEST_NAMESPACE="rhacs-operator-system" || FAILED=1
    # TODO(ROX-11901): determine the test namespace above based on branding, to make it possible to e2e-test the community build
    store_test_results "operator/build/kuttl-test-artifacts" "kuttl-test-artifacts"
    if junit_contains_failure "$(stored_test_results "kuttl-test-artifacts")"; then
        # Prevent double-reporting
        remove_junit_record test-e2e
    fi
    [[ $FAILED = 0 ]] || die "operator e2e tests failed"

    info "Executing Operator Bundle Scorecard tests"
    junit_wrap bundle-test-image \
                "Run scorecard tests." \
                "See log for error details." \
                "$ROOT/operator/hack/retry.sh" "4" "2" \
                "make" "-C" "operator" "bundle-test-image"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    test_operator_e2e "$@"
fi
