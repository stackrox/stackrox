//go:build test_e2e_scan_staleness

package tests

// End-to-end validation of ROX-36267: a scan cached before a
// vulnerability-definitions change must not be served by subsequent
// non-forced scans.
//
// The definitions timestamp the enricher compares against is derived from
// the modification times of the bundles inside the vulnerability dump (not
// the import time), so this test serves its own dump to the matcher with
// controlled mtimes:
//
//   - a dump-server pod downloads the public dev dump, keeps only the
//     alpine bundle (small, imports in seconds) and serves it as a zip with
//     an entry mtime the test controls (UTC-based — the matcher compares
//     UTC);
//   - the matcher is pointed at that server (development builds only:
//     release builds deny non-Central URLs) and restricted to the alpine
//     bundle;
//   - phase 1 imports the dump with an old mtime, scans, and asserts the
//     cached scan is reused by a force=false scan;
//   - phase 2 re-serves the same dump with a newer mtime, waits for the
//     matcher to import it, and asserts a force=false scan is re-executed
//     (new scan time, fresh components) and then cached again.
//
// This test is destructive to the scanner-v4 database (it wipes it) and to
// the cluster's definitions state (alpine-only afterwards), so it must run
// in a dedicated lane — see the scan-staleness-tests Makefile target.

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/namespaces"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsV1 "k8s.io/api/apps/v1"
	coreV1 "k8s.io/api/core/v1"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/util/retry"
)

const (
	scanStalenessNS          = "scan-staleness-test"
	scanStalenessServerPod   = "dump-server"
	scanStalenessServerSvc   = "dump-server"
	scanStalenessServerPort  = 8000
	scanStalenessDumpURL     = "https://definitions.stackrox.io/v4/vulnerability-bundles/dev/vulnerabilities.zip"
	scanStalenessTestImage   = "docker.io/library/nginx:1.25-alpine"
	scanStalenessMatcherName = "scanner-v4-matcher"
	scanStalenessIndexerName = "scanner-v4-indexer"
	scanStalenessDBName      = "scanner-v4-db"
	scanStalenessPVCName     = "scanner-v4-db"
)

// craftDumpPy runs inside the dump-server pod. It downloads the dev dump,
// keeps only the alpine bundle, and writes /srv/bundles.zip with the given
// zip entry mtime (unix seconds, interpreted as UTC via gmtime).
const craftDumpPy = `
import io, sys, time, urllib.request, zipfile
mtime = int(sys.argv[1])
url = %q
dump = None
for attempt in range(5):
    try:
        dump = urllib.request.urlopen(url).read()
        break
    except Exception as e:
        print('download attempt', attempt, 'failed:', e, file=sys.stderr)
        time.sleep(5)
if dump is None:
    sys.exit('downloading dump failed')
src = zipfile.ZipFile(io.BytesIO(dump))
data = src.read('bundles/alpine.json.zst')
out = zipfile.ZipFile('/srv/bundles.zip', 'w', zipfile.ZIP_STORED)
info = zipfile.ZipInfo('bundles/alpine.json.zst', time.gmtime(mtime)[:6])
out.writestr(info, data)
out.close()
print('wrote /srv/bundles.zip with mtime', mtime)
`

func TestImageScanStaleness(t *testing.T) {
	ctx := context.Background()

	k8s := createK8sClientWithConfig(t, getConfig(t))

	if _, err := k8s.AppsV1().Deployments(namespaces.StackRox).Get(ctx, scanStalenessMatcherName, metaV1.GetOptions{}); err != nil {
		t.Skipf("no %s deployment; Scanner V4 required for this test: %v", scanStalenessMatcherName, err)
	}

	conn := centralgrpc.GRPCConnectionToCentral(t)
	imageSvc := v1.NewImageServiceClient(conn)
	healthSvc := v1.NewIntegrationHealthServiceClient(conn)

	cleanup := setupScanStaleness(t, ctx, k8s)
	defer cleanup()

	// Phase 1: the matcher imported the placeholder dump (year 2000 mtime)
	// during setup; that is the old-definitions state. Scan, verify reuse.
	defs1 := waitDefsTimestamp(t, ctx, healthSvc, "")
	t.Logf("phase 1: defs timestamp %s", defs1)

	scan1 := scanImage(t, ctx, imageSvc, true)
	require.NotEmpty(t, scan1.GetScan().GetComponents(), "forced scan must produce components")
	t.Logf("phase 1: scan time %s", scan1.GetScan().GetScanTime())

	scan1b := scanImage(t, ctx, imageSvc, false)
	assert.Equal(t, scan1.GetScan().GetScanTime().AsTime(), scan1b.GetScan().GetScanTime().AsTime(),
		"a scan that is current w.r.t. the definitions must be reused by a force=false scan")

	// Phase 2: re-serve the same dump with a mtime a few seconds after the
	// cached scan, let the matcher import it, and verify a force=false scan
	// is refreshed. Zip timestamps use the DOS date format, which has
	// two-second granularity and rounds down: +3s is the smallest offset
	// guaranteed strictly newer than the scan regardless of where in the
	// two-second window the scan time landed; dating it further ahead would
	// make the refreshed scan itself compare as stale.
	serveDump(t, ctx, k8s, scan1.GetScan().GetScanTime().AsTime().Unix()+3)
	rolloutRestart(t, ctx, k8s, scanStalenessMatcherName)
	waitMatcherReady(t, ctx, k8s)
	defs2 := waitDefsTimestamp(t, ctx, healthSvc, defs1.Format(time.RFC3339Nano))
	t.Logf("phase 2: defs timestamp %s (was %s)", defs2, defs1)
	require.True(t, defs2.After(scan1.GetScan().GetScanTime().AsTime()),
		"defs timestamp must advance past the cached scan before the invalidation is asserted")

	// The assertion: a non-forced scan must NOT serve the cached scan.
	// The enricher caches the definitions timestamp briefly (1 minute) and
	// fails open while the matcher restarts, so the refresh converges
	// within a short window rather than on the first request.
	var scan2 *storage.Image
	require.Eventually(t, func() bool {
		scan2 = scanImage(t, ctx, imageSvc, false)
		return scan2.GetScan().GetScanTime().AsTime().After(scan1.GetScan().GetScanTime().AsTime())
	}, 3*time.Minute, 15*time.Second,
		"ROX-36267: after the vulnerability definitions advance, force=false scans must re-scan instead of serving the cached scan")
	t.Logf("phase 2: scan time %s", scan2.GetScan().GetScanTime())
	assert.NotEmpty(t, scan2.GetScan().GetComponents(), "refreshed scan must have components")

	// And the refreshed scan is itself cached again.
	scan2b := scanImage(t, ctx, imageSvc, false)
	assert.Equal(t, scan2.GetScan().GetScanTime().AsTime(), scan2b.GetScan().GetScanTime().AsTime(),
		"the refreshed scan must be reused by subsequent force=false scans")
}

// setupScanStaleness starts the dump-server pod, points the matcher at it,
// and resets the scanner DB to a known (alpine-only) state. It returns a
// cleanup function.
func setupScanStaleness(t *testing.T, ctx context.Context, k8s kubernetes.Interface) func() {
	t.Helper()

	_ = k8s.CoreV1().Namespaces().Delete(ctx, scanStalenessNS, metaV1.DeleteOptions{})
	// Namespace deletion is asynchronous; wait it out so a leftover from a
	// previous run cannot race the Create below.
	require.Eventually(t, func() bool {
		_, err := k8s.CoreV1().Namespaces().Get(ctx, scanStalenessNS, metaV1.GetOptions{})
		return apiErrors.IsNotFound(err)
	}, 2*time.Minute, 2*time.Second, "leftover namespace %s never terminated", scanStalenessNS)
	_, err := k8s.CoreV1().Namespaces().Create(ctx, &coreV1.Namespace{
		ObjectMeta: metaV1.ObjectMeta{Name: scanStalenessNS},
	}, metaV1.CreateOptions{})
	require.NoError(t, err)

	// The initial mtime (2000-01-01) is a placeholder; serveDump replaces
	// it before the matcher first fetches. A craft failure must not take
	// down the server.
	script := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(craftDumpPy, scanStalenessDumpURL)))
	cmd := fmt.Sprintf("mkdir -p /srv && echo %s | base64 -d | python3 - 946684800 && cd /srv && exec python3 -m http.server %d",
		script, scanStalenessServerPort)
	_, err = k8s.CoreV1().Pods(scanStalenessNS).Create(ctx, &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{Name: scanStalenessServerPod, Labels: map[string]string{"app": scanStalenessServerPod}},
		Spec: coreV1.PodSpec{
			Containers: []coreV1.Container{{
				Name:    "server",
				Image:   "python:3.11-alpine",
				Command: []string{"sh", "-c", cmd},
				Ports:   []coreV1.ContainerPort{{ContainerPort: int32(scanStalenessServerPort)}},
			}},
		},
	}, metaV1.CreateOptions{})
	require.NoError(t, err)

	_, err = k8s.CoreV1().Services(scanStalenessNS).Create(ctx, &coreV1.Service{
		ObjectMeta: metaV1.ObjectMeta{Name: scanStalenessServerSvc},
		Spec: coreV1.ServiceSpec{
			Selector: map[string]string{"app": scanStalenessServerPod},
			Ports: []coreV1.ServicePort{{
				Port:       int32(scanStalenessServerPort),
				TargetPort: intstr.FromInt32(scanStalenessServerPort),
			}},
		},
	}, metaV1.CreateOptions{})
	require.NoError(t, err)

	waitPodReady(t, ctx, k8s, scanStalenessNS, scanStalenessServerPod)

	// The cluster is typically operator-managed (roxie deploys via the
	// operator): pause reconciliation so the operator neither races nor
	// reverts the deployment changes below.
	pauseReconciliation(t, ctx, k8s, true)

	// Point the matcher at the test dump server and restrict imports to the
	// alpine bundle so the import completes in seconds.
	setMatcherEnv(t, ctx, k8s, map[string]string{
		"SCANNER_V4_MATCHER_VULNERABILITIES_URL": fmt.Sprintf("http://%s.%s.svc:%d/bundles.zip",
			scanStalenessServerSvc, scanStalenessNS, scanStalenessServerPort),
		"SCANNER_V4_MATCHER_VULN_BUNDLE_ALLOWLIST": "alpine",
	})

	// Wipe the scanner DB so the cluster starts from a known (alpine-only)
	// definitions state. The PVC is not recreated by the deployment, so its
	// spec is captured first.
	pvc, err := k8s.CoreV1().PersistentVolumeClaims(namespaces.StackRox).Get(ctx, scanStalenessPVCName, metaV1.GetOptions{})
	if err != nil {
		t.Skipf("no %s PVC to manage: %v", scanStalenessPVCName, err)
	}
	pvcSpec := pvc.Spec

	scaleDeployment(t, ctx, k8s, namespaces.StackRox, scanStalenessMatcherName, 0)
	scaleDeployment(t, ctx, k8s, namespaces.StackRox, scanStalenessDBName, 0)
	// The db pod's init container can hang for minutes on termination when
	// scaled down mid-initialization; force-delete so the PVC (protected
	// while any pod uses it) can be removed promptly.
	forceDeletePods(t, ctx, k8s, namespaces.StackRox, scanStalenessDBName)
	waitDeploymentScaled(t, ctx, k8s, namespaces.StackRox, scanStalenessMatcherName, scanStalenessDBName)
	_ = k8s.CoreV1().PersistentVolumeClaims(namespaces.StackRox).Delete(ctx, scanStalenessPVCName, metaV1.DeleteOptions{})
	waitPVCDeleted(t, ctx, k8s, scanStalenessPVCName)

	newPVC := &coreV1.PersistentVolumeClaim{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      scanStalenessPVCName,
			Namespace: namespaces.StackRox,
			Labels:    map[string]string{"target.pvc.stackrox.io": scanStalenessPVCName},
		},
		Spec: coreV1.PersistentVolumeClaimSpec{
			AccessModes: pvcSpec.AccessModes,
			Resources:   pvcSpec.Resources,
		},
	}
	if sc := pvcSpec.StorageClassName; sc != nil {
		newPVC.Spec.StorageClassName = sc
	}
	_, err = k8s.CoreV1().PersistentVolumeClaims(namespaces.StackRox).Create(ctx, newPVC, metaV1.CreateOptions{})
	require.NoError(t, err)
	scaleDeployment(t, ctx, k8s, namespaces.StackRox, scanStalenessDBName, 1)
	scaleDeployment(t, ctx, k8s, namespaces.StackRox, scanStalenessMatcherName, 1)
	waitMatcherReady(t, ctx, k8s)
	// The indexer initializes its schema at startup; against a freshly
	// recreated database it must be restarted or scans fail with an
	// internal database error.
	rolloutRestart(t, ctx, k8s, scanStalenessIndexerName)
	waitDeploymentReady(t, ctx, k8s, namespaces.StackRox, scanStalenessIndexerName)

	return func() {
		pauseReconciliation(t, ctx, k8s, false)
		_ = k8s.CoreV1().Namespaces().Delete(ctx, scanStalenessNS, metaV1.DeleteOptions{})
		// Restore the matcher's definitions source. The DB still contains
		// alpine-only definitions; the regular update cycle re-imports
		// everything from Central.
		setMatcherEnv(t, ctx, k8s, map[string]string{
			"SCANNER_V4_MATCHER_VULNERABILITIES_URL":   "",
			"SCANNER_V4_MATCHER_VULN_BUNDLE_ALLOWLIST": "",
		})
		rolloutRestart(t, ctx, k8s, scanStalenessMatcherName)
	}
}

// serveDump regenerates the served zip inside the dump-server pod with the
// given zip entry mtime (unix seconds, UTC).
func serveDump(t *testing.T, ctx context.Context, k8s kubernetes.Interface, mtime int64) {
	t.Helper()
	cmd := []string{"python3", "-c", fmt.Sprintf(craftDumpPy, scanStalenessDumpURL), fmt.Sprintf("%d", mtime)}
	output, err := podExec(ctx, t, getConfig(t), k8s, scanStalenessNS, scanStalenessServerPod, cmd)
	require.NoError(t, err, "regenerating dump: %s", output)
	t.Logf("dump server: %s", strings.TrimSpace(output))
}

// podExec executes a command in a pod and returns its combined output.
func podExec(ctx context.Context, t *testing.T, restCfg *rest.Config, k8s kubernetes.Interface, namespace, name string, cmd []string) (string, error) {
	t.Helper()
	req := k8s.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(namespace).
		Name(name).
		SubResource("exec")
	req.VersionedParams(&coreV1.PodExecOptions{
		Command: cmd,
		Stdout:  true,
		Stderr:  true,
	}, scheme.ParameterCodec)

	exec, err := remotecommand.NewSPDYExecutor(restCfg, "POST", req.URL())
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdout: &buf,
		Stderr: &buf,
	})
	return buf.String(), err
}

func scanImage(t *testing.T, ctx context.Context, svc v1.ImageServiceClient, force bool) *storage.Image {
	t.Helper()
	var lastErr error
	var img *storage.Image
	require.Eventually(t, func() bool {
		var err error
		img, err = svc.ScanImage(ctx, &v1.ScanImageRequest{ImageName: scanStalenessTestImage, Force: force})
		if err != nil {
			lastErr = err
			return false
		}
		return img.GetScan().GetScanTime() != nil
	}, 5*time.Minute, 10*time.Second, "scanning image (force=%t): %v", force, lastErr)
	return img
}

// waitDefsTimestamp polls the definitions timestamp until it differs from
// the given previous value (which may be empty for the first observation).
func waitDefsTimestamp(t *testing.T, ctx context.Context, svc v1.IntegrationHealthServiceClient, previous string) time.Time {
	t.Helper()
	var ts time.Time
	require.Eventually(t, func() bool {
		info, err := svc.GetVulnDefinitionsInfo(ctx, &v1.VulnDefinitionsInfoRequest{Component: v1.VulnDefinitionsInfoRequest_SCANNER_V4})
		if err != nil || info.GetLastUpdatedTimestamp() == nil {
			return false
		}
		if info.GetLastUpdatedTimestamp().AsTime().IsZero() {
			return false
		}
		if previous != "" && info.GetLastUpdatedTimestamp().AsTime().Format(time.RFC3339Nano) == previous {
			return false
		}
		ts = info.GetLastUpdatedTimestamp().AsTime()
		return true
	}, 10*time.Minute, 10*time.Second, "waiting for definitions timestamp to change from %q", previous)
	return ts
}

// updateDeployment applies fn to the deployment, retrying on resource
// conflicts (the deployment controller updates status concurrently).
func updateDeployment(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace, name string, fn func(*appsV1.Deployment)) {
	t.Helper()
	require.NoError(t, retry.OnError(retry.DefaultBackoff, apiErrors.IsConflict, func() error {
		dep, err := k8s.AppsV1().Deployments(namespace).Get(ctx, name, metaV1.GetOptions{})
		if err != nil {
			return err
		}
		fn(dep)
		_, err = k8s.AppsV1().Deployments(namespace).Update(ctx, dep, metaV1.UpdateOptions{})
		return err
	}))
}

func setMatcherEnv(t *testing.T, ctx context.Context, k8s kubernetes.Interface, env map[string]string) {
	t.Helper()
	updateDeployment(t, ctx, k8s, namespaces.StackRox, scanStalenessMatcherName, func(dep *appsV1.Deployment) {
		container := &dep.Spec.Template.Spec.Containers[0]
		for key, value := range env {
			if value == "" {
				kept := container.Env[:0]
				for _, e := range container.Env {
					if e.Name != key {
						kept = append(kept, e)
					}
				}
				container.Env = kept
				continue
			}
			found := false
			for i, e := range container.Env {
				if e.Name == key {
					container.Env[i].Value = value
					found = true
					break
				}
			}
			if !found {
				container.Env = append(container.Env, coreV1.EnvVar{Name: key, Value: value})
			}
		}
	})
}

func rolloutRestart(t *testing.T, ctx context.Context, k8s kubernetes.Interface, name string) {
	t.Helper()
	updateDeployment(t, ctx, k8s, namespaces.StackRox, name, func(dep *appsV1.Deployment) {
		if dep.Spec.Template.Annotations == nil {
			dep.Spec.Template.Annotations = map[string]string{}
		}
		dep.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().Format(time.RFC3339)
	})
}

func scaleDeployment(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace, name string, replicas int32) {
	t.Helper()
	updateDeployment(t, ctx, k8s, namespace, name, func(dep *appsV1.Deployment) {
		*dep.Spec.Replicas = replicas
	})
}

func waitDeploymentScaled(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace string, names ...string) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, name := range names {
			dep, err := k8s.AppsV1().Deployments(namespace).Get(ctx, name, metaV1.GetOptions{})
			if err != nil {
				return false
			}
			if dep.Status.UpdatedReplicas != *dep.Spec.Replicas || dep.Status.Replicas != *dep.Spec.Replicas {
				return false
			}
		}
		return true
	}, 5*time.Minute, 5*time.Second, "deployments %v never scaled", names)
}

func waitMatcherReady(t *testing.T, ctx context.Context, k8s kubernetes.Interface) {
	t.Helper()
	waitDeploymentReady(t, ctx, k8s, namespaces.StackRox, scanStalenessMatcherName)
}

func waitDeploymentReady(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		dep, err := k8s.AppsV1().Deployments(namespace).Get(ctx, name, metaV1.GetOptions{})
		if err != nil {
			return false
		}
		return dep.Status.ReadyReplicas == *dep.Spec.Replicas && *dep.Spec.Replicas > 0
	}, 10*time.Minute, 5*time.Second, "deployment %s/%s never became ready", namespace, name)
}

func waitPodReady(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		pod, err := k8s.CoreV1().Pods(namespace).Get(ctx, name, metaV1.GetOptions{})
		if err != nil {
			return false
		}
		for _, c := range pod.Status.ContainerStatuses {
			if !c.Ready {
				return false
			}
		}
		return len(pod.Status.ContainerStatuses) > 0
	}, 5*time.Minute, 5*time.Second, "pod %s/%s never became ready", namespace, name)
}

func waitPVCDeleted(t *testing.T, ctx context.Context, k8s kubernetes.Interface, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := k8s.CoreV1().PersistentVolumeClaims(namespaces.StackRox).Get(ctx, name, metaV1.GetOptions{})
		return apiErrors.IsNotFound(err)
	}, 5*time.Minute, 5*time.Second, "PVC %s never deleted", name)
}

// pauseReconciliation toggles the operator's pause-reconcile annotation on
// the Central custom resource so direct deployment patches are not raced or
// reverted. It is a no-op when no Central resource exists (helm-managed
// clusters).
func pauseReconciliation(t *testing.T, ctx context.Context, k8s kubernetes.Interface, pause bool) {
	t.Helper()

	dyn, err := dynamic.NewForConfig(getConfig(t))
	require.NoError(t, err)
	gvr := schema.GroupVersionResource{
		Group:    "platform.stackrox.io",
		Version:  "v1alpha1",
		Resource: "centrals",
	}
	centrals, err := dyn.Resource(gvr).Namespace(namespaces.StackRox).List(ctx, metaV1.ListOptions{})
	require.NoError(t, err)
	if len(centrals.Items) == 0 {
		return
	}
	cr := &centrals.Items[0]
	annotations := cr.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	if pause {
		annotations["stackrox.io/pause-reconcile"] = "true"
	} else {
		delete(annotations, "stackrox.io/pause-reconcile")
	}
	cr.SetAnnotations(annotations)
	_, err = dyn.Resource(gvr).Namespace(namespaces.StackRox).Update(ctx, cr, metaV1.UpdateOptions{})
	require.NoError(t, err)
}

// forceDeletePods deletes with zero grace period all pods of the given
// deployment (by its app label).
func forceDeletePods(t *testing.T, ctx context.Context, k8s kubernetes.Interface, namespace, deployment string) {
	t.Helper()
	pods, err := k8s.CoreV1().Pods(namespace).List(ctx, metaV1.ListOptions{LabelSelector: "app=" + deployment})
	require.NoError(t, err)
	for _, pod := range pods.Items {
		err := k8s.CoreV1().Pods(namespace).Delete(ctx, pod.Name, metaV1.DeleteOptions{GracePeriodSeconds: new(int64)})
		require.NoError(t, err, "force-deleting pod %s", pod.Name)
	}
}
