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

[kind-ocp](https://github.com/guzalv/kind-ocp) (external, pinned) creates the
N kind clusters and applies the OpenShift layers each needs (config
CRDs + singletons, the `master` node label, upstream OLM, the real
`openshift/api` CRDs, platform objects/SCCs, the SCC-UID admission webhook,
the service-ca operator that mints the serving-cert secrets) — nothing
OpenShift-related is emulated here.
[cloud-provider-kind](https://github.com/kubernetes-sigs/cloud-provider-kind)
gives `Service type=LoadBalancer` a real IP on the shared kind Docker
network, reachable from the runner and from every other cluster's pods (the
cross-cluster path Sensors use — hence no NodePort or port-forward tricks).
roxie (repo-pinned via `scripts/roxie.sh`) deploys Central on cluster 1 and a
SecuredCluster on every cluster, waits for readiness, and wires
endpoints/credentials/init-bundles. This directory
(`setup-multicluster-ci.sh`, `up` | `stage` | `verify`) drives roxie and gates
on every cluster being registered.

kind-ocp is currently a personal repository; moving it under an
org-controlled repository is a precondition for broader use (decision pending
with the maintainer).

## Run it locally

```bash
# Needs docker, kubectl, jq, git, curl (roxie is curl-downloaded), and
# kind-ocp >= v0.3.0 + cloud-provider-kind on PATH.
kind-ocp create --config '' --prefix mc-ci --count 2 --profile full
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

export MAIN_IMAGE_TAG="<tag that exists on quay.io/stackrox-io>"
tests/e2e/kind-multicluster/setup-multicluster-ci.sh up

kind-ocp delete --config '' --prefix mc-ci
```

State (api-endpoint, admin-password, ca.crt, proof.json) lives under
`$WORK/state`, default `/tmp/kind-mc-ci/<prefix>/state`.

- Restart cloud-provider-kind after deleting/recreating the clusters: it
  caches apiserver endpoints and will not serve LoadBalancers for the new
  generation.
- Pass the same `--config`/state-root everywhere: create, delete, and the
  script's fallback below must all resolve the same kind-ocp state root.
- With `KUBECONFIG` unset and kind-ocp on PATH, the script derives the
  kubeconfig concat from kind-ocp's default state root; alternatively set
  `KUBECONFIG` (colon-joined per-cluster kubeconfigs) and
  `MC_CLUSTER_CONTEXTS` — this is what CI does.

## CI

CI uses kind-ocp's own `create`/`delete` GitHub actions
([docs](https://github.com/guzalv/kind-ocp/blob/039ecde118a5dee3979e3f9e4a19e87579543f44/docs/github-actions.md)),
pinned by commit SHA, with the kind-ocp CLI version passed explicitly to
both. Their state root is `$RUNNER_TEMP/kind-ocp`, not kind-ocp's default,
so CI never relies on the fallback above: `kind-ocp-clusters.sh env` turns
the create action's `clusters` output into `KUBECONFIG` and
`MC_CLUSTER_CONTEXTS`, ordered by cluster index (cluster 1 hosts Central),
and `kind-ocp-clusters.sh targets` lists the clusters for diagnostics after
a failure. cloud-provider-kind is a separate, SHA-256-verified workflow
step. The create action runs `actions/setup-go` for its own toolchain,
which changes `go` and `GOTOOLCHAIN` for every later step, so a workflow
that builds Go afterwards must re-select its own toolchain (see
`.github/workflows/e2e-multicluster-compliance-kind.yaml`).

## Adding a suite on top

`setup-multicluster-ci.sh` is both a CLI and a sourceable library (`main`
runs only when executed). Contract:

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
5. Optionally override `cluster_ready <name> <centralId>` after sourcing:
   verify calls it once per cluster with the Central record id already
   validated against the cluster's live kube-system UID, and the default is
   a no-op. `write_central_config` and `write_spoke_config` are overridable
   the same way (a suite that needs scanners overrides them).
6. `verify` — waits on `cluster_ready` for every cluster and writes
   `$STATE_DIR/proof.json` (per cluster: context name, live kube-system UID,
   Central id). Fails if a record's reported systemNamespaceId differs from
   the staged cluster's live UID, or if two clusters share a live identity
   or a Central id — one real cluster can never count as two.
