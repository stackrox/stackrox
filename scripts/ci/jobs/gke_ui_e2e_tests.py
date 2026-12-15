#!/usr/bin/env -S python3 -u

"""
Run the UI e2e test in a GKE cluster
"""
import os
from runners import ClusterTestRunner
from clusters import GKECluster
from pre_tests import PreSystemTests
from ci_tests import UIE2eTest
from post_tests import PostClusterTest, FinalPost

# set required test parameters
os.environ["ORCHESTRATOR_FLAVOR"] = "k8s"
os.environ["KUBERNETES_PROVIDER"] = "gke"

# Override test env defaults here:
# (for defaults see: tests/e2e/lib.sh export_test_environment())
os.environ["SCANNER_V4_DB_STORAGE_CLASS"] = "stackrox-gke-ssd"
os.environ["SCANNER_CI_DISPOSABLE_DB"] = "true"
os.environ["SENSOR_SCANNER_SUPPORT"] = "true"
# Optimize Scanner V4 startup time by loading only RHEL vulnerability bundles
# UI tests only scan RHEL/UBI images (StackRox components) - no user workloads deployed
os.environ["SCANNER_V4_CI_VULN_BUNDLE_ALLOWLIST"] = "rhel-vex,stackrox-rhel-csaf,manual,epss,nvd"

ClusterTestRunner(
    cluster=GKECluster("ui-e2e-test", num_nodes=1, machine_type="e2-standard-4"),
    pre_test=PreSystemTests(),
    test=UIE2eTest(),
    post_test=PostClusterTest(
        check_stackrox_logs=True,
    ),
    final_post=FinalPost(),
).run()
