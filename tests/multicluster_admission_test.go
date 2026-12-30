//go:build compliance && admission_multicluster

package tests

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/booleanpolicy/fieldnames"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

const (
	mcAdmissionProbeImage = "quay.io/prometheus/busybox:latest"

	mcAdmissionAnnotationKey = "admission.multicluster.e2e.stackrox.io/test"

	mcAdmissionWebhookDenial = `admission webhook "policyeval.stackrox.io" denied the request`

	mcAdmissionNamespacePrefix = "mc-admission-"
)

// TestAdmissionMulticlusterDeploymentCreate proves that each secured cluster's
// policy-evaluation webhook enforces the same Central policy. The policy
// matches only a test annotation, so no scan data is needed. Phase 1 scopes the
// policy to the first cluster: that cluster must reject a Deployment create
// while the second cluster accepts the identical Deployment. Phase 2 flips the
// scope and repeats with fresh workload names, reversing the decisions. Each
// phase requires an attempted alert attributed to the rejecting cluster and
// ingestion of the accepted Deployment under the accepting cluster's ID.
func TestAdmissionMulticlusterDeploymentCreate(t *testing.T) {
	ctx := t.Context()

	inventoryPath := os.Getenv("CLUSTERS_FILE")
	workDir := os.Getenv("WORK")
	require.NotEmpty(t, inventoryPath, "CLUSTERS_FILE must point to the cluster inventory")
	require.NotEmpty(t, workDir, "WORK must point to the shared run directory")
	targets, err := loadMultiClusterTargets(inventoryPath, filepath.Join(workDir, "cluster-ids.json"))
	require.NoError(t, err)
	a, b := targets[0], targets[1]
	t.Logf("admission target A: name=%q id=%q context=%q kubeconfig=%q", a.name, a.id, a.Context, a.Kubeconfig)
	t.Logf("admission target B: name=%q id=%q context=%q kubeconfig=%q", b.name, b.id, b.Context, b.Kubeconfig)

	conn := centralgrpc.GRPCConnectionToCentral(t)
	svc := mcAdmissionClients{
		policySvc: v1.NewPolicyServiceClient(conn),
		alertSvc:  v1.NewAlertServiceClient(conn),
		deploySvc: v1.NewDeploymentServiceClient(conn),
		clients: map[string]*kubernetes.Clientset{
			a.id: k8sClientForCluster(t, a),
			b.id: k8sClientForCluster(t, b),
		},
	}

	suffix := uuid.NewV4().String()
	namespace := mcAdmissionNamespacePrefix + suffix
	policyName := "mc-admission-" + suffix
	annotationValue := suffix
	for _, target := range targets {
		mcAdmissionCreateNamespace(ctx, t, svc.clients[target.id], namespace)
	}

	policy := mcAdmissionPolicy(policyName, a.id, annotationValue)
	created, err := svc.policySvc.PostPolicy(ctx, &v1.PostPolicyRequest{Policy: policy})
	require.NoErrorf(t, err, "creating policy %s", policyName)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = svc.policySvc.DeletePolicy(cleanupCtx, &v1.ResourceByID{Id: created.GetId()})
	})

	t.Run("phase 1 rejects on A and ingests the identical Deployment on B", func(t *testing.T) {
		runAdmissionPhase(t, ctx, mcAdmissionPhase{
			enforcing: a,
			allowing:  b,
			workload:  "mc-admission-w1-" + suffix,
			probe:     "mc-admission-probe1-" + suffix,
		}, svc, namespace, policyName, annotationValue, mcAdmissionTargetsSummary(a, b))
	})

	updated := created.CloneVT()
	updated.Scope = []*storage.Scope{{Cluster: b.id}}
	_, err = svc.policySvc.PutPolicy(ctx, updated)
	require.NoErrorf(t, err, "flipping policy %s scope to cluster %s (%s)", policyName, b.name, b.id)

	t.Run("phase 2 rejects on B and ingests the identical Deployment on A", func(t *testing.T) {
		runAdmissionPhase(t, ctx, mcAdmissionPhase{
			enforcing: b,
			allowing:  a,
			workload:  "mc-admission-w2-" + suffix,
			probe:     "mc-admission-probe2-" + suffix,
		}, svc, namespace, policyName, annotationValue, mcAdmissionTargetsSummary(a, b))
	})
}

type mcAdmissionClients struct {
	policySvc v1.PolicyServiceClient
	alertSvc  v1.AlertServiceClient
	deploySvc v1.DeploymentServiceClient
	clients   map[string]*kubernetes.Clientset
}

type mcAdmissionPhase struct {
	enforcing multiClusterTarget
	allowing  multiClusterTarget
	workload  string
	probe     string
}

func runAdmissionPhase(t *testing.T, ctx context.Context, phase mcAdmissionPhase, svc mcAdmissionClients,
	namespace, policyName, annotationValue, targetsSummary string) {
	t.Helper()

	requireAdmissionConverged(ctx, t, svc, phase, namespace, policyName, annotationValue, targetsSummary)

	_, enforceErr := mcAdmissionCreate(ctx, svc.clients[phase.enforcing.id], namespace, phase.workload, annotationValue)
	require.Emptyf(t, policySpecificDenialProblems(enforceErr, policyName),
		"cluster %s (%s) did not reject Deployment %s with a policy-specific denial (%s)",
		phase.enforcing.name, phase.enforcing.id, phase.workload, targetsSummary)

	_, getErr := svc.clients[phase.enforcing.id].AppsV1().Deployments(namespace).Get(ctx, phase.workload, metav1.GetOptions{})
	require.Truef(t, apierrors.IsNotFound(getErr),
		"rejected Deployment %s must not persist on cluster %s (%s) (%s)",
		phase.workload, phase.enforcing.name, phase.enforcing.id, targetsSummary)

	created, err := mcAdmissionCreate(ctx, svc.clients[phase.allowing.id], namespace, phase.workload, annotationValue)
	require.NoErrorf(t, err, "cluster %s (%s) must accept Deployment %s, which is outside the policy scope (%s)",
		phase.allowing.name, phase.allowing.id, phase.workload, targetsSummary)
	allowedUID := string(created.GetUID())

	requireAttemptedCreateAlert(ctx, t, svc.alertSvc, attemptedAlertExpectation{
		policy:    policyName,
		workload:  phase.workload,
		namespace: namespace,
		clusterID: phase.enforcing.id,
	}, targetsSummary)

	requireIngestedDeployment(ctx, t, svc.deploySvc, phase.workload, namespace, phase.allowing.id, allowedUID, targetsSummary)

	// The rejection proves nothing was persisted on the enforcing cluster, so
	// Central must not ingest the workload under that cluster either. Checked
	// after the ingestion wait, which bounds the settle time.
	requireNoIngestedDeployment(ctx, t, svc.deploySvc, phase.workload, phase.enforcing.id, targetsSummary)
}

// requireAdmissionConverged dry-run creates the probe Deployment on both
// clusters until the enforcing cluster denies with this policy and the other
// cluster allows. The webhook declares sideEffects NoneOnDryRun and admission
// control suppresses attempted alerts for dry-run requests, so the probe
// proves convergence without persisting workloads or polluting the phase
// alerts. A denial on the enforcing cluster that does not reference this
// policy, or a denial on the other cluster by a different policy, fails
// immediately with that evidence; a stale denial of the scoped-out cluster is
// retried until Central pushes the flipped settings.
func requireAdmissionConverged(ctx context.Context, t *testing.T, svc mcAdmissionClients, phase mcAdmissionPhase,
	namespace, policyName, annotationValue, targetsSummary string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		enforceErr := mcAdmissionDryRunCreate(ctx, svc.clients[phase.enforcing.id], namespace, phase.probe, annotationValue)
		if enforceErr == nil {
			time.Sleep(5 * time.Second)
			continue
		}
		require.Emptyf(t, policySpecificDenialProblems(enforceErr, policyName),
			"cluster %s (%s) denied the dry-run probe without referencing policy %s (%s)",
			phase.enforcing.name, phase.enforcing.id, policyName, targetsSummary)

		otherErr := mcAdmissionDryRunCreate(ctx, svc.clients[phase.allowing.id], namespace, phase.probe, annotationValue)
		if otherErr == nil {
			t.Logf("policy %s converged: dry-run probe denied on %s (%s) and allowed on %s (%s)",
				policyName, phase.enforcing.name, phase.enforcing.id, phase.allowing.name, phase.allowing.id)
			return
		}
		// Anything other than a stale denial by this policy is a hard failure.
		require.Emptyf(t, policySpecificDenialProblems(otherErr, policyName),
			"cluster %s (%s), outside the policy scope, denied the dry-run probe without referencing policy %s (%s)",
			phase.allowing.name, phase.allowing.id, policyName, targetsSummary)
		t.Logf("cluster %s (%s) still enforces the previous policy scope; waiting for the update to converge",
			phase.allowing.name, phase.allowing.id)
		time.Sleep(5 * time.Second)
	}
	require.Failf(t, "policy convergence not reached",
		"cluster %s (%s) did not enforce policy %s within 3m (%s)",
		phase.enforcing.name, phase.enforcing.id, policyName, targetsSummary)
}

func mcAdmissionCreateNamespace(ctx context.Context, t *testing.T, client *kubernetes.Clientset, name string) {
	t.Helper()
	_, err := client.CoreV1().Namespaces().Create(ctx,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	require.NoErrorf(t, err, "creating namespace %s", name)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.CoreV1().Namespaces().Delete(cleanupCtx, name, metav1.DeleteOptions{})
	})
}

// mcAdmissionPolicy builds the ephemeral policy: it matches only a Deployment
// annotation and rejects Deployment creates, so evaluation never needs image
// data and the two clusters can be scoped independently through Scope.Cluster
// (a Central cluster ID, not a name).
func mcAdmissionPolicy(name, clusterID, annotationValue string) *storage.Policy {
	return &storage.Policy{
		Name:            name,
		Description:     "Ephemeral multi-cluster admission e2e policy",
		Rationale:       "Proves that each secured cluster enforces the same Central policy",
		Categories:      []string{"Test"},
		Severity:        storage.Severity_LOW_SEVERITY,
		PolicyVersion:   "1.1",
		LifecycleStages: []storage.LifecycleStage{storage.LifecycleStage_DEPLOY},
		EnforcementActions: []storage.EnforcementAction{
			storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT,
			// Sensor forwards a deploy-time policy to admission control only
			// when it carries a deploy distribution action
			// (isEnforcedDeployTimePolicy), so the create rejection needs one.
			// The node constraint is preferred over scale-to-zero because it
			// never changes replicas, and Sensor enforces deploy actions only
			// on deployment creates, so flipping the scope cannot touch the
			// other phase's allowed Deployment; the create denial itself keeps
			// the FAIL_DEPLOYMENT_CREATE action.
			storage.EnforcementAction_UNSATISFIABLE_NODE_CONSTRAINT_ENFORCEMENT,
		},
		Scope: []*storage.Scope{{Cluster: clusterID}},
		PolicySections: []*storage.PolicySection{{
			SectionName: "mc-admission-e2e",
			PolicyGroups: []*storage.PolicyGroup{{
				FieldName: fieldnames.DisallowedAnnotation,
				Values: []*storage.PolicyValue{
					{Value: mcAdmissionAnnotationKey + "=" + annotationValue},
				},
			}},
		}},
	}
}

func mcAdmissionDeployment(namespace, name, annotationValue string) *appsv1.Deployment {
	labels := map[string]string{"app": name}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Annotations: map[string]string{mcAdmissionAnnotationKey: annotationValue},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To[int32](1),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:    "server",
						Image:   mcAdmissionProbeImage,
						Command: []string{"sh", "-c", "sleep 3600"},
					}},
				},
			},
		},
	}
}

func mcAdmissionCreate(ctx context.Context, client *kubernetes.Clientset, namespace, name, annotationValue string) (*appsv1.Deployment, error) {
	return client.AppsV1().Deployments(namespace).Create(ctx,
		mcAdmissionDeployment(namespace, name, annotationValue), metav1.CreateOptions{})
}

func mcAdmissionDryRunCreate(ctx context.Context, client *kubernetes.Clientset, namespace, name, annotationValue string) error {
	_, err := client.AppsV1().Deployments(namespace).Create(ctx,
		mcAdmissionDeployment(namespace, name, annotationValue),
		metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
	return err
}

// policySpecificDenialProblems returns why a Deployment create denial is not
// attributable to the policy-evaluation webhook enforcing the named policy.
func policySpecificDenialProblems(err error, policyName string) []string {
	var problems []string
	if err == nil {
		problems = append(problems, "create was allowed")
		return problems
	}
	msg := err.Error()
	if !strings.Contains(msg, mcAdmissionWebhookDenial) {
		problems = append(problems, fmt.Sprintf("denial did not come from the policy-evaluation webhook: %s", msg))
	}
	if !strings.Contains(msg, policyName) {
		problems = append(problems, fmt.Sprintf("denial does not reference policy %q: %s", policyName, msg))
	}
	return problems
}

type attemptedAlertExpectation struct {
	policy    string
	workload  string
	namespace string
	clusterID string
}

// attemptedAlertProblems returns every attribute mismatch that keeps an alert
// from being the create-enforcement attempt of one policy on one workload.
func attemptedAlertProblems(alert *storage.ListAlert, exp attemptedAlertExpectation) []string {
	var problems []string
	if got := alert.GetPolicy().GetName(); got != exp.policy {
		problems = append(problems, fmt.Sprintf("policy is %q, want %q", got, exp.policy))
	}
	if got := alert.GetDeployment().GetName(); got != exp.workload {
		problems = append(problems, fmt.Sprintf("workload is %q, want %q", got, exp.workload))
	}
	if got := alert.GetCommonEntityInfo().GetNamespace(); got != exp.namespace {
		problems = append(problems, fmt.Sprintf("namespace is %q, want %q", got, exp.namespace))
	}
	if got := alert.GetCommonEntityInfo().GetClusterId(); got != exp.clusterID {
		problems = append(problems, fmt.Sprintf("cluster ID is %q, want %q", got, exp.clusterID))
	}
	if got := alert.GetState(); got != storage.ViolationState_ATTEMPTED {
		problems = append(problems, fmt.Sprintf("state is %s, want %s", got, storage.ViolationState_ATTEMPTED))
	}
	if got := alert.GetEnforcementAction(); got != storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT {
		problems = append(problems, fmt.Sprintf("enforcement action is %s, want %s",
			got, storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT))
	}
	if got := alert.GetLifecycleStage(); got != storage.LifecycleStage_DEPLOY {
		problems = append(problems, fmt.Sprintf("lifecycle stage is %s, want %s", got, storage.LifecycleStage_DEPLOY))
	}
	return problems
}

// requireAttemptedCreateAlert waits for exactly one attempted alert with the
// exact policy, workload, namespace, create-enforcement action and enforcing
// cluster ID. The query is scoped to the policy only, so an alert attributed to
// the other cluster surfaces here as an attribute mismatch.
func requireAttemptedCreateAlert(ctx context.Context, t *testing.T, alertSvc v1.AlertServiceClient,
	exp attemptedAlertExpectation, targetsSummary string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		alerts := listAlerts(ctx, c, alertSvc, exp.policy)
		var matches, mismatches []string
		for _, alert := range alerts {
			if alert.GetDeployment().GetName() != exp.workload || alert.GetCommonEntityInfo().GetNamespace() != exp.namespace {
				continue
			}
			if problems := attemptedAlertProblems(alert, exp); len(problems) > 0 {
				mismatches = append(mismatches, fmt.Sprintf("alert %s: %s", alert.GetId(), strings.Join(problems, ", ")))
				continue
			}
			matches = append(matches, alert.GetId())
		}
		require.Lenf(c, matches, 1,
			"expected exactly one create-enforcement attempt for Deployment %s in namespace %s attributed to cluster %s; got %d matching alerts and %d mismatches (%s)",
			exp.workload, exp.namespace, exp.clusterID, len(matches), len(mismatches), targetsSummary)
		require.Emptyf(c, mismatches,
			"alerts for Deployment %s carry unexpected attributes (%s)", exp.workload, targetsSummary)
	}, 3*time.Minute, 5*time.Second,
		"waiting for the attempted alert for Deployment %s attributed to cluster %s (%s)",
		exp.workload, exp.clusterID, targetsSummary)
}

func listAlerts(ctx context.Context, c *assert.CollectT, alertSvc v1.AlertServiceClient, policyName string) []*storage.ListAlert {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := search.NewQueryBuilder().
		AddExactMatches(search.PolicyName, policyName).
		AddExactMatches(search.ViolationState, storage.ViolationState_ATTEMPTED.String()).Query()
	resp, err := alertSvc.ListAlerts(callCtx, &v1.ListAlertsRequest{Query: query})
	require.NoError(c, err)
	return resp.GetAlerts()
}

// requireIngestedDeployment requires Central to know the accepted Deployment
// under the accepting cluster's ID with its live Kubernetes UID.
func requireIngestedDeployment(ctx context.Context, t *testing.T, deploySvc v1.DeploymentServiceClient,
	workload, namespace, clusterID, uid, targetsSummary string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		deployments := listDeployments(ctx, c, deploySvc, workload, clusterID)
		var matches []string
		for _, deployment := range deployments {
			if deployment.GetNamespace() == namespace && deployment.GetId() == uid {
				matches = append(matches, deployment.GetId())
			}
		}
		require.Lenf(c, matches, 1,
			"Deployment %s must be ingested under cluster %s with its live Kubernetes UID %s; Central returned %d deployments (%s)",
			workload, clusterID, uid, len(deployments), targetsSummary)
	}, 3*time.Minute, 5*time.Second,
		"waiting for Deployment %s to be ingested under cluster %s (%s)", workload, clusterID, targetsSummary)
}

func requireNoIngestedDeployment(ctx context.Context, t *testing.T, deploySvc v1.DeploymentServiceClient,
	workload, clusterID, targetsSummary string) {
	t.Helper()
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := search.NewQueryBuilder().
		AddExactMatches(search.DeploymentName, workload).
		AddExactMatches(search.ClusterID, clusterID).Query()
	resp, err := deploySvc.ListDeployments(callCtx, &v1.RawQuery{Query: query})
	require.NoErrorf(t, err, "listing deployments %s under cluster %s (%s)", workload, clusterID, targetsSummary)
	require.Emptyf(t, resp.GetDeployments(),
		"Deployment %s was rejected on cluster %s, so Central must not ingest it there (%s)",
		workload, clusterID, targetsSummary)
}

func listDeployments(ctx context.Context, c *assert.CollectT, deploySvc v1.DeploymentServiceClient,
	workload, clusterID string) []*storage.ListDeployment {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := search.NewQueryBuilder().
		AddExactMatches(search.DeploymentName, workload).
		AddExactMatches(search.ClusterID, clusterID).Query()
	resp, err := deploySvc.ListDeployments(callCtx, &v1.RawQuery{Query: query})
	require.NoError(c, err)
	return resp.GetDeployments()
}

func mcAdmissionTargetsSummary(a, b multiClusterTarget) string {
	return fmt.Sprintf("contexts: A=%s kubeconfig=%q context=%q Central-ID=%s; B=%s kubeconfig=%q context=%q Central-ID=%s",
		a.name, a.Kubeconfig, a.Context, a.id, b.name, b.Kubeconfig, b.Context, b.id)
}

func TestPolicySpecificDenialProblems(t *testing.T) {
	policy := "mc-admission-6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	denied := fmt.Errorf(
		"Deployment.apps \"w\" is forbidden: %s: \nThe attempted operation violated one or more enforced policies, described below:\n\nPolicy: %s\n",
		mcAdmissionWebhookDenial, policy)
	cases := map[string]struct {
		err        error
		wantString []string
	}{
		"policy-specific denial": {denied, nil},
		"allowed create":         {nil, []string{"create was allowed"}},
		"other webhook denied": {
			fmt.Errorf(`admission webhook "other.webhook" denied the request: nope`),
			[]string{"did not come from the policy-evaluation webhook", "does not reference policy"},
		},
		"different policy denied": {
			fmt.Errorf("%s: Policy: some-other-policy", mcAdmissionWebhookDenial),
			[]string{"does not reference policy"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			problems := policySpecificDenialProblems(tc.err, policy)
			if tc.wantString == nil {
				require.Empty(t, problems)
				return
			}
			require.Len(t, problems, len(tc.wantString))
			joined := strings.Join(problems, "; ")
			for _, want := range tc.wantString {
				assert.Contains(t, joined, want)
			}
		})
	}
}

func TestAttemptedAlertProblems(t *testing.T) {
	base := func(mutate func(*storage.ListAlert)) *storage.ListAlert {
		alert := &storage.ListAlert{
			Policy: &storage.ListAlertPolicy{Name: "mc-admission-policy"},
			Entity: &storage.ListAlert_Deployment{
				Deployment: &storage.ListAlertDeployment{Name: "mc-admission-w1"},
			},
			CommonEntityInfo: &storage.ListAlert_CommonEntityInfo{
				ClusterId: "cluster-a",
				Namespace: "mc-admission-ns",
			},
			State:             storage.ViolationState_ATTEMPTED,
			EnforcementAction: storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT,
			LifecycleStage:    storage.LifecycleStage_DEPLOY,
		}
		mutate(alert)
		return alert
	}
	exp := attemptedAlertExpectation{
		policy:    "mc-admission-policy",
		workload:  "mc-admission-w1",
		namespace: "mc-admission-ns",
		clusterID: "cluster-a",
	}
	t.Run("exact match has no problems", func(t *testing.T) {
		require.Empty(t, attemptedAlertProblems(base(func(*storage.ListAlert) {}), exp))
	})
	t.Run("every wrong attribute is reported", func(t *testing.T) {
		problems := attemptedAlertProblems(base(func(alert *storage.ListAlert) {
			alert.Policy.Name = "other-policy"
			alert.Entity.(*storage.ListAlert_Deployment).Deployment.Name = "other-workload"
			alert.CommonEntityInfo.Namespace = "other-ns"
			alert.CommonEntityInfo.ClusterId = "cluster-b"
			alert.State = storage.ViolationState_ACTIVE
			alert.EnforcementAction = storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT
			alert.LifecycleStage = storage.LifecycleStage_RUNTIME
		}), exp)
		require.Len(t, problems, 7)
		joined := strings.Join(problems, "; ")
		for _, want := range []string{
			`policy is "other-policy"`,
			`workload is "other-workload"`,
			`namespace is "other-ns"`,
			`cluster ID is "cluster-b"`,
			"state is ACTIVE",
			"enforcement action is FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT",
			"lifecycle stage is RUNTIME",
		} {
			assert.Contains(t, joined, want)
		}
	})
}
