#!/usr/bin/env -S python3 -u

"""
Run qa-tests-backend in an OCP cluster.
"""
import os
from base_qa_e2e_test import make_qa_e2e_test_runner
from clusters import AutomationFlavorsCluster
from common import enable_sfa_for_ocp

# set required test parameters
os.environ["DEPLOY_STACKROX_VIA_OPERATOR"] = "true"
os.environ["ORCHESTRATOR_FLAVOR"] = "openshift"
os.environ["KUBERNETES_PROVIDER"] = "ocp"
os.environ["USE_ROXIE_DEPLOY"] = "true"
# Workload identities are only set up for GCP OpenShift IPI infra clusters
# (flavor `openshift-4`, renamed to `openshift-ipi`).
if (os.environ.get('CLUSTER_FLAVOR_VARIANT', '').startswith(('openshift-4', 'openshift-ipi'))
        and os.environ.get('CLOUD_PROVIDER', 'gcp') == 'gcp'):
    os.environ["SETUP_WORKLOAD_IDENTITIES"] = "true"

enable_sfa_for_ocp()

os.environ["ROX_RISK_REPROCESSING_INTERVAL"] = "15s"
os.environ["ROX_SENSOR_CONNECTION_RETRY_MAX_INTERVAL"] = "30s"

make_qa_e2e_test_runner(cluster=AutomationFlavorsCluster()).run()
