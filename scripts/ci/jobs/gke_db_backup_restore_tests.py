#!/usr/bin/env -S python3 -u

"""
Run database backup and restore in a GKE cluster
"""
import os
from runners import ClusterTestRunner
from clusters import GKECluster
from pre_tests import PreSystemTests
from ci_tests import StandaloneDBBackupRestore
from post_tests import PostClusterTest, FinalPost

# set required test parameters
os.environ["ORCHESTRATOR_FLAVOR"] = "k8s"
os.environ["KUBERNETES_PROVIDER"] = "gke"
os.environ["STORAGE_CLASS"] = "faster"

ClusterTestRunner(
    cluster=GKECluster("db-backup-test", num_nodes=1, machine_type="e2-standard-4"),
    pre_test=PreSystemTests(),
    test=StandaloneDBBackupRestore(),
    post_test=PostClusterTest(
        check_stackrox_logs=False,
    ),
    final_post=FinalPost(
        store_qa_tests_data=False,
    ),
).run()
