#!/usr/bin/env -S python3 -u

"""
Run operator e2e tests in an OCP cluster.
"""
import os
from runners import ClusterTestRunner
from clusters import AutomationFlavorsCluster
from ci_tests import OperatorE2eTest
from pre_tests import PreSystemTests
from post_tests import PostClusterTest, FinalPost

os.environ["ORCHESTRATOR_FLAVOR"] = "openshift"
os.environ["KUBERNETES_PROVIDER"] = "ocp"

ClusterTestRunner(
    cluster=AutomationFlavorsCluster(),
    pre_test=PreSystemTests(),
    # OPERATOR_E2E_SC_NS is set by CI job variants (same/separate SecuredCluster namespace).
    test=OperatorE2eTest(sc_ns=os.environ.get("OPERATOR_E2E_SC_NS", "same")),
    post_test=PostClusterTest(collect_central_artifacts=False),
    final_post=FinalPost(),
).run()
