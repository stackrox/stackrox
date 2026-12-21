# Multi-cluster compliance e2e on the kind-ocp framework

The compliance **suite** on top of the reusable multi-cluster framework in
[`tests/e2e/kind-multicluster/`](../kind-multicluster/README.md) — see that
README for the framework framing, the division of labor (kind-ocp,
cloud-provider-kind, roxie), and the composition contract this suite
follows. This directory adds the compliance half: a real upstream Compliance
Operator (CO) per cluster via OLM (real `ocp4`/`rhcos4` ProfileBundles, so
`ocp4-cis` checks evaluate to real PASS/FAIL instead of NOT-APPLICABLE), and
a compliance-flavored readiness gate.

## What the test proves
`TestComplianceV2MultiClusterScanFanout`
(`tests/compliance_operator_v2_multicluster_test.go`, build tag
`compliance_multicluster`, run via `make -C tests
compliance-v2-multicluster-tests`) creates one `ComplianceScanConfiguration`
targeting every staged cluster and verifies the fan-out end to end: every
cluster's ComplianceSuite runs to its terminal state (phase `DONE`, result
`NON-COMPLIANT` — the profile yields real FAIL checks), each cluster's live
`ScanSettingBinding` references the requested profile, and each
cluster's real per-cluster PASS/FAIL results round-trip to Central and are
attributed to that cluster — Central's rows are compared, keyed by check
UID, against each cluster's own live `ComplianceCheckResult` objects, so a
result set swapped or copied between cluster ids cannot match. No Prow job
or single-cluster kind test can cover this: there is no second cluster to
fan out to.

## Layout
- `setup-multicluster-compliance-ci.sh` — idempotent, non-interactive
  entrypoint (`up` | `verify`). Sources the framework script and composes
  its `stage` → `deploy` → `verify` stages around the CO install. Assumes
  the kind-ocp clusters already exist (CI creates them with the composite
  action; locally, you create them — see below).
- `yaml/roxie-central.yaml` — the framework's Central template with the
  Scanner V4 components' CPU requests cut to 10m: at the framework's
  defaults the trio requests ~1.3 CPU and starves the co-located sensor
  pod on the shared 4-vCPU runner ("Insufficient cpu"). The scanner stays
  enabled and the framework's scanning gate stays active — this suite's
  workflow is the only CI the gate gets.
- `kind-ocp-config.yaml` — this suite's kind-ocp cluster config: adds
  `openshift-compliance` to the SCC-admission watched namespaces (see the
  file for why; kind-ocp appends `openshift-service-ca` itself).

## Run it locally
Prerequisites and shared steps (docker, kubectl, jq, envsubst,
`kind-ocp` >= v0.3.0,
cloud-provider-kind, roxie) are the framework README's recipe; the
suite-specific deltas are the cluster config and the entrypoint:

```bash
# 0. Same WORK the script defaults to (the recipe below uses it throughout;
#    the CI workflow pins it the same way):
WORK="${TMPDIR:-/tmp}/kind-co-ci/co-ci"

# 1. Create the clusters with THIS suite's config (openshift-compliance
#    under SCC-admission watching) and start cloud-provider-kind:
kind-ocp create --config tests/e2e/kind-compliance/kind-ocp-config.yaml \
  --prefix co-ci --count 2
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

# 2. Stand up CO + StackRox + verify readiness (MAIN_IMAGE_TAG must exist on
#    quay.io/stackrox-io, e.g. a released tag or a PR-build tag):
export MAIN_IMAGE_TAG=<tag>
tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh up

# 3. Point the Go test at the new Central and run it:
export API_ENDPOINT="$(cat "$WORK/state/api-endpoint")"
export ROX_USERNAME=admin
export ROX_ADMIN_PASSWORD="$(cat "$WORK/state/admin-password")"
export MC_PROOF_FILE="$WORK/state/proof.json"
export MC_KUBECONFIG_DIR="$WORK/kc"
make -C tests compliance-v2-multicluster-tests

# 4. Tear down (stop the provider first: it watches Docker and would
#    otherwise reconcile against the dying clusters):
pkill -f cloud-provider-kind
kind-ocp delete --config '' --prefix co-ci
```

## CI
`.github/workflows/e2e-multicluster-compliance-kind.yaml` runs the flow on
GitHub Actions: it creates the kind-ocp clusters (kind-ocp's own create
action, plus cloud-provider-kind), runs `up` against the PR's `main`/`central-db` images
(already waited for by the shared dispatcher), then the Go test, and uploads
diagnostics. It is a reusable workflow dispatched by
`.github/workflows/e2e-dispatch.yaml`, and it is pilot-only: branch/tag
pushes never select it (the dispatcher marks the job `pr_only`), and on PRs
it runs only when the PR carries the `e2e-multicluster-compliance-kind`
label. The label alone does not start a run — the dispatcher fires only on
PR events — so after labeling, trigger a run by pushing to the PR head
branch. Pre-merge, a manual `workflow_dispatch` is not an option: GitHub
offers dispatch solely for workflows on the default branch, and this one is
not on `master` until the PR lands. The dispatch entry point (which takes an
explicit `tag`) becomes available then.

## Known limitations / hardening TODO
- The CO catalog digest pins the catalog, not the mutable-tag operator and
  content images its CSV references; an unchanged digest can still resolve
  to newer images over time. Mirroring the catalog and those images into a
  StackRox-controlled registry is the follow-up that closes the gap.
- Identical result payloads copied onto the correct destination UIDs are
  undetectable by any comparison against the source clusters.
