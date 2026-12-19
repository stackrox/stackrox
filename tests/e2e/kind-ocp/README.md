# E2E on kind-ocp

The kind-ocp E2E workflow runs the GitHub Actions suites and the Prow OpenShift
flavors of QA, non-Groovy, UI, operator, VM-scanning, scanner-install, and
compliance suites. Each suite gets its own kind-ocp cluster with an explicit
empty layer profile. It does not install OpenShift API or operator layers.

The cluster setup adds a `cloud-provider-kind` process for LoadBalancer
services. kind's built-in `standard` StorageClass provides persistent volumes.
These do not add kind-ocp layers.

Kubernetes-oriented suites keep their Kubernetes test mode. The OpenShift
flavors retain OpenShift test behavior but use kind's containerd-compatible
image prefetcher.

The run starts when `ci-kind-ocp-e2e` is added to an internal pull request. A
new commit requires adding the label again, so each secret-backed run follows
approval of that revision. A maintainer can also start it manually with a
StackRox image tag. Suites that require OCP APIs or operators will fail on the
no-layer cluster. That reports unsupported assumptions. It does not imply
that the cluster should be extended to support them.
