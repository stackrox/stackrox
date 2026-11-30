# StackRox Operator

Central Services and Secured Cluster Services operator.

## Quickstart

All following commands should be run from this directory (`operator/`).

1. Build and run operator locally. Note that this starts the operator without deploying it as a container in the cluster.  
See [Advanced usage](#advanced-usage) for different ways of running operator.

```bash
make install run
```

2. Create `stackrox` image pull secret in `stackrox` namespace.  
Helm charts use it by default to configure pods. If it does not exist, you'll need to specify `ImagePullSecrets` in custom resources.

```bash
make stackrox-image-pull-secret
```

3. Create Central Custom Resource using ~~the provided sample~~ test sample.    

```bash
kubectl -n stackrox delete persistentvolumeclaims stackrox-db

# TODO: switch back to user-facing samples in `config/samples/platform_v1alpha1_*.yaml`.
kubectl apply -n stackrox -f tests/common/central-cr.yaml
```

4. Once Central services come online, create Secured Cluster using test sample.

```bash
# Get init-bundle secrets document from Central and save as secrets in the cluster
kubectl -n stackrox exec deploy/central -- \
  roxctl central init-bundles generate my-test-bundle --insecure-skip-tls-verify --password letmein --output-secrets - \
  | kubectl -n stackrox apply -f -

# Create Secured Cluster CR
kubectl apply -n stackrox -f tests/common/secured-cluster-cr.yaml
```

4. Check status of the custom resource.

```bash
# For Central
kubectl get -n stackrox centrals.platform.stackrox.io
kubectl get -n stackrox centrals.platform.stackrox.io stackrox-central-services --output=json

# For Secured Cluster
kubectl get -n stackrox securedclusters.platform.stackrox.io
kubectl get -n stackrox securedclusters.platform.stackrox.io stackrox-secured-cluster-services --output=json
```

5. Delete the custom resource.

```bash
# Central
kubectl delete centrals.platform.stackrox.io stackrox-central-services

# Secured Cluster
kubectl delete securedclusters.platform.stackrox.io stackrox-secured-cluster-services
```

## Restoring the Vulnerability Management 1.0 Dashboard entry

StackRox 5.1 hides the deprecated **Vulnerability Management > Dashboard** entry
by default on new installations and upgrades.

To restore it, edit the existing Central custom resource in your installation
namespace. Add the following entry under `spec.customize.envVars` alongside any
existing environment variables. If the variable is already present, update its
value.

```yaml
spec:
  customize:
    envVars:
      - name: ROX_VULN_MGMT_LEGACY_NAV
        value: "true"
```

Save the change and wait for the Operator to reconcile and roll out Central,
then reload the portal. With an account that can already access Vulnerability
Management 1.0, verify that **Vulnerability Management > Dashboard** is visible
and that a saved Vulnerability Management 1.0 URL opens.

To return to the default, remove only the `ROX_VULN_MGMT_LEGACY_NAV` entry
from the Central custom resource. After the Operator rolls out Central, reload
the portal and verify that the entry is hidden and the saved URL still opens.

## Automated testing

This runs unit and integration tests using a minimum k8s control plane (just apiserver and etcd).
Simply run:

```bash
$ make test
```

This runs end-to-end tests. Requires that your kubectl is configured to connect to a k8s cluster.
Simply run:

```bash
$ make test-e2e
```

The end-to-end tests use [kuttl](https://kuttl.dev/) which is a tool for declarative testing of Kubernetes-based systems.
We have a [guide that helps understand `kuttl` output
and learn how to troubleshoot failing end-to-end tests](tests/TROUBLESHOOTING_E2E_TESTS.md).

### Secured Cluster Services

An example can be found in `config/samples/platform_v1alpha1_securedcluster.yaml`.

## List all available commands/targets

To see help on other available `Makefile` targets, run

```bash
$ make help
```

## Advanced usage

### Launch the operator on the (local) cluster

While `make install run` can launch the operator, the operator is running outside the cluster and this approach may not be sufficient to test all aspects of it.

The recommended approach is the following.

1. Build operator image
   ```bash
   $ make docker-build
   ```
2. Make the image available for the cluster, this depends on k8s distribution you use.  
   You don't need to do anything when using KIND.  
   For minikube it could be done like this
   ```bash
   $ docker save stackrox/stackrox-operator:$(make tag) | ssh -o StrictHostKeyChecking=no -i $(minikube ssh-key) docker@$(minikube ip) docker load
   ```
   _Alternatively you can also set `DOCKER_BUILD_LOAD=1` in the make environment in the previous build step. This will load images into the local Docker daemon instead of leaving them just in BuildKit cache._
   
3. Install CRDs and deploy operator resources
   ```bash
   $ make deploy
   ```
4. Validate that the operator's pod has started successfully
   ```bash
   $ kubectl -n stackrox-operator-system describe pods
   ```
   Check logs
   ```bash
   $ kubectl -n stackrox-operator-system logs deploy/rhacs-operator-controller-manager manager -f
   ```
5. Create CRs and have fun testing.
   Make sure you delete the CRs before you undeploy the operator resources.
   Otherwise, you'll need to clean up the operands yourself.
6. When done
   ```bash
   $ make undeploy uninstall
   ```

### Building and using the operator bundle

*Note:* currently creating a bundle is only supported using the RH ACS branding (ROX-11744).
You need to have the following set before running most targets mentioned in this section.
```bash
$ export ROX_PRODUCT_BRANDING=RHACS_BRANDING
```

Also, as of early 2026, upstream OLM does not work on GKE out of the box due to network policy issues
[(Slack thread)](https://kubernetes.slack.com/archives/CAW0GV7A5/p1763021938129309).
Use an OpenShift cluster, which comes with OLM pre-installed.

```bash
# Refresh bundle metadata. Make sure to check the diff and commit it.
$ make bundle
# Make sure that the operator is built and pushed
$ make docker-build docker-push
# Build and push bundle image
$ make bundle-build docker-push-bundle
```

Build and push everything as **one-liner**

```bash
$ make everything
```

Testing bundle with Scorecard

```bash
# Test locally-built bundle files
$ make bundle-test
# Test bundle image; the image must be pushed beforehand.
$ make bundle-test-image
```

#### Launching the operator on the cluster with OLM and the bundle

```bash
# 0. Get the operator-sdk program.
$ make operator-sdk

# 1. Create a namespace for testing bundle.
$ kubectl create ns bundle-test

# 2. Create image pull secrets.
# You can skip this and the next patch step when using cluster from infra.rox.systems.
# If the inner magic does not work, just provide --docker-username and --docker-password with your DockerHub creds.
$ kubectl -n bundle-test create secret docker-registry my-opm-image-pull-secrets \
  --docker-server=https://quay.io/v2/ \
  --docker-email=ignored@email.com \
  $($(command -v docker-credential-osxkeychain || command -v docker-credential-secretservice) get <<<"quay.io" | jq -r '"--docker-username=\(.Username) --docker-password=\(.Secret)"')

# 3. Configure default service account to use these pull secrets.
$ kubectl -n bundle-test patch serviceaccount default -p '{"imagePullSecrets": [{"name": "my-opm-image-pull-secrets"}]}'

# 4. Build and push operator and bundle images.
# Use one-liner above.

# 5. Run bundle.
$ `make which-operator-sdk` run bundle \
  quay.io/rhacs-eng/stackrox-operator-bundle:v$(make --quiet --no-print-directory tag) \
  --pull-secret-name my-opm-image-pull-secrets \
  --service-account default \
  --namespace bundle-test

# 6. Add image pull secrets to operator's ServiceAccount.
# Run it while the previous command executes otherwise it will fail.
# Note that serviceaccount might not exist for a few moments.
# Rerun this command until it succeeds.
# We hope that in OpenShift world things will be different and we will not have to do this.
$ kubectl -n bundle-test patch serviceaccount rhacs-operator-controller-manager -p '{"imagePullSecrets": [{"name": "my-opm-image-pull-secrets"}]}'
# You may need to bounce operator pods after this if they can't pull images for a while.
$ kubectl -n bundle-test delete pod -l app=rhacs-operator

# 7. The above operator-sdk run bundle command should complete successfully.
# If it does not, watch pod statuses and check pod logs.
$ kubectl -n bundle-test get pods
# ... and dive deep from there into the ones that are not healthy.
```

Once done, cleanup with

```bash
kubectl -n bundle-test delete clusterserviceversions.operators.coreos.com -l operators.coreos.com/rhacs-operator.bundle-test

kubectl -n bundle-test delete subscriptions.operators.coreos.com -l operators.coreos.com/rhacs-operator.bundle-test

kubectl -n bundle-test delete catalogsources.operators.coreos.com rhacs-operator-catalog
```

Also, you can tear everything down with

```bash
$ kubectl delete ns bundle-test
```

## Architecture

For a description of the operator's internal architecture, reconciliation pipeline, and package layout,
see [ARCHITECTURE.md](./ARCHITECTURE.md).

## Extending the StackRox Custom Resource Definitions

Instructions and best practices on how to extend the StackRox CRDs is contained in the separate file
[EXTENDING_CRDS.md](./EXTENDING_CRDS.md).

## Installing operator via OLM

These instructions are for deploying a version of the operator that has been pushed to the `rhacs-eng` Quay organization.
See above for instructions on how to deploy an OLM bundle and index that was built locally.

Note: as of early 2026, upstream OLM does not work on GKE out of the box due to network policy issues
[(Slack thread)](https://kubernetes.slack.com/archives/CAW0GV7A5/p1763021938129309).
Use an OpenShift cluster, which comes with OLM pre-installed.

### Prerequisites

#### Required Binaries

The `kubectl-kuttl` binary is required for the following make targets to work.
There is a make target to install it:

```bash
make kuttl
```

This make target will add the executable to your `$GOPATH`.
If that is not on your `$PATH`, then you can install kuttl from its [release page](https://github.com/kudobuilder/kuttl/releases).

#### Pull Secret

If you are deploying on an OpenShift cluster created with [StackRox Infra](https://infra.rox.systems/), you can skip this section.
Necessary pull secret is already included cluster-wide.

You'll also need a Quay pull secret configured in `~/.docker/config.json`.
This can be retrieved on quay.io by:

* Clicking on your profile in the top right corner
* Choosing **Account Settings**
* Under the **Docker CLI Password** section, click the **Generate Encrypted Password** link.
* Enter your password and click **Verify**
* Choose **Docker Configuration**
* Either save the file to `~/.docker/config.json` or merge the quay config into your already-existing `config.json`.

#### Clean Repo

If `git describe --dirty` shows a `-dirty` suffix, you'll need to clean up your repo until git considers it "clean".
Otherwise, the make targets below will add `-dirty` to the image tag, and it likely won't be found.

#### Images

Push your changes to a GitHub PR (draft is OK) to let CI build and push images for you.

### OLM Version Selection (OLMv0 vs OLMv1)

On OpenShift, the operator e2e tests automatically detect which OLM version to use based on the cluster version:

- **OCP >= 4.20.1**: Uses OLMv1 (ClusterExtension API)
- **OCP < 4.20.1**: Uses OLMv0 (Subscription/CSV API)

Non-OpenShift clusters do not use OLM at all — the tests deploy the operator from its Helm chart
(`deploy-previous-via-chart`), so the OLM targets below do not apply there.

**Note on OLMv1 CRD safety:** OLMv1 provides CRD upgrade safety preflight checks, but these tests
set `enforcement: None` (see `hack/clusterextension.envsubst.yaml`) because CI jumps across many
versions. CRD compatibility is verified separately by `.github/workflows/check-crd-compatibility.yaml`.

#### Available Makefile Targets

The following targets are available for testing with OLM:

**OLMv0 targets:**
- `deploy-via-olmv0` - Deploy current version via OLMv0
- `deploy-previous-via-olmv0` - Deploy previous version via OLMv0 (for upgrade tests)
- `upgrade-via-olmv0` - Upgrade operator via OLMv0

**OLMv1 targets:**
- `deploy-via-olmv1` - Deploy current version via OLMv1
- `deploy-previous-via-olmv1` - Deploy previous version via OLMv1 (for upgrade tests)
- `upgrade-via-olmv1` - Upgrade operator via OLMv1

**Backwards-compatible targets:**
- `deploy-via-olm`, `deploy-previous-via-olm`, `upgrade-via-olm` - Point to OLMv0 versions for backwards compatibility

**Auto-selecting targets (used by CI):**
- Upgrade is handled by `operator/hack/upgrade-autoselect.sh` which selects the appropriate OLM version

#### Testing OLMv1 Locally

To test OLMv1 installation on an OpenShift cluster >= 4.20.1:

```bash
# Deploy current version via OLMv1
ROX_PRODUCT_BRANDING=RHACS_BRANDING make deploy-via-olmv1 TEST_NAMESPACE=test-olmv1

# Or, to exercise an upgrade: deploy the previous version first, then upgrade
ROX_PRODUCT_BRANDING=RHACS_BRANDING make deploy-previous-via-olmv1 TEST_NAMESPACE=test-olmv1
ROX_PRODUCT_BRANDING=RHACS_BRANDING make upgrade-via-olmv1 TEST_NAMESPACE=test-olmv1
```

**Known Limitations:**
- Test environment variables (`NO_PROXY`, `ROX_ADMISSION_CONTROLLER_CONFIG`) are injected via post-install deployment patch as a workaround until OLMv1 supports `ClusterExtension.spec.config.deploymentConfig.env` (tracked in OCPSTRAT-2311).

### Deploy

Now the latest version (based off of `make tag`) can be installed like so:

```bash
# TODO(ROX-11744): drop branding here once operator is available via OLM from quay.io/stackrox-io

ROX_PRODUCT_BRANDING=RHACS_BRANDING make deploy-via-olm
```

This installs the operator into the `stackrox-operator-system` namespace.
This can be overridden with a `TEST_NAMESPACE` argument.
The version can be overridden with a `VERSION` argument.

For example:

```bash
ROX_PRODUCT_BRANDING=RHACS_BRANDING make deploy-via-olm TEST_NAMESPACE=my-favorite-namespace VERSION=4.5.0-123-g12deadbeef
```

### Removal

You can blow everything away with:

```bash
$ kubectl delete ns stackrox-operator-system

# Optionally remove CRDs
$ make uninstall
```

The above targets use `kuttl` internally, so if something goes wrong you may find
[this guide](tests/TROUBLESHOOTING_E2E_TESTS.md) useful.

## Install the operator using Helm chart

1. Generate a chart using `./hack/generate-chart.sh {opensource|development_build|rhacs}`
2. Install the operator using for example: `helm install --create-namespace --namespace stackrox-operator-system stackrox-operator ./dist/chart`
