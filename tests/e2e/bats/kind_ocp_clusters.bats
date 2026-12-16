#!/usr/bin/env bats

bats_require_minimum_version 1.5.0

# Tests for the kind-ocp create action adapter
# (tests/e2e/kind-multicluster/kind-ocp-clusters.sh) and for the routing of
# .github/workflows/e2e-multicluster-compliance-kind.yaml around it: the
# workflow's own inventory-export and diagnostics scripts are extracted with
# yq and run against stubbed kubectl/kind-ocp, so success and failure paths
# are exercised without creating any cluster. Nothing here runs the e2e
# suite.
#
# This test suite can be run using:
#
#   bats tests/e2e/bats/kind_ocp_clusters.bats

# shellcheck disable=SC1091
load "../../../scripts/test_helpers.bats"

REPO_ROOT="$(cd "${BATS_TEST_DIRNAME}/../../.." && pwd)"
ADAPTER="${REPO_ROOT}/tests/e2e/kind-multicluster/kind-ocp-clusters.sh"
WORKFLOW="${REPO_ROOT}/.github/workflows/e2e-multicluster-compliance-kind.yaml"
JOB=".jobs.multicluster-compliance-kind"

setup() {
    KC_DIR="${BATS_TEST_TMPDIR}/kc"
    mkdir -p "${KC_DIR}"
}

# clusters_json NAME... — the create action's output shape, one entry per
# name, each pointing at an existing kubeconfig file (in the given order).
clusters_json() {
    local json='{}' name
    for name in "$@"; do
        echo "secret-kubeconfig-content-${name}" >"${KC_DIR}/${name}"
        json="$(jq -c --arg n "${name}" --arg k "${KC_DIR}/${name}" \
            '. + {($n): {kubeconfig: $k, context: ("kind-" + $n)}}' <<<"${json}")"
    done
    echo "${json}"
}

step_field() {
    yq -r "${JOB}.steps[] | select(.name == \"$1\") | $2" "${WORKFLOW}"
}

# stub_bin NAME BODY — put an executable NAME with BODY on PATH.
stub_bin() {
    local stub_dir="${BATS_TEST_TMPDIR}/stub-bin"
    mkdir -p "${stub_dir}"
    printf '#!/usr/bin/env bash\n%s\n' "$2" >"${stub_dir}/$1"
    chmod +x "${stub_dir}/$1"
    PATH="${stub_dir}:${PATH}"
    export PATH
}

# run_step NAME VAR=VALUE... — the workflow step's run script, as GitHub
# runs it (bash -e from the workspace root) with the step env given, and
# /tmp/diag redirected to $DIAG.
run_step() {
    local name="$1"
    shift
    DIAG="${BATS_TEST_TMPDIR}/diag"
    step_field "${name}" .run | sed "s|/tmp/diag|${DIAG}|g" >"${BATS_TEST_TMPDIR}/step.sh"
    cd "${REPO_ROOT}" || return 1
    run env WORK="${BATS_TEST_TMPDIR}/work" MC_CLUSTER_PREFIX=co-ci MC_CLUSTER_COUNT=2 \
        GITHUB_ENV="${BATS_TEST_TMPDIR}/github_env" "$@" bash -e "${BATS_TEST_TMPDIR}/step.sh"
}

# stub_kind_ocp — a kind-ocp that logs its quoted arguments and resolves only
# co-ci-1's kubeconfig (a partial create).
stub_kind_ocp() {
    stub_bin kind-ocp "printf '%q ' \"\$@\" >>\"${BATS_TEST_TMPDIR}/kind-ocp.calls\"; echo >>\"${BATS_TEST_TMPDIR}/kind-ocp.calls\"
[[ \"\${*: -1}\" == co-ci-1 ]] && echo \"${KC_DIR}/co-ci-1\" || exit 1"
}

run_diagnostics() {
    stub_bin kubectl "echo \"kubectl \$*\" >>\"${BATS_TEST_TMPDIR}/kubectl.calls\""
    run_step "Collect diagnostics" "$@"
}

@test "env orders clusters by index, not by JSON key order" {
    local names=() i
    for i in 10 9 8 7 6 5 4 3 2 1; do names+=("co-ci-${i}"); done
    run "${ADAPTER}" env co-ci 10 <<<"$(clusters_json "${names[@]}")"
    assert_success
    assert_line --index 0 "KUBECONFIG=$(for i in $(seq 1 10); do printf '%s/co-ci-%s:' "${KC_DIR}" "${i}"; done | sed 's/:$//')"
    assert_line --index 1 "MC_CLUSTER_CONTEXTS=$(for i in $(seq 1 10); do printf 'kind-co-ci-%s ' "${i}"; done | sed 's/ $//')"
}

@test "env rejects a missing cluster" {
    run "${ADAPTER}" env co-ci 2 <<<"$(clusters_json co-ci-1)"
    assert_failure
    refute_line --partial "KUBECONFIG="
}

@test "env rejects a stray cluster under the prefix" {
    run "${ADAPTER}" env co-ci 2 <<<"$(clusters_json co-ci-1 co-ci-2 co-ci-3)"
    assert_failure
    refute_line --partial "KUBECONFIG="
}

@test "env rejects a context other than kind-<name>" {
    json="$(clusters_json co-ci-1 co-ci-2 | jq -c '."co-ci-2".context = "kind-other"')"
    run "${ADAPTER}" env co-ci 2 <<<"${json}"
    assert_failure
    assert_output --partial "context other than kind-<name>"
}

@test "env rejects a kubeconfig file that does not exist" {
    json="$(clusters_json co-ci-1 co-ci-2)"
    rm "${KC_DIR}/co-ci-2"
    run "${ADAPTER}" env co-ci 2 <<<"${json}"
    assert_failure
    assert_output --partial "kubeconfig for kind-co-ci-2 does not exist"
}

@test "env rejects kubeconfig paths that would break KUBECONFIG or GITHUB_ENV" {
    for bad in "${KC_DIR}/a:b" $'/x\nINJECTED=1' $'/x\ty' '/x\y' ''; do
        json="$(clusters_json co-ci-1 | jq -c --arg k "${bad}" '."co-ci-1".kubeconfig = $k')"
        run "${ADAPTER}" env co-ci 1 <<<"${json}"
        assert_failure
        refute_line --partial "INJECTED"
        refute_line --partial "KUBECONFIG="
    done
}

@test "env rejects empty and non-object input" {
    for input in '' 'null' '[]' 'not json'; do
        run "${ADAPTER}" env co-ci 2 <<<"${input}"
        assert_failure
    done
}

@test "targets lists usable entries in index order and skips the rest" {
    json="$(clusters_json co-ci-2 co-ci-1 co-ci-3 co-ci-4 \
        | jq -c '."co-ci-3".context = "bad context" | ."co-ci-4".context = ".."')"
    run "${ADAPTER}" targets <<<"${json}"
    assert_success
    assert_output "$(printf 'kind-co-ci-1\t%s\nkind-co-ci-2\t%s' "${KC_DIR}/co-ci-1" "${KC_DIR}/co-ci-2")"
}

@test "targets tolerates empty and malformed input" {
    run "${ADAPTER}" targets <<<""
    assert_success
    assert_output ""
    run --separate-stderr "${ADAPTER}" targets <<<"not json"
    assert_success
    assert_output ""
}

@test "workflow inventory export writes ordered GITHUB_ENV entries" {
    run_step "Export the cluster inventory" CLUSTERS="$(clusters_json co-ci-2 co-ci-1)"
    assert_success
    run cat "${BATS_TEST_TMPDIR}/github_env"
    assert_output "$(printf 'KUBECONFIG=%s:%s\nMC_CLUSTER_CONTEXTS=kind-co-ci-1 kind-co-ci-2' "${KC_DIR}/co-ci-1" "${KC_DIR}/co-ci-2")"
}

@test "workflow inventory export fails without touching GITHUB_ENV on a bad output" {
    run_step "Export the cluster inventory" CLUSTERS="$(clusters_json co-ci-1)"
    assert_failure
    [[ ! -s "${BATS_TEST_TMPDIR}/github_env" ]]
}

@test "diagnostics after a verify failure use the raw clusters output" {
    stub_kind_ocp
    run_diagnostics CLUSTERS="$(clusters_json co-ci-2 co-ci-1)" \
        KINDOCP_PREFIX=co-ci KINDOCP_STATE_ROOT="${BATS_TEST_TMPDIR}/state"
    assert_success
    run grep -m1 -- "get pods -A" "${BATS_TEST_TMPDIR}/kubectl.calls"
    assert_output "kubectl --kubeconfig ${KC_DIR}/co-ci-1 --context kind-co-ci-1 get pods -A -o wide"
    [[ -f "${DIAG}/kind-co-ci-1/pods.txt" && -f "${DIAG}/kind-co-ci-2/olm.txt" ]]
    # Kubeconfig paths are passed to kubectl; their content never lands in
    # the uploaded directory.
    run grep -r "secret-kubeconfig-content" "${DIAG}"
    assert_failure
    # The fallback is not consulted when the raw output names clusters.
    [[ ! -e "${BATS_TEST_TMPDIR}/kind-ocp.calls" ]]
}

@test "diagnostics after a partial create fall back to kind-ocp kubeconfig" {
    clusters_json co-ci-1 >/dev/null
    stub_kind_ocp
    run_diagnostics CLUSTERS="" KINDOCP_PREFIX=co-ci KINDOCP_STATE_ROOT="${BATS_TEST_TMPDIR}/state"
    assert_success
    [[ -d "${DIAG}/kind-co-ci-1" && ! -e "${DIAG}/kind-co-ci-2" ]]
    run grep -c -- "--kubeconfig ${KC_DIR}/co-ci-1 --context kind-co-ci-1" "${BATS_TEST_TMPDIR}/kubectl.calls"
    assert_output 8
    # The lookup is scoped to the create action's prefix and state root.
    run cat "${BATS_TEST_TMPDIR}/kind-ocp.calls"
    assert_line --index 0 "kubeconfig --config '' --prefix co-ci --state-root ${BATS_TEST_TMPDIR}/state co-ci-1 "
    assert_line --index 1 "kubeconfig --config '' --prefix co-ci --state-root ${BATS_TEST_TMPDIR}/state co-ci-2 "
}

@test "diagnostics before create published a scope collect no cluster data" {
    stub_kind_ocp
    run_diagnostics CLUSTERS="" KINDOCP_PREFIX="" KINDOCP_STATE_ROOT=""
    assert_success
    [[ ! -e "${BATS_TEST_TMPDIR}/kubectl.calls" ]]
    [[ ! -e "${BATS_TEST_TMPDIR}/kind-ocp.calls" ]]
}

@test "workflow pins one kind-ocp action commit and one CLI pair for create and delete" {
    create_uses="$(step_field "Create kind-ocp clusters" .uses)"
    delete_uses="$(step_field "Delete kind-ocp clusters" .uses)"
    [[ "${create_uses}" =~ ^guzalv/kind-ocp/\.github/actions/create@([0-9a-f]{40})$ ]]
    create_sha="${BASH_REMATCH[1]}"
    [[ "${delete_uses}" =~ ^guzalv/kind-ocp/\.github/actions/delete@([0-9a-f]{40})$ ]]
    assert_equal "${BASH_REMATCH[1]}" "${create_sha}"
    for field in kind_ocp_version go_version; do
        assert_equal "$(step_field "Create kind-ocp clusters" ".with.${field}")" \
            "$(step_field "Delete kind-ocp clusters" ".with.${field}")"
    done
    assert_equal "$(yq -r '.env.KINDOCP_CLI_VERSION' "${WORKFLOW}")" "v0.4.3"
    assert_equal "$(step_field "Create kind-ocp clusters" .with.profile)" "full"
    assert_equal "$(step_field "Create kind-ocp clusters" .with.config)" "tests/e2e/kind-compliance/kind-ocp-config.yaml"
}

# shellcheck disable=SC2016  # literal workflow expressions, not shell
@test "workflow cleans up and collects diagnostics on failure" {
    assert_equal "$(step_field "Delete kind-ocp clusters" .if)" "always() && steps.kind-ocp.outputs.prefix != ''"
    assert_equal "$(step_field "Delete kind-ocp clusters" .with.prefix)" '${{ steps.kind-ocp.outputs.prefix }}'
    assert_equal "$(step_field "Delete kind-ocp clusters" .with.state_root)" '${{ steps.kind-ocp.outputs.state_root }}'
    assert_equal "$(step_field "Collect diagnostics" .if)" "always()"
    assert_equal "$(step_field "Upload diagnostics" .if)" "always()"
    assert_equal "$(step_field "Upload diagnostics" .with.path)" "/tmp/diag"
}

@test "workflow re-selects go.mod's toolchain right after create" {
    run yq -r "${JOB}.steps[].name" "${WORKFLOW}"
    create_line="$(grep -nx "Create kind-ocp clusters" <<<"${output}" | cut -d: -f1)"
    restore_line="$(grep -nx "Restore the repository Go toolchain" <<<"${output}" | cut -d: -f1)"
    assert_equal "${restore_line}" "$((create_line + 1))"
    assert_equal "$(step_field "Restore the repository Go toolchain" '.with."go-version-file"')" "go.mod"
}

@test "workflow keeps cloud-provider-kind checksum-verified and detached" {
    assert_equal "$(step_field "Start cloud-provider-kind" .env.CPK_VERSION)" "v0.11.1"
    assert_equal "$(step_field "Start cloud-provider-kind" .env.CPK_SHA256)" \
        "5454ba985c65ee3ab560192b8e4db799417ee646ffd7222e23fb79515926cc6c"
    run step_field "Start cloud-provider-kind" .run
    assert_line --partial '| sha256sum -c -'
    assert_line --partial 'setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &'
}

@test "workflow keeps the original opt-in and permission gates" {
    assert_equal "$(yq -r "${JOB}.if" "${WORKFLOW}")" "github.event_name == 'workflow_dispatch' || inputs.should-run"
    assert_equal "$(yq -o=json -I=0 '.permissions' "${WORKFLOW}")" '{"contents":"read","pull-requests":"read"}'
}
