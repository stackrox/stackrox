# Two-cluster compliance test on kind-ocp

This opt-in test deploys Central on the first cluster and a Sensor and Compliance Operator on both clusters.
Bats matches each live `kube-system` UID to its Central registration and separately checks that Scanner V4 serves an image scan.
The Go test waits until both integrations are healthy and offer `ocp4-cis`. It then creates **one** scan configuration for both clusters.
It checks that each cluster used the requested profile, finished the scan, and reported its own result UIDs and statuses to Central.

The Central configuration sets the Scanner V4 CPU requests to 10m each. The default requests left Sensor pending on the four-vCPU runner.
The matcher uses the small `ci-minimal` vulnerability bundle. The pinned Compliance Operator catalog still references mutable operator and content images.

The same fixture also runs an **admission** suite (`suite=admission`): setup skips the Compliance Operator and provisions no scanner, both
SecuredCluster CRs enable admission enforcement explicitly and configure the validating webhooks fail-closed, and Bats checks that both
`policyeval.stackrox.io` validating webhooks intercept Deployment creates for the test namespaces behind ready admission-control endpoints.
Fail-closed matters for attribution: an unavailable webhook rejects creates instead of silently allowing them, so an accepted create still
proves the webhook was up and the policy out of scope. The Go test then creates one ephemeral annotation policy scoped to the first cluster's
Central ID, submits identical Deployments to both clusters, and requires a policy-specific rejection on the scoped cluster plus a persisted
Deployment on the other. It verifies the ATTEMPTED alert attribution and the ingested Deployment UID in Central, watches a bounded exclusivity
window for late wrong-cluster alerts, flips the scope to the second cluster, and repeats with fresh workload names. Server-side dry-run probes
prove policy convergence on both clusters without persisting workloads or raising alerts.

## Run locally

Use an already provisioned, exclusive Docker daemon on your Linux host. `cloud-provider-kind` watches all kind clusters on the selected daemon.
Install kind, [kind-ocp v0.5.3](https://github.com/stackrox/kind-ocp/releases/tag/v0.5.3), cloud-provider-kind v0.12.0, kubectl, jq, Bats, and the repository's Go test tools. Run from the repository root.

Start a dedicated shell with `bash` and use it for setup, inspection, and deletion.
Set the socket path below, or replace the assignment with the commented command for an existing named context that points to the dedicated local socket.
All three tools use the Docker CLI. Use `DOCKER_HOST` to select the socket without changing your active context.
This recipe does not cover remote daemons or Podman. StackRox's `CONTAINER_ENGINE=podman` convention does not change the Docker provider used by kind-ocp v0.5.3.

```bash
unset DOCKER_CONTEXT
DOCKER_HOST=unix:///run/docker-compliance/docker.sock
# DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}' -- compliance-e2e)" || exit 1
if [[ $DOCKER_HOST != unix:///* || ! -S ${DOCKER_HOST#unix://} ]]; then
  printf 'Expected a local Docker socket, got: %s\n' "$DOCKER_HOST" >&2
  exit 1
fi
export DOCKER_HOST KIND_EXPERIMENTAL_PROVIDER=docker
docker info --format 'Docker daemon: {{.Name}} ({{.ID}})' || exit 1
```

Confirm that the reported daemon is the dedicated one, then run the suite:

```bash
export MAIN_IMAGE_TAG="..."  # Published StackRox image tag from quay.io/stackrox-io
WORK="$(mktemp -d)"
export WORK CLUSTERS_FILE="$WORK/clusters.json"
echo "Suite workspace: $WORK"
suite=tests/e2e/kind-compliance

(
  set -euo pipefail
  kind-ocp create --config "$suite/kind-ocp-config.yaml" --prefix co-ci --count 2
  kind-ocp verify --config "$suite/kind-ocp-config.yaml" --prefix co-ci
  kind-ocp list --config '' --prefix co-ci -o json |
    jq -e 'select(length == 2) | map({key: .name, value: {kubeconfig, context}}) | from_entries' > "$CLUSTERS_FILE"
  cloud-provider-kind --gateway-channel disabled > "$WORK/load-balancer.log" 2>&1 &
  provider_pid=$!
  trap 'kill "$provider_pid" 2>/dev/null || true; wait "$provider_pid" || true' EXIT

  "$suite/setup-multicluster-compliance-ci.sh" admission
  bats --print-output-on-failure --report-formatter junit --output "$WORK" \
    --filter-tags admission "$suite/verify.bats"
  source "$WORK/roxie.envrc"
  export ROX_USERNAME=admin
  export PATH="$(go env GOPATH)/bin:$PATH"
  make -C tests admission-multicluster-tests
)
```

For the compliance suite, call the setup script without an argument, filter Bats by `--filter-tags compliance`, and run
`make -C tests compliance-v2-multicluster-tests` instead.

The block stops its provider on exit. Keep the clusters and private workspace if you want to inspect them or repeat the run.
When finished, delete the clusters from the same shell. If you opened a new shell, repeat the selection above with the **same socket** before deleting.
Then discard the workspace, which contains Central credentials.

```bash
env -u DOCKER_CONTEXT DOCKER_HOST="${DOCKER_HOST:?Select the same Docker socket used for setup}" \
  kind-ocp delete --config '' --prefix co-ci
```

## CI

Add the `e2e-multicluster-compliance-kind` label and push to the PR branch. Adding the label alone does not start the workflow.
The job publishes the Bats and Go JUnit reports and collects per-cluster diagnostics. Jira reporting for Bats and Go failures runs in dry-run mode unless the PR has the `ci-test-junit-processing` label.

The admission suite is selected independently of that label, without any new PR label: run the workflow directly with

```bash
branch=mc-admission                # branch that contains the suite
tag="$(make --quiet --no-print-directory tag)"  # or any published quay.io/stackrox-io tag, e.g. 4.12.x-350-gc76d76b0fb
gh workflow run e2e-multicluster-compliance-kind --ref "$branch" -f tag="$tag" -f suite=admission
gh run watch                       # then pick the run just triggered
```

The `suite` input must exist in the workflow definition of the dispatched ref, so the branch needs this change landed; the local recipe above works from the checkout alone.
Both modes share the `multicluster-compliance-kind` job; the `suite` input picks the setup path, the Bats tag filter, the Go make target, and the waited-for images (admission waits for no scanner images).
