#!/usr/bin/env -S python3 -u

"""
Run operator e2e tests in GKE cluster.
"""
import os
from clusters import GKECluster
from runners import ClusterTestRunner
from ci_tests import OperatorE2eTest
from pre_tests import PreSystemTests
from post_tests import PostClusterTest, FinalPost

os.environ["ORCHESTRATOR_FLAVOR"] = "k8s"
os.environ["KUBERNETES_PROVIDER"] = "gke"

ClusterTestRunner(
    cluster=GKECluster("operator-e2e-test", num_nodes=1, machine_type="e2-standard-8"),
    pre_test=PreSystemTests(),
    test=OperatorE2eTest(
        operator_cluster_type="gke",
        # OPERATOR_E2E_SC_NS is accepted for backwards compatibility with the
        # first release-PR job variants that still set it; drop it once they are
        # migrated to OPERATOR_E2E_SC_NS_MODE.
        sc_ns_mode=os.environ.get("OPERATOR_E2E_SC_NS_MODE")
        or os.environ.get("OPERATOR_E2E_SC_NS", "same"),
    ),
    post_test=PostClusterTest(collect_central_artifacts=False),
    final_post=FinalPost(),
).run()
