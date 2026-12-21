# Multi-cluster e2e framework on kind-ocp

Prow provisions only a single OpenShift cluster per job, so multi-cluster
scenarios — cross-cluster fan-out, N independent integrations, per-cluster
attribution — have nowhere to run as automated tests. This framework stands up
StackRox Central plus N secured clusters on OCP-like kind clusters, and
verifies that every secured cluster is registered in Central and bound to its
live identity. It is suite-agnostic: suites source
`setup-multicluster-ci.sh` and compose their own setup and assertions around
its stages (see [Adding a suite on top](#adding-a-suite-on-top)).

## Division of labor

[kind-ocp](https://github.com/stackrox/kind-ocp) (pinned) creates the
N kind clusters and applies the OpenShift layers each needs (config
CRDs + singletons, the `master` node label, upstream OLM, the real
`openshift/api` CRDs, platform objects/SCCs, the SCC-UID admission webhook,
the service-ca operator that mints the serving-cert secrets) — nothing
OpenShift-related is emulated here. In CI its own composite actions
(`stackrox/kind-ocp/.github/actions/create` and `delete`) create, verify, and
tear down the clusters.
[cloud-provider-kind](https://github.com/kubernetes-sigs/cloud-provider-kind)
gives `Service type=LoadBalancer` a real IP on the shared kind Docker
network, reachable from the runner and from every other cluster's pods (the
cross-cluster path Sensors use — hence no NodePort or port-forward tricks).
roxie (repo-pinned via `scripts/roxie.sh`) deploys Central on cluster 1 and a
SecuredCluster on every cluster, waits for readiness, and wires
endpoints/credentials/init-bundles. This directory
(`setup-multicluster-ci.sh`, `up` | `stage` | `verify`) drives roxie and gates
on every cluster being registered.

## Run it locally

```bash
# Needs docker, kubectl, jq, envsubst, git, curl (roxie is curl-downloaded),
# and kind-ocp >= v0.3.0 + cloud-provider-kind on PATH.
kind-ocp create --config '' --prefix mc-ci --count 2 --profile full
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

export MAIN_IMAGE_TAG="<tag that exists on quay.io/stackrox-io>"
tests/e2e/kind-multicluster/setup-multicluster-ci.sh up
# or: make -C tests/e2e/kind-multicluster up

kind-ocp delete --config '' --prefix mc-ci
# or: make -C tests/e2e/kind-multicluster clean   # drops the state dir only
```

State (api-endpoint, admin-password, ca.crt, proof.json) lives under
`$WORK/state`, default `/tmp/kind-mc-ci/<prefix>/state`.

- Restart cloud-provider-kind after deleting/recreating the clusters: it
  caches apiserver endpoints and will not serve LoadBalancers for the new
  generation.
- With `KUBECONFIG` unset and kind-ocp on PATH, the script derives the
  kubeconfig concat itself — but its fallback passes `--config ''` and no
  `--state-root`, so it resolves only kind-ocp's default state root: it
  matches the plain `kind-ocp create --config ''` above. With any other
  state root, a config file, or no kind-ocp on PATH, set `KUBECONFIG`
  (colon-joined per-cluster kubeconfigs) and `MC_CLUSTER_CONTEXTS` — this
  is what CI does.

## Adding a suite on top

`setup-multicluster-ci.sh` is both a CLI and a sourceable library (`main`
runs only when executed). It stays the sourcing entry for suites; the
implementation lives beside it — `lib.sh` (contexts, kubeconfig staging,
live-cluster identity), `deploy.sh` (the roxie deploys, rendering the
`yaml/` envsubst templates), `verify.sh` (the readiness gate and
proof.json), a `Makefile` wrapping the CLI for local runs, and the mocked
bats suite `../bats/kind_multicluster_framework.bats` (`make test`).

Env, set before sourcing (defaults in parentheses): `MC_CLUSTER_CONTEXTS`
(derived `kind-<prefix>-<1..N>`; first = Central cluster; each entry must be
a distinct live cluster), `MC_CLUSTER_PREFIX` (`mc-ci`), `MC_CLUSTER_COUNT`
(`2`), `KUBECONFIG` (unset + kind-ocp on PATH ⇒ built from kind-ocp's
default state root), `MAIN_IMAGE_TAG` (required: roxie derives every image
from it; must exist on quay.io/stackrox-io), `MC_IMAGE_REGISTRY`
(`quay.io/stackrox-io`, public: no credentials needed to pull or verify),
`ROXIE` (`scripts/roxie.sh`), `ROX_ADMIN_PASSWORD` (roxie generates one if
unset), `WORK` (`${TMPDIR:-/tmp}/kind-mc-ci/<prefix>`), `TIMEOUT_RESULTS`
(`600`s per-cluster verify budget). Tools: kubectl, jq, envsubst, roxie;
kind-ocp and cloud-provider-kind are needed only outside, to create the
clusters.

Contract:

1. Set the suite's env — at least `MC_CLUSTER_PREFIX`,
   `MC_CLUSTER_CONTEXTS`, `MAIN_IMAGE_TAG` — **before** sourcing: sourcing
   applies `set -euo pipefail` and the `MC_*` defaults.
2. `source tests/e2e/kind-multicluster/setup-multicluster-ci.sh`, then run
   `stage` (prechecks; one minified kubeconfig per cluster under
   `$WORK/kc/<name>`).
3. Insert the suite's own setup between `stage` and `deploy`, each phase in
   a subshell with `KUBECONFIG="$WORK/kc/$name"` pointing at exactly one
   cluster.
4. `deploy` — Central on the first cluster, SecuredCluster on every cluster.
   Central deploys with Scanner V4 enabled, fed by the frozen ci-minimal
   vulnerability bundle (stackrox PR #23544): Central fetches it from
   definitions.stackrox.io — only Central needs that egress, since it serves
   the matcher over its own scannerdefinitions endpoint, which release
   builds' HTTP allowlist cannot block — and imports it in ~1s instead of
   the ~29-minute full feed. A Ready matcher means a serving store. The
   bundle is fixture-grade data pinned by content hash: most images report
   near-zero CVEs, and images whose detected OS distribution the bundle
   lacks carry `OS_CVES_UNAVAILABLE`; suites needing realistic CVE data
   override `write_central_config` and drop the version pin. If the bundle
   disappears upstream, `verify`'s scanning gate fails the run loudly
   (the matcher never goes Ready) instead of leaving a scanless deploy. The
   template also restates scanner scaling and memory: roxie's ci profile
   pins one replica per component, autoscaling off, and CPU requests, but
   no memory requests, and the chart defaults (indexer 3x1500m/0.5Gi,
   matcher 2x500m/1.5Gi) are production-sized; at roxie's tiny numbers
   (indexer/matcher 300Mi, db 400Mi) Scanner V4 co-schedules beside Central
   on one kind node.
5. Optionally override `cluster_ready <name> <centralId>` after sourcing:
   verify calls it once per cluster with the Central record id already
   validated against the cluster's live kube-system UID, and the default is
   a no-op. `write_central_config` and `write_secured_cluster_config` are
   overridable the same way (the default already carries a serving Scanner
   V4; a suite that needs the full vulnerability feed or no scanner
   overrides `write_central_config`). `verify_scanning` is the last gate:
   verify calls it after every cluster passed `cluster_ready`. The default
   waits (bounded by `TIMEOUT_RESULTS`) for the Central cluster's
   scanner-v4 indexer and matcher deployments to be Available at the
   current rollout — with `SCANNER_V4_MATCHER_READINESS=vulnerability`
   that means the store is loaded — then runs one uncached probe scan
   through Central and requires Scanner V4 attribution, failing with
   diagnostics otherwise. The probe scans an image Central has never seen
   (`MC_SCAN_PROBE_IMAGE`, default docker.io/library/busybox:latest), so it
   needs indexer egress to that image's registry. A suite that deploys no
   scanner overrides `verify_scanning` (or just the `scan_probe` hook inside
   it) to return 0.
6. `verify` — waits on `cluster_ready` for every cluster and writes
   `$STATE_DIR/proof.json` (per cluster: context name, live kube-system UID,
   Central id). Fails if a record's reported systemNamespaceId differs from
   the staged cluster's live UID, or if two clusters share a live identity
   or a Central id — one real cluster can never count as two.
