#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../test_helpers.bats"

setup() {
    source "${BATS_TEST_DIRNAME}/../gke.sh"
    export GITHUB_ACTION=test
    export CLOUDSDK_CONFIG=reporting
    export CLOUDSDK_CORE_PROJECT=reporting-project
    export CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE=reporting.json
    export GOOGLE_APPLICATION_CREDENTIALS=reporting.json
    export GKE_CLOUDSDK_CONFIG="$BATS_TEST_TMPDIR/gke"
}

@test "direct GKE uses the federated gcloud configuration for provisioning and kubectl" {
    assign_env_variables() { :; }
    create_cluster() {
        echo "config=$CLOUDSDK_CONFIG project=${CLOUDSDK_CORE_PROJECT-unset}"
        echo "override=${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE-unset} adc=${GOOGLE_APPLICATION_CREDENTIALS-unset}"
    }
    kubectl() {
        if [[ "$2" == view ]]; then
            echo cluster-user
        else
            echo "$*"
        fi
    }

    run provision_gke_cluster test
    assert_success
    assert_line "config=$GKE_CLOUDSDK_CONFIG project=unset"
    assert_line "override=unset adc=unset"
    assert_line "config set-credentials cluster-user --exec-env=CLOUDSDK_CONFIG=$GKE_CLOUDSDK_CONFIG"
    assert_equal "$CLOUDSDK_CONFIG" reporting
}

@test "teardown reuses the provisioning configuration in a separate step" {
    export CLUSTER_NAME=test-cluster
    unset ARTIFACT_DIR
    gcloud() { echo "$CLOUDSDK_CONFIG: $*"; }

    run teardown_gke_cluster true
    assert_success
    assert_line "$GKE_CLOUDSDK_CONFIG: container clusters delete test-cluster --async"
}

@test "direct GKE fails without federation even when reporting credentials are present" {
    unset GKE_CLOUDSDK_CONFIG
    run setup_gke_auth
    assert_failure
    assert_output --partial GKE_CLOUDSDK_CONFIG
}

@test "OpenShift CI keeps its existing GCP authentication" {
    unset GITHUB_ACTION
    export OPENSHIFT_CI=true
    setup_gcp() { echo "existing GCP auth"; }

    unset GKE_CLOUDSDK_CONFIG
    run setup_gke_auth
    assert_success
    assert_output "existing GCP auth"
}
