# Multi-cluster compliance e2e on the kind-ocp framework

This directory is the compliance **suite** on top of the reusable multi-cluster
framework in [`tests/e2e/kind-multicluster/`](../kind-multicluster/README.md)
— the first user of it. The framework stands up StackRox Central plus **N
secured clusters** on OCP-like kind clusters and verifies that every secured
cluster is registered in Central; see its README for the framework framing,
the division of labor (kind-ocp, cloud-provider-kind, roxie), and the
composition contract this suite follows. What this directory adds is the
compliance half: a real upstream Compliance Operator (CO) per cluster, at full
OpenShift fidelity (real `ocp4`/`rhcos4` ProfileBundles, so `ocp4-cis` checks
produce real PASS/FAIL instead of NOT-APPLICABLE), and a compliance-flavored
readiness gate.

## What the included test proves
`tests/compliance_operator_v2_multicluster_test.go`
(`TestComplianceV2MultiClusterScanFanout`, build tag `compliance_multicluster`
on top of `compliance`, run via `make -C tests
compliance-v2-multicluster-tests`) exercises a scenario that is
**impossible to test today** without this framework: it creates ONE
`ComplianceScanConfiguration` targeting every secured cluster and verifies
that (1) Central tracks a distinct, HEALTHY CO integration per cluster, (2)
the scan configuration fans out its status to all of them and each cluster's
ComplianceSuite actually runs to completion (phase `DONE`), and (3) real
per-cluster PASS/FAIL results round-trip and are attributed to the correct
cluster. The test consumes the framework's single verified inventory,
`proof.json` (one row per cluster: name, ready flag, Central cluster id;
passed in via `MC_PROOF_FILE`), so it targets exactly the clusters whose
verification succeeded -- never a stale or unaudited cluster set -- and it
verifies attribution with an independent channel: for each staged
cluster it reads the cluster's OWN `ComplianceSuite` and
`ComplianceCheckResult` objects directly (via the per-cluster kubeconfigs
the framework stages under `$WORK/kc/`, read via `MC_KUBECONFIG_DIR`) and
requires Central's per-cluster rows for the scan configuration to match
that cluster's UID→status map exactly — same check UIDs (the
`ComplianceCheckResult` object UIDs sensor forwards as the result id), same
statuses, no duplicates, no rows for unstaged clusters. Since the check
UIDs are per-cluster Kubernetes object identities, a result set swapped or
copied between cluster ids cannot match. No
single-cluster/kind test, and no Prow job, can cover cross-cluster fan-out,
because there is no second cluster to fan out to.

## Layout
- `setup-multicluster-compliance-ci.sh` — idempotent, non-interactive
  entrypoint (`up` | `verify`). Sources the framework script
  (`../kind-multicluster/setup-multicluster-ci.sh`) and composes its `stage` →
  `deploy` → `verify` stages around the CO install. Assumes the kind-ocp
  clusters already exist (CI creates them with the composite action; locally,
  you create them — see below).
- `kind-ocp-config.yaml` — this suite's kind-ocp cluster config: makes the
  emulated SCC admission watch `openshift-compliance` (see the file for why
  the ProfileBundle parser pods never start without it).

## Compliance Operator install: OLM, not a hand-reconstructed manifest
CO is installed the same way OpenShift installs it: a CatalogSource +
OperatorGroup + Subscription against upstream OLM (which kind-ocp's `olm`
layer has already installed in the `olm` namespace), pointed at
`CO_CATALOG_IMAGE`. The operator Deployment, its RBAC, and its own CRDs all
come from that catalog's CSV bundle — none of it is authored in this repo.

**Content-image determinism caveat:** the upstream catalog's CSV ignores the
Subscription's `config.env` `PLATFORM`/`RELATED_IMAGE_PROFILE` overrides (a
known mismatch between the catalog's declared channel head and the CSV it
actually ships), so neither the operator PLATFORM mode nor the ProfileBundle
content image can be overridden per-run. Both come from whatever the pinned
`CO_CATALOG_IMAGE` digest bundles. That digest pins the catalog, but the CSV
inside it references the operator and content images by mutable tags, so an
unchanged digest can still resolve to newer images over time. Mirroring the
catalog and the images it references into a StackRox-controlled registry (see
Known limitations below) is the follow-up that closes that gap; until then,
bump the digest to change either value intentionally — don't try to override
it via the Subscription.

## Run it locally
```bash
# Needs: docker, kubectl, jq, go (for roxie via scripts/roxie.sh), and
#        kind-ocp >= v0.3.0 on PATH.
# 1. Create the OCP-like kind clusters (full profile = OLM + real OpenShift
#    CRDs/objects/SCCs + the SCC-UID webhook, watching openshift-compliance
#    per kind-ocp-config.yaml) and start cloud-provider-kind:
kind-ocp create --config tests/e2e/kind-compliance/kind-ocp-config.yaml \
  --prefix co-ci --count 2
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &
# (If you ever delete/recreate the clusters, restart cloud-provider-kind too:
# it caches per-cluster apiserver endpoints and will not serve LoadBalancers
# for the new generation otherwise.)

# 2. Stand up CO + StackRox + verify readiness (MAIN_IMAGE_TAG must exist on
#    quay.io/stackrox-io, e.g. a released tag or a PR-build tag):
export MAIN_IMAGE_TAG="$(make --quiet --no-print-directory tag)"   # or a released tag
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
With `KUBECONFIG` unset and a `kind-ocp` binary on `PATH`, step 2 derives the
kubeconfig concat from kind-ocp's state root itself. Alternatively set
`KUBECONFIG` to the colon-joined per-cluster kubeconfigs and
`MC_CLUSTER_CONTEXTS` to the context list (this is what CI does).

## CI
`.github/workflows/e2e-multicluster-compliance-kind.yaml` runs the flow on
GitHub Actions: it creates the kind-ocp clusters (composite action, with
cloud-provider-kind), runs `up` against the PR's `main`/`central-db` images
(already waited for by the shared dispatcher), then the Go test, and uploads
diagnostics. It is a reusable workflow dispatched by
`.github/workflows/e2e-dispatch.yaml`, and it is pilot-only: branch/tag
pushes never select it (the dispatcher marks the job `pr_only`), and on PRs
it runs only when the PR carries the `e2e-multicluster-compliance-kind`
label. Adding the label alone does NOT start a run — the dispatcher fires
only on PR events (opened/reopened/synchronize/ready_for_review) — so
after labeling, trigger a run by pushing to the PR branch or via a manual
`workflow_dispatch` on the branch (both that entry point and this workflow
take a `tag`).

## Known limitations / hardening TODO
- Node (`rhcos4-*`) scans and MachineConfig remediation are out of scope; kind
  nodes are not RHCOS. `ocp4-*` platform scans produce real results thanks to
  kind-ocp's platform objects.
- Attribution limits: the UID-keyed cross-check catches swapped, copied and
  misattributed result sets; the scan configuration carries no schedule, so
  CO creates no rerun controller and no rerun can occur mid-poll (the poll
  still re-reads both sides every attempt), and identical payloads copied
  onto the correct destination UIDs are undetectable by any comparison
  against the source clusters.
- The CO catalog image is the upstream community catalog pinned by digest in
  the workflow (the digest pins the catalog, not the mutable-tag images its
  CSV references); mirror the catalog and those images into a
  StackRox-controlled registry before relying on this as a hard gate.
- kind-ocp is currently a personal repository (`guzalv/kind-ocp`); the release
  binary is SHA-256-verified by the composite action, but moving it under an
  org-controlled repository is a precondition for treating this as more than
  a PoC.

## Path to a wider migration
This PoC is a single, narrow demo (one test, one suite) to validate the
framework shape. If it proves out, the natural next steps are: (1) let other
suites that currently have no way to test multi-cluster behavior adopt the
framework harness, and (2) evaluate migrating parts of the existing Prow e2e
suite that don't strictly need real OpenShift infrastructure onto kind
(single- or multi-cluster, as each suite needs). Both are follow-up work, not
part of this PR.
