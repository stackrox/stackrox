#!/usr/bin/env bash

# Tests part I of qa-tests-backend. Formerly CircleCI gke-api-e2e-tests.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)"
# shellcheck source=../../scripts/ci/gcp.sh
source "$ROOT/scripts/ci/gcp.sh"
# shellcheck source=../../scripts/ci/lib.sh
source "$ROOT/scripts/ci/lib.sh"
# shellcheck source=../../scripts/ci/sensor-wait.sh
source "$ROOT/scripts/ci/sensor-wait.sh"
# shellcheck source=../../scripts/ci/create-webhookserver.sh
source "$ROOT/scripts/ci/create-webhookserver.sh"
# shellcheck source=../../tests/e2e/lib.sh
source "$ROOT/tests/e2e/lib.sh"
# shellcheck source=../../tests/e2e/lib-yaml.sh
source "$ROOT/tests/e2e/lib-yaml.sh"
# shellcheck source=../../tests/scripts/setup-certs.sh
source "$ROOT/tests/scripts/setup-certs.sh"
# shellcheck source=../../qa-tests-backend/scripts/lib.sh
source "$ROOT/qa-tests-backend/scripts/lib.sh"
# shellcheck source=../../qa-tests-backend/scripts/workload-identities/workload-identities.sh
source "$ROOT/qa-tests-backend/scripts/workload-identities/workload-identities.sh"

set -euo pipefail

run_part_1() {
    local roxie_config="${1:-}"

    if [[ -z "$roxie_config" ]]; then
        # No roxie config provided by the caller, hence we use a new one.
        roxie_config="$(mktemp)"
        # RETURN traps also fire when callers return, after this local is out of scope.
        trap 'rm -f "$roxie_config"; trap - RETURN' RETURN
    fi

    info "Starting test (qa-tests-backend part I)"

    config_part_1 "$roxie_config"
    test_part_1
}

config_part_1() {
    local roxie_config="${1:-}"

    info "Configuring the cluster to run part 1 of e2e tests"

    require_environment "ORCHESTRATOR_FLAVOR"
    require_environment "KUBECONFIG"

    DEPLOY_DIR="deploy"
    local use_roxie_deploy="${USE_ROXIE_DEPLOY:-true}"
    export_test_environment

    setup_gcp
    setup_deployment_env false false
    if [[ "$use_roxie_deploy" == "true" ]]; then
        # On GHA we already installed roxie in a previous workflow step. On Prow we have roxie available as part of the apollo-ci image,
        # but it might not be up to date, hence this invocation to make sure that we have a recent roxie version also on Prow.
        if [[ "${GITHUB_ACTIONS:-}" != "true" ]]; then
            ensure_roxie_on_path
        fi
        info "Using roxie-based pre-test teardown"
        roxie teardown all --single-namespace
    else
        info "Using traditional pre-test teardown"
        remove_existing_stackrox_resources
    fi
    setup_default_TLS_certs "$ROOT/$DEPLOY_DIR/default_TLS_certs"

    image_prefetcher_system_await

    if [[ "$use_roxie_deploy" == "true" ]]; then
        info "Using roxie-based config_part_1 for qa-tests-backend"

        ensure_roxie_on_path

        local config_file="$roxie_config"
        if [[ -z ${config_file} ]]; then
            config_file="$(mktemp)"
            # No cleanup trap, we're deep in the call stack and it's not clear if it would be safe to
            # override the global exit trap.
        fi

        merge_yaml "$config_file" <<EOF
central:
  pauseReconciliation: true
  resourceProfile: ci
  portForwarding: false
securedCluster:
  pauseReconciliation: true
  resourceProfile: ci
EOF

        if [[ "${KUBERNETES_PROVIDER:-}" == "gke" ]]; then
            patch_yaml "$config_file" '
                .central.resourceProfile = "tiny" |
                .securedCluster.resourceProfile = "tiny" |
                .central.spec.scannerV4.db.resources.requests.memory = "4Gi" |
                .central.spec.scannerV4.db.resources.limits.memory = "4Gi"'
        fi

        deploy_stackrox_with_roxie_compat "$config_file"
        setup_client_TLS_certs "$ROOT/$DEPLOY_DIR/client_TLS_certs"
        # Note: The traditional deployment path still references PodSecurityPolicies,
        # even though they are not actually used anymore.
        # The new roxie-based deployment path is cleaned up in this regard and doesn't
        # bother with PSPs anymore at all.
    else
        info "Using traditional config_part_1 for qa-tests-backend"
        setup_podsecuritypolicies_config
        deploy_stackrox "$ROOT/$DEPLOY_DIR/client_TLS_certs"
        deploy_default_psp
    fi
    if [[ "${CI_JOB_NAME:-}" == "ocp-qa-e2e-tests-fips-konflux" ]]; then
        verify_strict_fips_startup
    fi
    deploy_optional_e2e_components
    setup_workload_identities
    deploy_webhook_server "$ROOT/$DEPLOY_DIR/webhook_server_certs"
    get_ECR_docker_pull_password
    # TODO(ROX-14759): Re-enable once image pulling is fixed.
    #deploy_clair_v4

    image_prefetcher_prebuilt_await
}

verify_strict_fips_startup() {
    local central_exec=(kubectl -n stackrox exec deploy/central -c central --)
    local host_fips output status=0
    info "Checking strict FIPS startup for roxctl on the Central node"
    host_fips=$("${central_exec[@]}" cat /proc/sys/crypto/fips_enabled)
    if [[ "$host_fips" != 1 ]]; then
        echo >&2 "Expected a FIPS node, got fips_enabled=$host_fips"
        return 1
    fi
    "${central_exec[@]}" /stackrox/roxctl version
    output=$("${central_exec[@]}" env GODEBUG=fips140=off /stackrox/roxctl version 2>&1) || status=$?
    if [[ "$status" != 1 || "$output" != *"Host FIPS mode is enabled, but the required GODEBUG=fips140 module is disabled"* ]]; then
        echo >&2 "Expected strict FIPS startup rejection, got status $status: $output"
        return 1
    fi
    info "Strict FIPS startup passed: roxctl started normally and rejected GODEBUG=fips140=off"
}

reuse_config_part_1() {
    info "Reusing config from a prior part 1 e2e test"

    DEPLOY_DIR="deploy"
    export_test_environment
    setup_deployment_env false false
    export_default_TLS_certs "$ROOT/$DEPLOY_DIR/default_TLS_certs"
    export_client_TLS_certs "$ROOT/$DEPLOY_DIR/client_TLS_certs"

    create_webhook_server_port_forward
    export_webhook_server_certs "$ROOT/$DEPLOY_DIR/webhook_server_certs"
    get_ECR_docker_pull_password

    wait_for_api
    export_central_basic_auth_creds

    export CLUSTER="${ORCHESTRATOR_FLAVOR^^}"
}

test_part_1() {
    info "QA Automation Platform Part 1"

    if [[ "${ORCHESTRATOR_FLAVOR}" == "openshift" ]]; then
        oc get scc qatest-anyuid || oc create -f "${ROOT}/qa-tests-backend/src/k8s/scc-qatest-anyuid.yaml"
    fi

    export CLUSTER="${ORCHESTRATOR_FLAVOR^^}"

    rm -f FAIL
    remove_qa_test_results

    local test_target
    if is_openshift_CI_rehearse_PR; then
        info "On an openshift rehearse PR, running BAT tests only..."
        test_target="bat-test"
    elif is_in_PR_context && pr_has_label ci-all-qa-tests; then
        info "ci-all-qa-tests label was specified, so running all QA tests..."
        test_target="test"
    elif is_in_PR_context; then
        info "In a PR context without ci-all-qa-tests, running BAT tests only..."
        test_target="bat-test"
    else
        info "Running all QA tests by default..."
        test_target="test"
    fi

    setup_gcp
    set_ci_shared_export "test_target" "${test_target}"

    make -C qa-tests-backend "${test_target}" || touch FAIL

    cleanup_workload_identities
    store_qa_test_results "part-1-tests"
    [[ ! -f FAIL ]] || die "Part 1 tests failed"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    run_part_1 "$*"
fi
