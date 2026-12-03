setup() {
    source "$BATS_TEST_DIRNAME/../../../.openshift-ci/end.sh"
    export SHARED_DIR="$BATS_TEST_TMPDIR" ARTIFACT_DIR="$BATS_TEST_TMPDIR/reports"
    export CREATE_CLUSTER_OUTCOME="$OUTCOME_FAILED" CLUSTER_FLAVOR_VARIANT=openshift
    debug="$SHARED_DIR/cluster_create_failure_debug.txt"
}

@test "registry rejection identifies the bootstrap image pull" {
    printf '%s\n' 'The bootstrap machine failed to download the release image' 'unable to retrieve auth token: unauthorized' > "$debug"
    generate_cluster_junit
    grep -F 'name="Release image registry authentication" classname="OpenShift bootstrap"' "$ARTIFACT_DIR/junit-misc/junit-OpenShift bootstrap.xml"
}

@test "Terraform stage survives the installer log tail" {
    echo 'failure applying terraform for "bootstrap" stage' > "$debug"
    seq 20 >> "$debug"
    generate_cluster_junit
    grep -F 'name="bootstrap" classname="OpenShift installer Terraform"' "$ARTIFACT_DIR/junit-misc/junit-OpenShift installer Terraform.xml"
}

@test "unknown error preserves generic diagnostic" {
    echo 'error: unknown' > "$debug"
    generate_cluster_junit
    grep -F 'error: unknown' "$ARTIFACT_DIR/junit-misc/junit-Cluster.xml"
}

@test "missing debug file preserves generic artifact pointer" {
    generate_cluster_junit
    grep -F 'See build.log and Artifacts for details' "$ARTIFACT_DIR/junit-misc/junit-Cluster.xml"
}
