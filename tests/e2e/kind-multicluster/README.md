# Multi-cluster e2e framework on kind-ocp

Prow provides one OpenShift cluster per job. For tests that need several
clusters, [kind-ocp](https://github.com/stackrox/kind-ocp) provisions kind
clusters with OpenShift components. In CI, its pinned `create` and `delete`
actions manage the cluster lifecycle.

[cloud-provider-kind](https://github.com/kubernetes-sigs/cloud-provider-kind)
assigns Central's LoadBalancer an IP on the shared kind Docker network.
The runner and Sensors in every cluster must be able to reach that IP.

## Run it locally

Install Docker, kubectl, jq, envsubst, git, curl, Bats, kind-ocp >= v0.3.0 and
cloud-provider-kind on `PATH`. The repository's `scripts/roxie.sh` downloads
the pinned roxie version with curl.

```bash
kind-ocp create --config '' --prefix mc-ci --count 2 --profile full
setsid nohup cloud-provider-kind > /tmp/cloud-provider-kind.log 2>&1 < /dev/null &

export MAIN_IMAGE_TAG="<tag that exists on quay.io/stackrox-io>"
tests/e2e/kind-multicluster/setup-multicluster-ci.sh up
# or: make -C tests/e2e/kind-multicluster up

kind-ocp delete --config '' --prefix mc-ci
make -C tests/e2e/kind-multicluster clean  # removes local state only
```

Restart cloud-provider-kind after recreating clusters. Its cached API server
endpoints prevent it from serving LoadBalancers for the new clusters.

## Configuration

- `MC_CLUSTER_PREFIX` defaults to `mc-ci` and `MC_CLUSTER_COUNT` to `2`.
  `MC_CLUSTER_CONTEXTS` defaults to `kind-<prefix>-1` through
  `kind-<prefix>-<count>`. Supply one space-separated context per distinct cluster.
- If `KUBECONFIG` is unset, the framework runs `kind-ocp kubeconfig` with
  `--config ''` and the default state root. For CI, a custom config or state
  root, or no kind-ocp on `PATH`, set both `KUBECONFIG` (colon-separated
  kubeconfig paths) and `MC_CLUSTER_CONTEXTS` explicitly.
- `MAIN_IMAGE_TAG` is required for all roxie images. `MC_IMAGE_REGISTRY`
  defaults to `quay.io/stackrox-io`, which permits anonymous pulls and verification.
- `ROXIE` defaults to `scripts/roxie.sh`. If `ROX_ADMIN_PASSWORD` is unset,
  roxie generates a password.
- `WORK` defaults to `${TMPDIR:-/tmp}/kind-mc-ci/<prefix>`. Protect
  `$WORK/state`: it contains `api-endpoint`, `admin-password`, `ca.crt`,
   `roxie.envrc`, `proof.json` and `report.xml`. `make clean` removes only framework files
  for the configured prefix and contexts from default workspaces created
  by the framework. It leaves directories intact. Existing unclaimed
  workspaces and custom `WORK` still work for normal stages. Inspect and
  clean those directories manually. For automatic cleanup, use a physical
  `TMPDIR` path.
- `TIMEOUT_RESULTS` defaults to 600 seconds for each cluster's verification
  and separately for the scanning gate.
- `MC_VERIFY_REPORT_DIR` sets the directory for the JUnit report. It defaults
  to `$WORK/state`.

## Adding a suite on top

Set the environment before you `source tests/e2e/kind-multicluster/setup-multicluster-ci.sh`.
Sourcing applies defaults, `set -euo pipefail` and `umask 077`. Define any
hook overrides afterward. The CLI's `up` command runs these stages in order:

1. `stage` (`lib.sh`) checks prerequisites and writes a minified kubeconfig
   for each reachable cluster to `$WORK/kc/<name>` (context without `kind-`).
   Insert suite setup here, in a subshell per cluster with
   `export KUBECONFIG="$WORK/kc/$name"`.
2. `deploy` (`deploy.sh`) uses roxie to deploy Central on the first cluster
   and a SecuredCluster on every cluster, including the first. Roxie waits
   for readiness and configures endpoints, credentials and init bundles.
   Override `write_central_config` or `write_secured_cluster_config` to
   customize the rendered `yaml/` templates.
3. `verify` (`verify.bats`) matches each Central record's `systemNamespaceId`
   to the live `kube-system` UID before calling `cluster_ready <name> <centralId>`.
   Override this no-op hook for suite-specific checks. Duplicate UIDs or
   Central IDs fail verification. `$WORK/state/proof.json` records each
   cluster's name, UID, Central ID, readiness and error. Bats writes `report.xml`
   in the report directory. It runs `verify_scanning` only if all clusters
   pass readiness. Export any suite-specific variables or helper functions used
   by verification hooks so Bats can access them.

Run `make test` in this directory for the mocked tests in
`../bats/kind_multicluster_framework.bats`.

## Scanner V4

Central scans images reported by Sensors. Only Central needs egress to
`definitions.stackrox.io`. It serves the matcher through its own
`scannerdefinitions` endpoint, outside the release build's HTTP allowlist
restrictions.

The content-pinned `ci-minimal` bundle (stackrox PR #23544) imports in about
one second instead of 29 minutes for the full feed. Most images report few
or no CVEs. Missing OS distributions produce `OS_CVES_UNAVAILABLE`.
For realistic CVE data, remove the version pin in `write_central_config`.

`verify_scanning` waits for both the indexer and matcher rollouts to finish
with all desired replicas available before running the scan probe.
`SCANNER_V4_MATCHER_READINESS=vulnerability` requires a loaded
store, so a missing bundle fails the gate. `scan_probe` then requires a scan
through Central with both indexer and matcher attribution. Failures trigger
diagnostics. Choose an `MC_SCAN_PROBE_IMAGE` (default
`docker.io/library/busybox:latest`) that Central has never seen to avoid a
cached index. The indexer needs egress to its registry.

A suite that deploys no scanner overrides `verify_scanning` to return 0.
Overriding `scan_probe` alone does not skip the rollout checks.

### Sizing

The chart defaults target production: three indexers at 1500m/0.5Gi each
and two matchers at 500m/1.5Gi each. Roxie's `ci` profile sets one replica
per component, disables autoscaling and sets CPU but not memory requests.
The Central template pins that scaling and requests 300Mi each for the
indexer and matcher and 400Mi for the database. This lets Scanner V4 share
one kind node with Central.
