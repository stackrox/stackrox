# Asymmetric Sensor recovery on two kind-ocp clusters

This opt-in case runs on the same two-kind-ocp/one-Central fixture as the
[compliance suite](../kind-compliance/README.md), but as the lean fixture: it installs no Compliance Operator and
runs Central without Scanner V4 (`LEAN_FIXTURE=true`). It stops the Sensor on the second cluster
with the operator's reconciliation paused, replaces a Deployment under the same name during the
outage, and verifies through public Central reads that:

- both mirrored Deployments were ingested under their own verified cluster IDs first,
- Central keeps the pre-outage UID and never learns the replacement while the Sensor is down,
- the sibling cluster's stream stays fresh (a canary created during the outage is ingested before the recovery),
- after the Sensor returns, Central answers an explicit NotFound for the pre-outage UID and
  attributes the replacement UID to the original cluster ID,
- the sibling's mirrored Deployment keeps its UID in Kubernetes and Central, and a second
  fresh canary is ingested after the recovery.

The Bats step reuses the compliance suite's `verify-helpers.bash` to match each live
`kube-system` UID to its Central registration, writes the verified IDs to
`$WORK/cluster-ids.json`, and confirms that the lean fixture really deployed no scanner.
The Go case loads the verified IDs and refuses to run against unverified IDs.
The lean fixture keeps the compliance suite's tuned Central resource settings but sets
`central.spec.scannerV4.scannerComponent: Disabled`, so no scanner pods or images are involved.

## Run locally

Use an already provisioned, exclusive Docker daemon on your Linux host. Follow the
[compliance suite's preamble](../kind-compliance/README.md#run-locally) to select and confirm the dedicated
Docker socket before anything else; never point the load-balancer provider at a shared
daemon or touch existing clusters on it. The recipe below uses the `sr-ci` prefix so it
cannot collide with an existing `co-ci` fixture on the same daemon.

```bash
unset DOCKER_CONTEXT
DOCKER_HOST=unix:///run/docker-compliance/docker.sock   # adjust to your dedicated socket
if [[ $DOCKER_HOST != unix:///* || ! -S ${DOCKER_HOST#unix://} ]]; then
  printf 'Expected a local Docker socket, got: %s\n' "$DOCKER_HOST" >&2
  exit 1
fi
export DOCKER_HOST KIND_EXPERIMENTAL_PROVIDER=docker
docker info --format 'Docker daemon: {{.Name}} ({{.ID}})' || exit 1

export MAIN_IMAGE_TAG="..."  # Published StackRox image tag from quay.io/stackrox-io
WORK="$(mktemp -d)"
export WORK CLUSTERS_FILE="$WORK/clusters.json"
echo "Suite workspace: $WORK"
suite=tests/e2e/kind-multicluster

(
  set -euo pipefail
  kind-ocp create --config "$suite/../kind-compliance/kind-ocp-config.yaml" --prefix sr-ci --count 2
  kind-ocp verify --config "$suite/../kind-compliance/kind-ocp-config.yaml" --prefix sr-ci
  kind-ocp list --config '' --prefix sr-ci -o json |
    jq -e 'select(length == 2) | map({key: .name, value: {kubeconfig, context}}) | from_entries' > "$CLUSTERS_FILE"
  cloud-provider-kind --gateway-channel disabled > "$WORK/load-balancer.log" 2>&1 &
  provider_pid=$!
  trap 'kill "$provider_pid" 2>/dev/null || true; wait "$provider_pid" || true' EXIT

  LEAN_FIXTURE=true "$suite/../kind-compliance/setup-multicluster-compliance-ci.sh"
  bats --print-output-on-failure --report-formatter junit --output "$WORK" "$suite/verify.bats"
  source "$WORK/roxie.envrc"
  export ROX_USERNAME=admin
  export PATH="$(go env GOPATH)/bin:$PATH"
  make -C tests multicluster-sensor-recovery-tests
)
```

The block stops its provider on exit. Keep the clusters and private workspace if you want
to inspect them or repeat the run. When finished, delete the clusters from the same shell
(or repeat the socket selection first), then discard the workspace, which contains Central
credentials:

```bash
env -u DOCKER_CONTEXT DOCKER_HOST="${DOCKER_HOST:?Select the same Docker socket used for setup}" \
  kind-ocp delete --config '' --prefix sr-ci
```

## CI

Add the `e2e-multicluster-sensor-recovery-kind` label and push to the PR branch. Adding the
label alone does not start the workflow. The job reuses the compliance suite's reusable
workflow with `case: sensor-recovery`, which binds the lean fixture (no Compliance Operator,
no Central Scanner V4, no scanner image waits), this suite's Bats file, and the
`multicluster-sensor-recovery-tests` Go target.
It publishes the Bats and Go JUnit reports and collects per-cluster diagnostics. Jira
reporting for Bats and Go failures runs in dry-run mode unless the PR has the
`ci-test-junit-processing` label.
