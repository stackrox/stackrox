# Multi-cluster compliance e2e on the kind-ocp framework

The suite installs the upstream Compliance Operator (CO) via OLM on each
cluster. The `ocp4` and `rhcos4` ProfileBundles let `ocp4-cis` checks
return PASS or FAIL instead of NOT-APPLICABLE.

## What the test proves
`TestComplianceV2MultiClusterScanFanout` in
`tests/compliance_operator_v2_multicluster_test.go` (build tag
`compliance_multicluster`) creates one `ComplianceScanConfiguration` for
all staged clusters. For each cluster, it verifies that:

- The `ComplianceSuite` reaches `DONE` with result `NON-COMPLIANT`.
- The live `ScanSettingBinding` references the requested profile.
- Central's results match the cluster's live `ComplianceCheckResult`
  objects by check UID and status, catching swaps or copies across clusters.

## Layout
- `setup-multicluster-compliance-ci.sh` — idempotent, non-interactive
  entrypoint (`up` | `verify`). Sources the framework script and composes
  its `stage` → `deploy` → `verify` stages around the CO install. Assumes
  the kind-ocp clusters already exist (CI creates them with the composite
  action; locally, you create them — see below).
- `yaml/roxie-central.yaml` — Scanner V4's default CPU requests (400m indexer,
  400m matcher, 250m database) left Sensor pending on the shared 4-vCPU runner.
  Each now requests 10m. The CI limits and scanning gate stay in place.
- `kind-ocp-config.yaml` — this suite's kind-ocp cluster config: adds
  `openshift-compliance` to the SCC-admission watched namespaces (see the
  file for why; kind-ocp appends `openshift-service-ca` itself).

Env, set before sourcing (defaults in parentheses): `MC_CLUSTER_PREFIX`
(`co-ci`, this suite's own default, so its clusters and `$WORK` never
collide with the framework's `mc-ci` ones), `WORK`
(`${TMPDIR:-/tmp}/kind-co-ci/<prefix>`), `CO_CATALOG_IMAGE` (pinned catalog
digest; the operator and ProfileBundle images come from its CSV — see known
limitations), `REAL_PROFILE_NAME` (`ocp4-cis`, the profile the readiness
gate waits for), `TIMEOUT_ROLLOUT` (`900`s, CO install + rollout waits).
See the [framework configuration](../kind-multicluster/README.md#configuration)
for shared variables.

## Run it locally
Install the [framework prerequisites](../kind-multicluster/README.md#run-it-locally)
(`kind-ocp` >= v0.3.0). Use a release or PR image tag from `quay.io/stackrox-io`.

```bash
WORK="${TMPDIR:-/tmp}/kind-co-ci/co-ci"

kind-ocp create --config tests/e2e/kind-compliance/kind-ocp-config.yaml \
  --prefix co-ci --count 2
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

export MAIN_IMAGE_TAG=<tag>
tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh up

export API_ENDPOINT="$(cat "$WORK/state/api-endpoint")"
export ROX_USERNAME=admin
export ROX_ADMIN_PASSWORD="$(cat "$WORK/state/admin-password")"
export MC_PROOF_FILE="$WORK/state/proof.json"
export MC_KUBECONFIG_DIR="$WORK/kc"
make -C tests compliance-v2-multicluster-tests

# Stop the provider first so it cannot reconcile clusters during deletion.
pkill -f cloud-provider-kind
kind-ocp delete --config '' --prefix co-ci
```

## CI
Add the `e2e-multicluster-compliance-kind` label to the PR, then push to
the PR head branch. The label alone does not trigger a run.
`.github/workflows/e2e-dispatch.yaml` selects this suite only on PR events,
never on branch or tag push events.

`.github/workflows/e2e-multicluster-compliance-kind.yaml` uses the PR's
`main` and `central-db` images and uploads diagnostics, including the
verification JUnit report. junit2jira runs in dry-run mode for verification
failures unless the PR has the `ci-test-junit-processing` label. Labeled PRs
report verification failures to the `ROX` Jira project. Manual
`workflow_dispatch` requires an explicit `tag` and the workflow file on
the default branch.

## Known limitations
- The CO catalog digest pins only the catalog. Its CSV references mutable
  operator and content image tags, so those images can change independently.
- Identical result payloads copied onto the correct destination UIDs are
  undetectable by any comparison against the source clusters.
