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
cluster's ComplianceSuite runs to completion (phase `DONE`), and each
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
  the kind-ocp clusters already exist (CI creates them with kind-ocp's
  create action; locally, you create them — see below).
- `kind-ocp-config.yaml` — this suite's kind-ocp cluster config: adds
  `openshift-compliance` to the SCC-admission watched namespaces (see the
  file for why, and why the override must keep `openshift-service-ca`).

## Run it locally
Prerequisites and shared steps (docker, kubectl, jq, `kind-ocp` >= v0.3.0,
cloud-provider-kind, roxie) are the framework README's recipe; the
suite-specific deltas are the cluster config and the entrypoint:

```bash
# 1. Create the clusters with THIS suite's config (openshift-compliance
#    under SCC-admission watching) and start cloud-provider-kind:
kind-ocp create --config tests/e2e/kind-compliance/kind-ocp-config.yaml \
  --prefix co-ci --count 2
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

# 2. Stand up CO + StackRox + verify readiness (MAIN_IMAGE_TAG must exist on
#    quay.io/stackrox-io, e.g. a released tag or a PR-build tag):
tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh up

# 3. Point the Go test at the new Central and run it:
export API_ENDPOINT="$(cat /tmp/kind-co-ci/co-ci/state/api-endpoint)"
export ROX_USERNAME=admin
export ROX_ADMIN_PASSWORD="$(cat /tmp/kind-co-ci/co-ci/state/admin-password)"
export MC_PROOF_FILE="/tmp/kind-co-ci/co-ci/state/proof.json"
export MC_KUBECONFIG_DIR="/tmp/kind-co-ci/co-ci/kc"
make -C tests compliance-v2-multicluster-tests

# 4. Tear down:
kind-ocp delete --config '' --prefix co-ci
```

## CI
`.github/workflows/e2e-multicluster-compliance-kind.yaml` runs the flow on
GitHub Actions: it creates the kind-ocp clusters (kind-ocp's pinned
create action, then cloud-provider-kind; see the framework README's
[CI](../kind-multicluster/README.md#ci) section), runs `up` against the
PR's `main`/`central-db` images (already waited for by the shared
dispatcher), then the Go test, and uploads diagnostics. It is a reusable
workflow dispatched by `.github/workflows/e2e-dispatch.yaml`, and it is
pilot-only: branch/tag pushes never select it (the dispatcher marks the job
`pr_only`), forked PRs never select it, and on PRs it runs only when the PR
carries the `e2e-multicluster-compliance-kind` label. The label alone does
not start a run — the dispatcher fires only on PR events — so after
labeling, trigger a run by pushing to the PR branch. A manual
`workflow_dispatch` (input `tag`) becomes available only once this workflow
file is on the default branch: GitHub dispatches only workflows that exist
there.

## Known limitations / hardening TODO
- The CO catalog digest pins the catalog, not the mutable-tag operator and
  content images its CSV references; an unchanged digest can still resolve
  to newer images over time. Mirroring the catalog and those images into a
  StackRox-controlled registry is the follow-up that closes the gap.
- Identical result payloads copied onto the correct destination UIDs are
  undetectable by any comparison against the source clusters.
- kind-ocp is currently a personal repository (`guzalv/kind-ocp`); moving it
  under an org-controlled repository is a precondition for treating this as
  more than a PoC. The actions are pinned by commit SHA, but they build the
  kind-ocp CLI from its release tag with `go install` (integrity from the Go
  checksum database, not a repository-held SHA-256).
