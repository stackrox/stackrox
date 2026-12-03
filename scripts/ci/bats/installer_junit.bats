setup() {
    source "$BATS_TEST_DIRNAME/../../../.openshift-ci/end.sh"
    export SHARED_DIR="$BATS_TEST_TMPDIR" ARTIFACT_DIR="$BATS_TEST_TMPDIR/reports"
    export CREATE_CLUSTER_OUTCOME="$OUTCOME_FAILED" CLUSTER_FLAVOR_VARIANT=openshift
    debug="$SHARED_DIR/cluster_create_failure_debug.txt"
}

@test "unfamiliar bootstrap error retains the installer phase" {
    echo 'level=error msg="Bootstrap failed to complete: previously unseen reason"' > "$debug"
    generate_cluster_junit
    grep -F 'name="Bootstrap failed to complete" classname="Bootstrap"' "$ARTIFACT_DIR/junit-misc/junit-Bootstrap.xml"
}

@test "bootstrap diagnosis takes priority over wait and gather errors" {
    printf '%s\n' 'level=error msg="Bootstrap failed to complete: Get https://cluster.example/version: EOF"' \
        'level=error msg="The bootstrap machine failed to download the release image"' \
        'level=error msg="Invalid log bundle"' > "$debug"
    generate_cluster_junit
    grep -F 'name="The bootstrap machine failed to download the release image" classname="Bootstrap"' "$ARTIFACT_DIR/junit-misc/junit-Bootstrap.xml"
}

@test "unseen installer asset and error are reported without a mapping" {
    echo 'level=fatal msg="failed to generate asset \"New Installer Asset\": previously unseen reason"' > "$debug"
    generate_cluster_junit
    grep -F 'name="New Installer Asset" classname="OpenShift installer asset"' "$ARTIFACT_DIR/junit-misc/junit-OpenShift installer asset.xml"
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
