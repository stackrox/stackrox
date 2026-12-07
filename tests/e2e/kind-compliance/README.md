# Multi-cluster e2e framework on kind-ocp — compliance is the first user

Multi-cluster e2e tests don't exist in this repo today: Prow only ever
provisions a **single** OpenShift cluster per job, so any scenario that needs
more than one real cluster — cross-cluster fan-out, N independent integrations,
per-cluster attribution — has had nowhere to run as an automated test.

This directory is a **reusable framework** that stands up StackRox Central plus
**N secured clusters**, each running a real upstream Compliance Operator (CO)
at full OpenShift fidelity (real `ocp4`/`rhcos4` ProfileBundles, so `ocp4-cis`
checks produce real PASS/FAIL instead of NOT-APPLICABLE). **Compliance is the
first user of the framework**, not its only intended one: the harness only
installs the CO and wires the clusters into one Central — it has no
compliance-specific assertions baked in — so other suites that need several
real clusters can stand up on the same scaffolding.

## What the included test proves
`tests/compliance_operator_v2_multicluster_test.go`
(`TestComplianceV2MultiClusterScanFanout`, build tag `compliance`, run via
`make -C tests compliance-v2-multicluster-tests`) exercises a scenario that is
**impossible to test today** without this framework: it creates ONE
`ComplianceScanConfiguration` targeting every secured cluster and verifies
that (1) Central tracks a distinct, HEALTHY CO integration per cluster, (2)
the scan configuration fans out its status to all of them, and (3) real
per-cluster PASS/FAIL results round-trip and are attributed to the correct
cluster. No single-cluster/kind test, and no Prow job, can cover cross-cluster
fan-out, because there is no second cluster to fan out to.

## Division of labor (almost nothing lives here)
The framework deliberately owns as little as possible:

- **[kind-ocp](https://github.com/guzalv/kind-ocp)** (external, pinned)
  creates the N kind clusters and applies the OpenShift layers each needs:
  `config.openshift.io` CRDs + singletons, the `master` node label, upstream
  OLM, the real `openshift/api` CRDs, the platform objects/SCCs, the
  SCC-UID admission webhook, and the real service-ca operator (which mints
  the serving-cert secrets every OpenShift-mode component here needs).
  Nothing OpenShift-related is emulated in this
  repo. In CI, `.github/actions/create-kind-ocp-clusters` installs the pinned
  release, creates + verifies the clusters, and starts cloud-provider-kind.
- **cloud-provider-kind** gives `Service type=LoadBalancer` a real IP on the
  shared kind Docker network — reachable from the runner AND from every other
  cluster's pods (that cross-cluster path is what Sensors use). This is why
  the deploy path needs no NodePort/docker-inspect tricks and no port-forward.
- **roxie** (repo-pinned via `scripts/roxie.sh`) deploys Central (LB exposure,
  `resourceProfile: ci`, Scanner V4 disabled) on cluster 1 and a
  SecuredCluster on every cluster, waits for readiness, and wires
  endpoints/credentials/init-bundles itself.
- **This directory** (`setup-multicluster-compliance-ci.sh`, `up` | `verify`)
  installs a real CO via OLM on every cluster (CatalogSource +
  OperatorGroup + Subscription against the digest-pinned
  `CO_CATALOG_IMAGE` — the same way OpenShift installs it), drives roxie, and
  gates on compliance readiness (every cluster registered in Central, CO
  integration HEALTHY, a real profile synced). The actual test assertions are
  the Go test itself.

## Layout
- `setup-multicluster-compliance-ci.sh` — idempotent, non-interactive
  entrypoint (`up` | `verify`). Assumes the kind-ocp clusters already exist
  (CI creates them with the composite action; locally, you create them — see
  below).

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
`CO_CATALOG_IMAGE` digest bundles. That digest is the only way to change
either value intentionally — bump it, don't try to override it via the
Subscription.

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
`.github/workflows/e2e-dispatch.yaml` — it only runs on a PR when the PR
carries the `e2e-multicluster-compliance-kind` label (opt-in, like the other
heavier e2e jobs), or always on push/tag builds. It can also be run directly
via `workflow_dispatch`, supplying a `tag`.

## Known limitations / hardening TODO
- Node (`rhcos4-*`) scans and MachineConfig remediation are out of scope; kind
  nodes are not RHCOS. `ocp4-*` platform scans produce real results thanks to
  kind-ocp's platform objects.
- The CO catalog image is the upstream community catalog pinned by digest in
  the workflow; mirror it into a StackRox-controlled registry before relying
  on this as a hard gate.
- kind-ocp is currently a personal repository (`guzalv/kind-ocp`); the release
  binary is SHA-256-verified by the composite action, but moving it under an
  org-controlled repository is a precondition for treating this as more than
  a PoC.

## Path to a wider migration
This PoC is a single, narrow demo (one test, one suite) to validate the
framework shape. If it proves out, the natural next steps are: (1) let other
suites that currently have no way to test multi-cluster behavior adopt this
harness, and (2) evaluate migrating parts of the existing Prow e2e suite that
don't strictly need real OpenShift infrastructure onto kind (single- or
multi-cluster, as each suite needs). Both are follow-up work, not part of
this PR.
