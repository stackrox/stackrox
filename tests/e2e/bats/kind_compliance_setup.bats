#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../../scripts/test_helpers.bats"

export BATS_TEST_TIMEOUT=10

setup() {
    local repo="$BATS_TEST_TMPDIR/repo"
    local suite="$repo/tests/e2e/kind-compliance"
    mkdir -p "$suite" "$repo/scripts" "$repo/bin"
    export WORK="$BATS_TEST_TMPDIR/work"
    mkdir -m 700 "$WORK"
    setup_script="$suite/setup-multicluster-compliance-ci.sh"
    ln -s "$BATS_TEST_DIRNAME/../kind-compliance/${setup_script##*/}" "$setup_script"
    ln -s "$BATS_TEST_DIRNAME/../../../scripts/lib.sh" "$repo/scripts/lib.sh"

    export CLUSTERS_FILE="$BATS_TEST_TMPDIR/inventory.json"
    local first="$BATS_TEST_TMPDIR/first cluster" second="$BATS_TEST_TMPDIR/second cluster"
    printf 'kind-poc-1\n' >"$first"
    printf 'kind-poc-2\n' >"$second"
    jq -n --arg first "$first" --arg second "$second" '{
        "poc-2": {kubeconfig: $second, context: "kind-poc-2"},
        "poc-1": {kubeconfig: $first, context: "kind-poc-1"}
    }' >"$CLUSTERS_FILE"

    export ROXIE_CALLS="$BATS_TEST_TMPDIR/roxie-calls"
    export ROXIE_SCANNER_SETS="$BATS_TEST_TMPDIR/scanner-sets"
    export ROXIE_ARG_ORDER="$BATS_TEST_TMPDIR/arg-order"
    export ROXIE_FAILUREPOLICY="$BATS_TEST_TMPDIR/failurepolicy"
    cat >"$repo/scripts/roxie.sh" <<'EOF'
#!/usr/bin/env bash
set -eu
[[ $1 == deploy ]]
component=$2
if [[ ! /dev/stdin -ef /dev/null ]]; then
    printf '%s did not receive /dev/null on stdin\n' "$component" >&2
    exit 1
fi
tag= registry= endpoint=-
shift 2
while (($#)); do
    case "$1" in
        --tag) tag=$2; shift ;;
        --config) printf 'config\n' >>"${ROXIE_ARG_ORDER:?}"; shift ;;
        --set)
            case "$2" in
                roxie.imageRegistry=*) registry=${2#*=} ;;
                securedCluster.spec.centralEndpoint=*) endpoint=${2#*=} ;;
                central.spec.scannerV4.scannerComponent=*)
                    printf '%s\n' "${2#*=}" >>"${ROXIE_SCANNER_SETS:?}"
                    printf 'scanner-set\n' >>"${ROXIE_ARG_ORDER:?}"
                    ;;
                securedCluster.spec.admissionControl.failurePolicy=*) printf '%s\n' "${2#*=}" >>"${ROXIE_FAILUREPOLICY:?}" ;;
            esac
            shift ;;
        --envrc)
            printf '%s\n' 'export API_ENDPOINT=central.example.test:443' \
                'export ROX_ADMIN_PASSWORD=test-password' >"$2"
            shift ;;
    esac
    shift
done
printf '%s | %s | %s | %s | %s\n' "$component" "${KUBECONFIG##*/}" \
    "$tag" "$registry" "$endpoint" >>"$ROXIE_CALLS"
EOF
    cat >"$repo/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
case " $* " in
    *' config current-context '*) for arg; do
        [[ $arg == --kubeconfig=* ]] && exec cat -- "${arg#*=}"
    done ;;
    *' get subscription '*) echo compliance-operator.v1 ;;
    *' get csv '*'status.phase'*) echo Succeeded ;;
    *' get profilebundle '*) echo VALID ;;
    *' apply '*' -f - '*) cat >/dev/null ;;
    *' apply '*'compliance-operator.yaml'*) exit "${CO_APPLY_STATUS:-0}" ;;
esac
EOF
    chmod +x "$repo/scripts/roxie.sh" "$repo/bin/kubectl"
    export PATH="$repo/bin:$PATH"
}

@test "setup groups installs in GitHub Actions without printing the admin password" {
    run env GITHUB_ACTION=test MAIN_IMAGE_TAG=5.1.x-15-g1234567890 "$setup_script" <<<"setup input"
    assert_success
    assert_output --partial "::notice::INFO: waiting for ProfileBundle/rhcos4 to become VALID"
    refute_output --partial "test-password"
    run grep -E '^::(group|endgroup)::' <<<"$output"
    assert_output - <<'EOF'
::group::Installing Compliance Operator on poc-1
::endgroup::
::group::Installing Compliance Operator on poc-2
::endgroup::
::group::Deploying Central on poc-1
::endgroup::
::group::Deploying SecuredCluster on poc-1
::endgroup::
::group::Deploying SecuredCluster on poc-2
::endgroup::
EOF
}

@test "setup closes the active group and preserves an install failure" {
    run env GITHUB_ACTION=test MAIN_IMAGE_TAG=5.1.x-15-g1234567890 CO_APPLY_STATUS=42 "$setup_script"
    assert_failure 42
    assert_output - <<'EOF'
::group::Installing Compliance Operator on poc-1
::endgroup::
EOF
    [[ ! -e "$ROXIE_CALLS" ]]
}

@test "setup rejects a missing image tag before calling roxie" {
    run env -u MAIN_IMAGE_TAG "$setup_script"
    assert_failure
    assert_output --partial "set MAIN_IMAGE_TAG"
    [[ ! -e "$ROXIE_CALLS" ]]
}

@test "setup passes the requested tag and registry to Central and both secured clusters" {
    run env MAIN_IMAGE_TAG=5.1.x-15-g1234567890 "$setup_script"
    assert_success
    run cat "$ROXIE_CALLS"
    assert_output - <<'EOF'
central | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | -
secured-cluster | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443
secured-cluster | second cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443
EOF
    # Compliance keeps the fail-open default for the admission webhooks.
    [[ ! -e "$ROXIE_SCANNER_SETS" && ! -e "$ROXIE_FAILUREPOLICY" ]]
}

@test "setup admission mode skips the Compliance Operator and disables the scanner" {
    run env GITHUB_ACTION=test MAIN_IMAGE_TAG=5.1.x-15-g1234567890 "$setup_script" admission
    assert_success
    refute_output --partial "Installing Compliance Operator"
    assert_output --partial "::group::Deploying Central on poc-1"
    assert_output --partial "::group::Deploying SecuredCluster on poc-2"
    run cat "$ROXIE_SCANNER_SETS"
    assert_output Disabled
    # roxie merges --config and --set in command-line order, so the scanner
    # opt-out must be merged after the suite config to take effect. Central
    # deploys first, so its two records must lead the file.
    run cat "$ROXIE_ARG_ORDER"
    [[ "${lines[0]}" == config && "${lines[1]}" == scanner-set ]]
    # Both secured clusters deploy fail-closed admission webhooks.
    run cat "$ROXIE_FAILUREPOLICY"
    assert_output - <<'EOF'
Fail
Fail
EOF
}

@test "setup rejects a kubeconfig whose current context is not the inventory context" {
    jq '."poc-2".context = "kind-poc-9"' "$CLUSTERS_FILE" >"$BATS_TEST_TMPDIR/mismatch.json"
    export CLUSTERS_FILE="$BATS_TEST_TMPDIR/mismatch.json"
    run env MAIN_IMAGE_TAG=5.1.x-15-g1234567890 "$setup_script"
    assert_failure
    assert_output --partial "has current context 'kind-poc-2', expected inventory context 'kind-poc-9'"
    # Context validation runs before any write.
    [[ ! -e "$ROXIE_CALLS" && ! -e "$ROXIE_SCANNER_SETS" && ! -e "$ROXIE_FAILUREPOLICY" ]]
}

@test "setup rejects an unknown suite before deploying anything" {
    run env MAIN_IMAGE_TAG=5.1.x-15-g1234567890 "$setup_script" bogus
    assert_failure
    assert_output --partial "unknown suite 'bogus'"
    [[ ! -e "$ROXIE_CALLS" ]]
}
