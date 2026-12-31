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
    export CO_CALLS="$BATS_TEST_TMPDIR/co-calls"
    cat >"$repo/scripts/roxie.sh" <<'EOF'
#!/usr/bin/env bash
set -eu
[[ $1 == deploy ]]
component=$2
if [[ ! /dev/stdin -ef /dev/null ]]; then
    printf '%s did not receive /dev/null on stdin\n' "$component" >&2
    exit 1
fi
tag= registry= endpoint=- scanner=none config_seen=0
shift 2
while (($#)); do
    case "$1" in
        --config) config_seen=1 ;;
        --tag) tag=$2; shift ;;
        --set)
            case "$2" in
                roxie.imageRegistry=*) registry=${2#*=} ;;
                securedCluster.spec.centralEndpoint=*) endpoint=${2#*=} ;;
                central.spec.scannerV4.scannerComponent=*)
                    # roxie applies --config and --set in argv order, so the
                    # override only wins when it follows --config; record the
                    # exact value together with that position.
                    value=${2#*=}
                    if [[ $config_seen == 1 ]]; then scanner="$value@after-config"; else scanner="$value@before-config"; fi ;;
            esac
            shift ;;
        --envrc)
            printf '%s\n' 'export API_ENDPOINT=central.example.test:443' \
                'export ROX_ADMIN_PASSWORD=test-password' >"$2"
            shift ;;
    esac
    shift
done
printf '%s | %s | %s | %s | %s | scanner=%s\n' "$component" "${KUBECONFIG##*/}" \
    "$tag" "$registry" "$endpoint" "$scanner" >>"$ROXIE_CALLS"
EOF
    cat >"$repo/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
case " $* " in
    *openshift-compliance*|*' subscription '*|*' csv '*|*' profilebundle '*)
        printf '%s\n' "$*" >>"$CO_CALLS" ;;
esac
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
central | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | - | scanner=none
secured-cluster | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443 | scanner=none
secured-cluster | second cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443 | scanner=none
EOF
    [[ -e "$CO_CALLS" ]]
}

@test "lean setup disables Central Scanner V4 without touching the Compliance Operator" {
    run env MAIN_IMAGE_TAG=5.1.x-15-g1234567890 LEAN_FIXTURE=true "$setup_script"
    assert_success
    # The lean fixture must not attempt a Compliance Operator install.
    [[ ! -e "$CO_CALLS" ]]
    run cat "$ROXIE_CALLS"
    # roxie applies --config and --set in argv order: roxie-central.yaml sets
    # scannerV4.scannerComponent: Enabled, so the exact Disabled override must
    # come after --config and must not leak into the secured-cluster calls.
    assert_output - <<'EOF'
central | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | - | scanner=Disabled@after-config
secured-cluster | first cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443 | scanner=none
secured-cluster | second cluster | 5.1.x-15-g1234567890 | quay.io/stackrox-io | central.example.test:443 | scanner=none
EOF
}
