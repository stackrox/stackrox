//go:build compliance && compliance_multicluster

package tests

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// Prefix of the run-owned namespace: the UUID suffix makes it unique per
	// run, so the cleanups only ever delete a namespace this run created.
	sensorRecoveryNamespacePrefix = "mc-sensor-recovery"

	// roxie deploys exactly one SecuredCluster CR of this name in the
	// stackrox namespace on every secured cluster.
	securedClusterCRName = "stackrox-secured-cluster-services"
	// While this annotation is "true" the operator skips reconciliation of
	// the SecuredCluster CR, so it cannot undo the Sensor scale-down below.
	pauseReconcileAnnotation = "stackrox.io/pause-reconcile"

	sensorDeploymentName = "sensor"
	harmlessImage        = "quay.io/rhacs-eng/qa-multi-arch-busybox:latest"

	// The phase budgets below must stay below the go test timeout of the
	// multicluster-sensor-recovery-tests target plus its cleanup budgets.
	centralReadTimeout       = 30 * time.Second
	mirroredIngestionWait    = 10 * time.Minute
	pauseConfirmedWait       = 2 * time.Minute
	sensorScaleWait          = 2 * time.Minute
	sensorPodsGoneWait       = 3 * time.Minute
	staleUIDRetainedWait     = time.Minute
	outageCanaryIngestWait   = 5 * time.Minute
	sensorRestoreWait        = 5 * time.Minute
	reconciliationWait       = 10 * time.Minute
	siblingCanaryIngestWait  = 5 * time.Minute
	namespaceDeletionTimeout = 2 * time.Minute
)

var securedClusterGVK = schema.GroupVersionKind{
	Group:   "platform.stackrox.io",
	Version: "v1alpha1",
	Kind:    "SecuredCluster",
}

// TestMultiClusterSensorRecovery runs on the opt-in two-kind-ocp fixture of
// tests/e2e/kind-multicluster: one Central on the first cluster and a Sensor
// on both. It pauses the operator's reconciliation on the second cluster,
// stops its Sensor, and replaces a Deployment under the same name during the
// outage. Public Central reads must keep the pre-outage UID and stay blind to
// the replacement while the sibling cluster keeps ingesting. Once the Sensor
// returns, Central must answer an explicit NotFound for the pre-outage UID
// and attribute the replacement to the original cluster ID.
func TestMultiClusterSensorRecovery(t *testing.T) {
	ctx := t.Context()

	inventoryPath := os.Getenv("CLUSTERS_FILE")
	workDir := os.Getenv("WORK")
	require.NotEmpty(t, inventoryPath, "CLUSTERS_FILE must point to the kind-ocp cluster inventory")
	require.NotEmpty(t, workDir, "WORK must point to the shared run directory")
	targets, err := loadMultiClusterTargets(inventoryPath, filepath.Join(workDir, "cluster-ids.json"))
	require.NoError(t, err)

	// The fixture deploys Central on the first target, so cluster B keeps a
	// healthy Sensor throughout and hosts the sibling stream, while cluster A
	// is the remote whose Sensor stops.
	b := targets[0]
	a := targets[1]
	t.Logf("cluster A (Sensor stops): name=%q Central ID=%s kubeconfig=%s context=%q",
		a.name, a.id, a.Kubeconfig, a.Context)
	t.Logf("cluster B (Central host, Sensor stays up): name=%q Central ID=%s kubeconfig=%s context=%q",
		b.name, b.id, b.Kubeconfig, b.Context)

	deploymentsSvc := v1.NewDeploymentServiceClient(centralgrpc.GRPCConnectionToCentral(t))
	aClient := dynamicClientForCluster(t, a)
	bClient := dynamicClientForCluster(t, b)

	// The UUID suffix keeps every workload name unique per run so a re-run
	// against the same fixture cannot match stale Central rows.
	run := uuid.NewV4().String()
	ns := sensorRecoveryNamespacePrefix + "-" + run
	mirrorName := "mirror-" + run
	outageCanaryName := "canary-outage-" + run
	recoveredCanaryName := "canary-recovered-" + run

	var aNS, bNS namespaceOwnership
	aMutations := &clusterMutations{}
	// LIFO: cluster A is restored first, then the run-owned namespaces go.
	t.Cleanup(func() { deleteNamespaceBestEffort(t, aClient, a, ns, &aNS) })
	t.Cleanup(func() { deleteNamespaceBestEffort(t, bClient, b, ns, &bNS) })
	t.Cleanup(func() { restoreClusterABestEffort(t, aClient, a, aMutations) })

	createOwnedNamespace(ctx, t, aClient, a, ns, &aNS)
	createOwnedNamespace(ctx, t, bClient, b, ns, &bNS)

	// The mirrored name+namespace must be visible under each cluster's own
	// verified Central ID before the outage begins.
	preOutageUID := createHarmlessDeployment(ctx, t, aClient, a, mirrorName, ns)
	mirrorUIDB := createHarmlessDeployment(ctx, t, bClient, b, mirrorName, ns)
	require.NotEqual(t, preOutageUID, mirrorUIDB, "the mirrored deployments must not share a Kubernetes UID")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, a, preOutageUID, mirrorName)
		requireCentralDeployment(c, deploymentsSvc, b, mirrorUIDB, mirrorName)
	}, mirroredIngestionWait, 15*time.Second,
		"Central must ingest the mirrored deployment on both clusters under their verified IDs")

	// Outage on cluster A: it must start from a healthy, unpaused Sensor so
	// the cleanups below only ever undo this run's own mutations. With
	// reconciliation paused, scale the Sensor to zero and wait for its pods
	// to disappear, so the connection is surely cut before the workload
	// below changes.
	requireSensorServing(ctx, t, aClient, a)
	requireNotPaused(ctx, t, aClient, a)
	aMutations.pauseAttempted = true
	pauseReconciliation(ctx, t, aClient, a)
	aMutations.scaleDownAttempted = true
	scaleSensor(ctx, t, aClient, a, 0)
	waitForNoSensorPods(ctx, t, aClient, a)

	replacementUID := replaceDeployment(ctx, t, aClient, a, mirrorName, ns)
	require.NotEqual(t, preOutageUID, replacementUID,
		"recreating the Deployment under the same name must change the Kubernetes UID")

	// While A is down, Central must keep the pre-outage UID and must not know
	// the replacement, whose only possible source is A's stopped Sensor.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, a, preOutageUID, mirrorName)
	}, staleUIDRetainedWait, 5*time.Second,
		"Central must keep the pre-outage UID while cluster A is down")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeploymentNotFound(c, deploymentsSvc, a, replacementUID)
	}, staleUIDRetainedWait, 5*time.Second,
		"Central must not know the replacement UID while cluster A is down")

	// The sibling stream must stay fresh during the outage: the canary is
	// ingested before A is restored.
	outageCanaryUID := createHarmlessDeployment(ctx, t, bClient, b, outageCanaryName, ns)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, b, outageCanaryUID, outageCanaryName)
	}, outageCanaryIngestWait, 15*time.Second,
		"Central must ingest the outage canary from cluster B while cluster A is down")

	// Both cluster-A facts, re-checked in one Central state after B's stream
	// has proven fresh and while A is still down: the pre-outage UID stays
	// attributed to A and the replacement stays invisible to Central.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, a, preOutageUID, mirrorName)
		requireCentralDeploymentNotFound(c, deploymentsSvc, a, replacementUID)
	}, staleUIDRetainedWait, 5*time.Second,
		"Central must keep the pre-outage UID and stay blind to the replacement while cluster A is down")

	// Point-in-time proof that A stayed down for the whole outage window.
	pods, err := listSensorPods(ctx, aClient)
	require.NoError(t, err)
	require.Emptyf(t, pods, "cluster %q (%s, context %q) must still have no Sensor pods during the outage",
		a.name, a.id, a.Context)

	require.NoError(t, restoreClusterA(context.Background(), aClient, a, aMutations), "restoring cluster A's Sensor")

	// The recovered Sensor must reconcile Central to one consistent state:
	// the pre-outage UID turns into an explicit NotFound and the replacement
	// appears under A's original cluster ID, both observed in the same poll.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		callCtx, cancel := context.WithTimeout(context.Background(), centralReadTimeout)
		defer cancel()
		if _, err := deploymentsSvc.GetDeployment(callCtx, &v1.ResourceByID{Id: string(preOutageUID)}); err == nil {
			t.Logf("cluster %q (%s, context %q): Central still reports the pre-outage UID %s; waiting for the recovered Sensor to reconcile",
				a.name, a.id, a.Context, preOutageUID)
			require.Failf(c, "pre-outage UID still present",
				"Central still reports deployment %q with the pre-outage Kubernetes UID %s for cluster %q (%s)",
				mirrorName, preOutageUID, a.name, a.id)
		} else {
			require.Equalf(c, codes.NotFound, status.Code(err),
				"Central must answer NotFound for the pre-outage UID %s on cluster %q (%s); got: %v",
				preOutageUID, a.name, a.id, err)
			require.Containsf(c, err.Error(), string(preOutageUID),
				"the NotFound error for the pre-outage UID must name it; cluster %q (%s)", a.name, a.id)
		}
		requireCentralDeployment(c, deploymentsSvc, a, replacementUID, mirrorName)
	}, reconciliationWait, 15*time.Second,
		"Central must forget the pre-outage UID and attribute the replacement UID to cluster A's original ID in the same state")

	// Cluster B's mirrored deployment keeps its original UID in Kubernetes
	// and in Central, and a second fresh canary is ingested after recovery.
	var bMirror appsv1.Deployment
	require.NoError(t, bClient.Get(ctx, ctrlClient.ObjectKey{Namespace: ns, Name: mirrorName}, &bMirror))
	require.Equal(t, mirrorUIDB, bMirror.UID, "cluster B's mirrored deployment must be untouched")
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, b, mirrorUIDB, mirrorName)
	}, staleUIDRetainedWait, 5*time.Second,
		"Central must still report cluster B's mirrored deployment under its verified ID")

	recoveredCanaryUID := createHarmlessDeployment(ctx, t, bClient, b, recoveredCanaryName, ns)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		requireCentralDeployment(c, deploymentsSvc, b, recoveredCanaryUID, recoveredCanaryName)
	}, siblingCanaryIngestWait, 15*time.Second,
		"Central must ingest the post-recovery canary from cluster B")
}

// requireCentralDeployment requires Central to know the deployment with the
// given Kubernetes UID under the target cluster's verified Central ID.
func requireCentralDeployment(t require.TestingT, svc v1.DeploymentServiceClient,
	target multiClusterTarget, uid types.UID, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), centralReadTimeout)
	defer cancel()
	dep, err := svc.GetDeployment(ctx, &v1.ResourceByID{Id: string(uid)})
	require.NoErrorf(t, err, "Central has no deployment %q with Kubernetes UID %s", name, uid)
	require.Equalf(t, target.id, dep.GetClusterId(),
		"deployment %q (Kubernetes UID %s) is attributed to the wrong Central cluster ID; expected cluster %q (context %q)",
		name, uid, target.name, target.Context)
	require.Equalf(t, target.name, dep.GetClusterName(),
		"deployment %q (Kubernetes UID %s) is attributed to the wrong Central cluster name", name, uid)
}

// requireCentralDeploymentNotFound requires Central to answer an explicit
// NotFound for the deployment with the given Kubernetes UID.
func requireCentralDeploymentNotFound(t require.TestingT, svc v1.DeploymentServiceClient,
	target multiClusterTarget, uid types.UID) {
	ctx, cancel := context.WithTimeout(context.Background(), centralReadTimeout)
	defer cancel()
	_, err := svc.GetDeployment(ctx, &v1.ResourceByID{Id: string(uid)})
	if err == nil {
		require.Failf(t, "unexpected deployment",
			"Central still reports a deployment with Kubernetes UID %s for cluster %q (%s)", uid, target.name, target.id)
		return
	}
	require.Equalf(t, codes.NotFound, status.Code(err),
		"Central must answer NotFound for the deployment with Kubernetes UID %s on cluster %q (%s); got: %v",
		uid, target.name, target.id, err)
	require.Containsf(t, err.Error(), string(uid), "the NotFound error must name the requested Kubernetes UID")
}

// namespaceOwnership records whether this run created the namespace, so the
// cleanup never deletes a namespace it does not own.
type namespaceOwnership struct {
	created bool
}

// clusterMutations records which cluster-A changes this run attempted, set
// before each attempt because a failed operation may still have applied.
// The restore cleanup only undoes tracked mutations.
type clusterMutations struct {
	pauseAttempted     bool
	scaleDownAttempted bool
}

// createOwnedNamespace creates the run-owned namespace. A namespace that
// already exists must never be adopted, so AlreadyExists fails the run.
func createOwnedNamespace(ctx context.Context, t *testing.T, client ctrlClient.Client,
	target multiClusterTarget, name string, owned *namespaceOwnership) {
	err := client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	require.NoErrorf(t, err, "creating the run-owned namespace %q on cluster %q (context %q)",
		name, target.name, target.Context)
	owned.created = true
}

// createHarmlessDeployment creates a single-replica Deployment that only
// sleeps, and returns its Kubernetes UID.
func createHarmlessDeployment(ctx context.Context, t *testing.T, client ctrlClient.Client,
	target multiClusterTarget, name, ns string) types.UID {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app": name}},
		Spec: appsv1.DeploymentSpec{
			Replicas: new(int32(1)),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:    name,
						Image:   harmlessImage,
						Command: []string{"sleep", "3600"},
						// kind-ocp emulates the restricted SCC, so the pods must not run as root.
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot: new(bool(true)),
							RunAsUser:    new(int64(65534)),
						},
					}},
				},
			},
		},
	}
	require.NoErrorf(t, client.Create(ctx, dep),
		"creating deployment %s/%s on cluster %q (context %q)", ns, name, target.name, target.Context)
	t.Logf("created deployment %s/%s on cluster %q with Kubernetes UID %s", ns, name, target.name, dep.UID)
	return dep.UID
}

// replaceDeployment deletes the Deployment and recreates it under the same
// name once the old object is gone, which guarantees a fresh Kubernetes UID.
func replaceDeployment(ctx context.Context, t *testing.T, client ctrlClient.Client,
	target multiClusterTarget, name, ns string) types.UID {
	key := ctrlClient.ObjectKey{Namespace: ns, Name: name}
	require.NoErrorf(t, client.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}),
		"deleting deployment %s/%s on cluster %q (context %q)", ns, name, target.name, target.Context)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		err := client.Get(ctx, key, &appsv1.Deployment{})
		require.Truef(c, apierrors.IsNotFound(err),
			"deployment %s/%s is still present on cluster %q: %v", ns, name, target.name, err)
	}, time.Minute, 2*time.Second, "waiting for the old deployment object to disappear")
	return createHarmlessDeployment(ctx, t, client, target, name, ns)
}

func scaleSensor(ctx context.Context, t *testing.T, client ctrlClient.Client, target multiClusterTarget, replicas int32) {
	// Plain Update with EventuallyWithT retrying conflicts: the paused
	// operator does not contend this deployment.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var sensor appsv1.Deployment
		require.NoErrorf(c, client.Get(ctx, ctrlClient.ObjectKey{
			Namespace: stackroxNamespace, Name: sensorDeploymentName}, &sensor),
			"getting the Sensor deployment on cluster %q (context %q)", target.name, target.Context)
		if sensor.Spec.Replicas != nil && *sensor.Spec.Replicas == replicas {
			return
		}
		sensor.Spec.Replicas = new(int32(replicas))
		require.NoError(c, client.Update(ctx, &sensor))
	}, sensorScaleWait, 5*time.Second, "scaling the Sensor deployment to %d on cluster %q", replicas, target.name)
}

func listSensorPods(ctx context.Context, client ctrlClient.Client) ([]corev1.Pod, error) {
	var pods corev1.PodList
	err := client.List(ctx, &pods,
		ctrlClient.InNamespace(stackroxNamespace),
		ctrlClient.MatchingLabels{"app": sensorDeploymentName})
	return pods.Items, err
}

func waitForNoSensorPods(ctx context.Context, t *testing.T, client ctrlClient.Client, target multiClusterTarget) {
	// Waiting for the pods to disappear, not merely for ReadyReplicas==0:
	// a terminating Sensor keeps relaying to Central until it is gone.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		pods, err := listSensorPods(ctx, client)
		require.NoError(c, err)
		require.Emptyf(c, pods, "cluster %q (context %q) still runs Sensor pods", target.name, target.Context)
	}, sensorPodsGoneWait, 5*time.Second, "Sensor pods must disappear on cluster %q after scaling to zero", target.name)
}

// requireSensorServing requires cluster A's Sensor to be serving before the
// outage starts. A dirty fixture fails here instead of being "restored" by
// the cleanups, whose mutation tracking is still untouched at this point.
func requireSensorServing(ctx context.Context, t *testing.T, client ctrlClient.Client, target multiClusterTarget) {
	var sensor appsv1.Deployment
	require.NoErrorf(t, client.Get(ctx, ctrlClient.ObjectKey{
		Namespace: stackroxNamespace, Name: sensorDeploymentName}, &sensor),
		"getting the Sensor deployment on cluster %q (context %q) before the outage", target.name, target.Context)
	require.NotNilf(t, sensor.Spec.Replicas, "the Sensor deployment on cluster %q (context %q) has no replica count",
		target.name, target.Context)
	require.GreaterOrEqualf(t, *sensor.Spec.Replicas, int32(1),
		"cluster %q (context %q) runs a scaled-down Sensor; refusing to start the outage from a dirty fixture",
		target.name, target.Context)
	require.GreaterOrEqualf(t, sensor.Status.AvailableReplicas, int32(1),
		"cluster %q (context %q) has no serving Sensor; refusing to start the outage from a dirty fixture",
		target.name, target.Context)
}

// requireNotPaused requires cluster A's operator reconciliation to be active
// before the outage starts, so the cleanups never remove someone else's
// pause.
func requireNotPaused(ctx context.Context, t *testing.T, client ctrlClient.Client, target multiClusterTarget) {
	_, paused := getSecuredClusterCR(ctx, t, client, target).GetAnnotations()[pauseReconcileAnnotation]
	require.Falsef(t, paused,
		"cluster %q (context %q) is already paused; refusing to start the outage from a dirty fixture",
		target.name, target.Context)
}

func pauseReconciliation(ctx context.Context, t *testing.T, client ctrlClient.Client, target multiClusterTarget) {
	require.NoErrorf(t, setPauseReconcileAnnotation(ctx, client, true),
		"setting the %q annotation on the SecuredCluster CR of cluster %q (context %q)",
		pauseReconcileAnnotation, target.name, target.Context)

	// The operator confirms the pause in the CR status. Without that
	// confirmation the scale-down below could be undone by a reconcile.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		paused := getSecuredClusterCR(ctx, c, client, target)
		conditions, found, err := unstructured.NestedSlice(paused.Object, "status", "conditions")
		require.NoError(c, err)
		require.Truef(c, found, "the SecuredCluster CR of cluster %q has no status conditions yet", target.name)
		for _, raw := range conditions {
			cond, ok := raw.(map[string]any)
			require.True(c, ok)
			if cond["type"] == "Paused" && cond["status"] == "True" {
				return
			}
		}
		require.Failf(c, "the paused condition is not confirmed", "conditions: %v", conditions)
	}, pauseConfirmedWait, 5*time.Second, "cluster %q (context %q) must confirm the paused condition", target.name, target.Context)
}

// setPauseReconcileAnnotation sets or removes the pause annotation, retrying
// on conflicts with the operator's concurrent status updates.
func setPauseReconcileAnnotation(ctx context.Context, client ctrlClient.Client, paused bool) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cr := &unstructured.Unstructured{}
		cr.SetGroupVersionKind(securedClusterGVK)
		cr.SetName(securedClusterCRName)
		cr.SetNamespace(stackroxNamespace)
		if err := client.Get(ctx, ctrlClient.ObjectKeyFromObject(cr), cr); err != nil {
			return err
		}
		annotations := cr.GetAnnotations()
		if annotations == nil {
			annotations = make(map[string]string)
		}
		if paused {
			annotations[pauseReconcileAnnotation] = "true"
		} else {
			delete(annotations, pauseReconcileAnnotation)
		}
		cr.SetAnnotations(annotations)
		return client.Update(ctx, cr)
	})
}

func getSecuredClusterCR(ctx context.Context, t require.TestingT, client ctrlClient.Client,
	target multiClusterTarget) *unstructured.Unstructured {
	cr := &unstructured.Unstructured{}
	cr.SetGroupVersionKind(securedClusterGVK)
	cr.SetName(securedClusterCRName)
	cr.SetNamespace(stackroxNamespace)
	require.NoErrorf(t, client.Get(ctx, ctrlClient.ObjectKeyFromObject(cr), cr),
		"getting the SecuredCluster CR %s/%s on cluster %q (context %q); roxie deploys it under this name",
		stackroxNamespace, securedClusterCRName, target.name, target.Context)
	return cr
}

// restoreClusterA undoes this run's cluster-A mutations: it removes the pause
// annotation and scales the Sensor back up, attempting both rollbacks even
// when one fails, and then waits for the Sensor to serve again. It is a no-op
// for a run that never attempted a mutation, so a pre-existing pause or a
// previously stopped Sensor is never touched.
func restoreClusterA(ctx context.Context, client ctrlClient.Client,
	target multiClusterTarget, mut *clusterMutations) error {
	if !mut.pauseAttempted && !mut.scaleDownAttempted {
		return nil
	}
	var errs []error
	if mut.pauseAttempted {
		if err := setPauseReconcileAnnotation(ctx, client, false); err != nil {
			errs = append(errs, fmt.Errorf("removing the %q annotation: %w", pauseReconcileAnnotation, err))
		}
	}
	if mut.scaleDownAttempted {
		if err := scaleSensorUp(ctx, client, target); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	// Reconciliation of the deployments changed during the outage starts
	// only once the Sensor serves again.
	return waitForSensorServing(ctx, client, target, sensorRestoreWait)
}

// scaleSensorUp restores the Sensor's replica count if this run scaled it
// down, retrying on conflicts with the operator's status updates.
func scaleSensorUp(ctx context.Context, client ctrlClient.Client, target multiClusterTarget) error {
	sensorKey := ctrlClient.ObjectKey{Namespace: stackroxNamespace, Name: sensorDeploymentName}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var sensor appsv1.Deployment
		if err := client.Get(ctx, sensorKey, &sensor); err != nil {
			return err
		}
		if sensor.Spec.Replicas != nil && *sensor.Spec.Replicas != 0 {
			return nil
		}
		sensor.Spec.Replicas = new(int32(1))
		return client.Update(ctx, &sensor)
	}); err != nil {
		return fmt.Errorf("scaling the Sensor deployment back to 1 on cluster %q (context %q): %w",
			target.name, target.Context, err)
	}
	return nil
}

func waitForSensorServing(ctx context.Context, client ctrlClient.Client, target multiClusterTarget, timeout time.Duration) error {
	sensorKey := ctrlClient.ObjectKey{Namespace: stackroxNamespace, Name: sensorDeploymentName}
	deadline := time.Now().Add(timeout)
	for {
		var sensor appsv1.Deployment
		if err := client.Get(ctx, sensorKey, &sensor); err != nil {
			return fmt.Errorf("getting the Sensor deployment on cluster %q (context %q): %w",
				target.name, target.Context, err)
		}
		if sensor.Status.AvailableReplicas >= 1 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the Sensor on cluster %q (context %q) did not become available within %s",
				target.name, target.Context, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func restoreClusterABestEffort(t *testing.T, client ctrlClient.Client,
	target multiClusterTarget, mut *clusterMutations) {
	ctx, cancel := context.WithTimeout(context.Background(), sensorRestoreWait+time.Minute)
	defer cancel()
	if err := restoreClusterA(ctx, client, target, mut); err != nil {
		t.Logf("cleanup: restoring cluster %q (context %q, Central ID %s): %v", target.name, target.Context, target.id, err)
	}
}

func deleteNamespaceBestEffort(t *testing.T, client ctrlClient.Client,
	target multiClusterTarget, name string, owned *namespaceOwnership) {
	if !owned.created {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), namespaceDeletionTimeout)
	defer cancel()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := client.Delete(ctx, ns); err != nil && !apierrors.IsNotFound(err) {
		t.Logf("cleanup: deleting namespace %q on cluster %q (context %q): %v", name, target.name, target.Context, err)
		return
	}
	for {
		err := client.Get(ctx, ctrlClient.ObjectKey{Name: name}, ns)
		if apierrors.IsNotFound(err) {
			return
		}
		select {
		case <-ctx.Done():
			t.Logf("cleanup: namespace %q on cluster %q (context %q) did not disappear in time: %v",
				name, target.name, target.Context, ctx.Err())
			return
		case <-time.After(5 * time.Second):
		}
	}
}
