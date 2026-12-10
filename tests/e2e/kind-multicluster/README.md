# Multi-cluster e2e framework on kind-ocp

Multi-cluster e2e tests don't exist in this repo today: Prow only ever
provisions a **single** OpenShift cluster per job, so any scenario that needs
more than one real cluster — cross-cluster fan-out, N independent integrations,
per-cluster attribution — has had nowhere to run as an automated test.

This directory is a **reusable framework** that stands up StackRox Central plus
**N secured clusters** on OCP-like kind clusters, and verifies that every
secured cluster is registered in Central. It has no suite-specific assertions
baked in: suites that need several real clusters stand up on the same
scaffolding by sourcing the setup script and composing their own setup around
its stages (see [Adding a suite on top](#adding-a-suite-on-top)).

## Division of labor (almost nothing lives here)
The framework deliberately owns as little as possible:

- **[kind-ocp](https://github.com/guzalv/kind-ocp)** (external, pinned)
  creates the N kind clusters and applies the OpenShift layers each needs:
  `config.openshift.io` CRDs + singletons, the `master` node label, upstream
  OLM, the real `openshift/api` CRDs, the platform objects/SCCs, the SCC-UID
  admission webhook, and the real service-ca operator (which mints the
  serving-cert secrets every OpenShift-mode component here needs). Nothing
  OpenShift-related is emulated in this repo. In CI,
  `.github/actions/create-kind-ocp-clusters` installs the pinned release
  (SHA-256-verified), creates + verifies the clusters, and starts
  cloud-provider-kind; `.github/actions/delete-kind-ocp-clusters` tears them
  down. kind-ocp is currently a personal repository — fine for a PoC, but
  moving it under an org-controlled repository is a precondition for treating
  this as more than that.
- **cloud-provider-kind** gives `Service type=LoadBalancer` a real IP on the
  shared kind Docker network — reachable from the runner AND from every other
  cluster's pods (that cross-cluster path is what Sensors use). This is why
  the deploy path needs no NodePort/docker-inspect tricks and no port-forward.
- **roxie** (repo-pinned via `scripts/roxie.sh`) deploys Central (LB exposure,
  `resourceProfile: ci`, Scanner V4 disabled) on cluster 1 and a
  SecuredCluster on every cluster, waits for readiness, and wires
  endpoints/credentials/init-bundles itself.
- **This directory** (`setup-multicluster-ci.sh`, `up` | `stage` | `verify`)
  drives roxie and gates on a generic readiness gate (every cluster registered
  in Central). Suite-specific setup and the actual test assertions live in the
  suites.

## Layout
- `setup-multicluster-ci.sh` — idempotent, non-interactive entrypoint
  (`up` | `stage` | `verify`), and the library suites source. Assumes the
  kind-ocp clusters already exist (CI creates them with the composite action;
  locally, you create them — see below).

## Run it locally
```bash
# Needs: docker, kubectl, jq, git + curl (roxie is curl-downloaded by
#        scripts/roxie.sh), kind-ocp >= v0.3.0 and cloud-provider-kind on
#        PATH.
# 1. Create the OCP-like kind clusters (full profile = OLM + real OpenShift
#    CRDs/objects/SCCs + the SCC-UID webhook) and start cloud-provider-kind:
kind-ocp create --config '' --prefix mc-ci --count 2 --profile full
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &
# (If you ever delete/recreate the clusters, restart cloud-provider-kind too:
# it caches per-cluster apiserver endpoints and will not serve LoadBalancers
# for the new generation otherwise.)

# 2. Stand up StackRox + verify readiness (MAIN_IMAGE_TAG must exist on
#    quay.io/stackrox-io, e.g. a released tag or a PR-build tag):
export MAIN_IMAGE_TAG="$(make --quiet --no-print-directory tag)"   # or a released tag
tests/e2e/kind-multicluster/setup-multicluster-ci.sh up

# 3. Use the Central the framework stood up. State lives under $WORK/state
#    (default /tmp/kind-mc-ci/<prefix>/state): api-endpoint, admin-password,
#    ca.crt, and proof.json (per-cluster readiness).

# 4. Tear down:
kind-ocp delete --config '' --prefix mc-ci
```
With `KUBECONFIG` unset and a `kind-ocp` binary on `PATH`, step 2 derives the
kubeconfig concat from kind-ocp's state root itself. Alternatively set
`KUBECONFIG` to the colon-joined per-cluster kubeconfigs and
`MC_CLUSTER_CONTEXTS` to the context list (this is what CI does).

## Adding a suite on top
`setup-multicluster-ci.sh` is both a CLI and a sourceable library: its `main`
only runs when the script is executed, not when it is sourced. A suite script
sources it and composes the stages around its own setup:

1. Set the suite's env — at least `MC_CLUSTER_PREFIX` /
   `MC_CLUSTER_CONTEXTS` to match the clusters the suite creates, and
   `MAIN_IMAGE_TAG` — **before** sourcing, so the framework defaults do not
   apply.
2. `source tests/e2e/kind-multicluster/setup-multicluster-ci.sh`. Sourcing
   applies `set -euo pipefail` to the sourcing shell and assigns
   `SCRIPT_DIR`, `REPO_ROOT`, `WORK`, `STATE_DIR`, `ROX_NS`, and the `MC_*`
   defaults — define your own `MC_*` before sourcing.
3. `stage` — prechecks and kubeconfig staging (one minified kubeconfig per
   cluster under `$WORK/kc/<name>`).
4. Insert the suite's own setup here, between `stage` and `deploy` — e.g.
   installing an operator on every cluster, each phase in a subshell with
   `KUBECONFIG="$WORK/kc/$name"` pointing at exactly one cluster.
5. `deploy` — Central on the first cluster, SecuredCluster on every cluster
   (roxie owns it all).
6. Optionally override functions after sourcing. `cluster_ready <name>
   <centralId>`: verify calls it once per cluster with the Central record id
   already validated against the cluster's live kube-system UID, and the
   default gate is a no-op (registration and identity binding are already
   proven); a suite can redefine it to add suite-specific readiness (an
   integration going HEALTHY, a profile syncing, ...) and gets the
   validated id as `$2`. `write_central_config` and `write_spoke_config`
   are overridable the same way — a suite that needs scanners overrides
   them.
7. `verify` — waits on `cluster_ready` for every cluster and writes
   `$STATE_DIR/proof.json`. Each row records the context's cluster name, its
   live identity (the kube-system namespace UID), and its Central cluster
   id; verify requires each Central record's reported systemNamespaceId to
   equal the staged cluster's live UID, and fails if any two clusters share
   a live identity or a Central id, so one real cluster can never count as
   two.

## Future work
- The suite-facing surface (three stages plus the overridable functions
  above) is deliberately wide for its only consumer, the compliance suite.
  When a second suite arrives, revisit whether narrower per-suite hooks are
  needed instead of each suite composing the stages directly.
