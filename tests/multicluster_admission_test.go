//go:build compliance && admission_multicluster

package tests

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

const (
	mcAdmissionProbeImage = "quay.io/prometheus/busybox:latest"

	mcAdmissionAnnotationKey = "admission.multicluster.e2e.stackrox.io/test"

	mcAdmissionWebhookDenial = `admission webhook "policyeval.stackrox.io" denied the request`

	mcAdmissionWebhookConfiguration = "stackrox"

	mcAdmissionWebhook = "policyeval.stackrox.io"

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
		if _, err := svc.policySvc.DeletePolicy(cleanupCtx, &v1.ResourceByID{Id: created.GetId()}); err != nil &&
			status.Code(err) != codes.NotFound {
			t.Errorf("cleanup: deleting policy %s: %v", policyName, err)
		}
	})

	w1 := "mc-admission-w1-" + suffix
	w2 := "mc-admission-w2-" + suffix
	t.Run("phase 1 rejects on A and ingests the identical Deployment on B", func(t *testing.T) {
		runAdmissionPhase(t, ctx, mcAdmissionPhase{
			enforcing: a,
			allowing:  b,
			workload:  w1,
			probe:     "mc-admission-probe1-" + suffix,
			exclusivity: []attemptedAlertExpectation{{
				policy: policyName, workload: w1, namespace: namespace, clusterID: a.id,
			}},
		}, svc, namespace, policyName, annotationValue, mcAdmissionTargetsSummary(a, b))
	})

	updated := created.CloneVT()
	updated.Scope = []*storage.Scope{{Cluster: b.id}}
	_, err = svc.policySvc.PutPolicy(ctx, updated)
	require.NoErrorf(t, err, "flipping policy %s scope to cluster %s (%s)", policyName, b.name, b.id)

	t.Run("phase 2 rejects on B and ingests the identical Deployment on A", func(t *testing.T) {
		// Phase 2's window also rechecks phase 1's workload before cleanup.
		runAdmissionPhase(t, ctx, mcAdmissionPhase{
			enforcing: b,
			allowing:  a,
			workload:  w2,
			probe:     "mc-admission-probe2-" + suffix,
			exclusivity: []attemptedAlertExpectation{
				{policy: policyName, workload: w2, namespace: namespace, clusterID: b.id},
				{policy: policyName, workload: w1, namespace: namespace, clusterID: a.id},
			},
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
	enforcing   multiClusterTarget
	allowing    multiClusterTarget
	workload    string
	probe       string
	exclusivity []attemptedAlertExpectation
}

func runAdmissionPhase(t *testing.T, ctx context.Context, phase mcAdmissionPhase, svc mcAdmissionClients,
	namespace, policyName, annotationValue, targetsSummary string) {
	t.Helper()

	requireWebhookRegistration(ctx, t, svc.clients, phase, namespace, annotationValue, targetsSummary)
	captured := requireAdmissionConverged(ctx, t, svc, phase, namespace, policyName, annotationValue, targetsSummary)

	_, enforceErr := mcAdmissionCreate(ctx, svc.clients[phase.enforcing.id], namespace, phase.workload, annotationValue)
	require.Emptyf(t, policySpecificDenialProblems(enforceErr, policyName),
		"cluster %s (%s) did not reject Deployment %s with a policy-specific denial (%s)",
		phase.enforcing.name, phase.enforcing.id, phase.workload, targetsSummary)

	_, getErr := svc.clients[phase.enforcing.id].AppsV1().Deployments(namespace).Get(ctx, phase.workload, metav1.GetOptions{})
	require.Truef(t, apierrors.IsNotFound(getErr),
		"rejected Deployment %s must not persist on cluster %s (%s) (%s)",
		phase.workload, phase.enforcing.name, phase.enforcing.id, targetsSummary)

	created, err := mcAdmissionCreate(ctx, svc.clients[phase.allowing.id], namespace, phase.workload, annotationValue)
	// The webhooks are fail-closed in this suite, so this acceptance proves the
	// webhook was up and the policy is out of scope, not that a webhook was missing.
	require.NoErrorf(t, err, "cluster %s (%s) must accept Deployment %s, which is outside the policy scope (%s)",
		phase.allowing.name, phase.allowing.id, phase.workload, targetsSummary)
	requireSamePolicyWebhook(ctx, t, svc.clients[phase.allowing.id], captured, phase.allowing, targetsSummary)
	allowedUID := string(created.GetUID())

	requireAttemptedCreateAlert(ctx, t, svc.alertSvc, attemptedAlertExpectation{
		policy:    policyName,
		workload:  phase.workload,
		namespace: namespace,
		clusterID: phase.enforcing.id,
	}, targetsSummary)

	requireSingleIngestedDeployment(ctx, t, svc.deploySvc, phase.workload, namespace, phase.allowing.id, allowedUID, targetsSummary)

	// The positive wait stops at the first correct alert; this bounded window
	// also observes alerts that arrive late, before the phase (or, in phase 2,
	// the whole suite) finishes.
	requireExclusiveCreateAttempts(ctx, t, svc.alertSvc, phase.exclusivity, targetsSummary)
}

// requireWebhookRegistration re-checks the live registration at each phase, on
// both peers, because Bats verified it only once: the policy webhook must
// still match a Deployment create in the live test namespace and be
// fail-closed. Without this, a webhook changed or removed after Bats makes the
// allowed peer look correct.
func requireWebhookRegistration(ctx context.Context, t *testing.T, clients map[string]*kubernetes.Clientset,
	phase mcAdmissionPhase, namespace, annotationValue, targetsSummary string) {
	t.Helper()
	deployment := mcAdmissionDeployment(namespace, phase.workload, annotationValue)
	for _, target := range []multiClusterTarget{phase.enforcing, phase.allowing} {
		livePolicyWebhook(ctx, t, clients[target.id], target, namespace, deployment, targetsSummary)
	}
}

// livePolicyWebhook reads the stock policy webhook on one cluster, verifies it
// can still take the Deployment create, and returns the live configuration so
// a later accepted request can confirm the same registration was in effect.
func livePolicyWebhook(ctx context.Context, t *testing.T, client *kubernetes.Clientset,
	target multiClusterTarget, namespace string, deployment *appsv1.Deployment,
	targetsSummary string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	t.Helper()
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	config, err := client.AdmissionregistrationV1().ValidatingWebhookConfigurations().
		Get(callCtx, mcAdmissionWebhookConfiguration, metav1.GetOptions{})
	cancel()
	require.NoErrorf(t, err, "reading %s on cluster %s (%s) (%s)",
		mcAdmissionWebhookConfiguration, target.name, target.id, targetsSummary)
	entries := webhookEntries(config)
	require.Lenf(t, entries, 1, "expected exactly one %s entry in %s on cluster %s (%s) (%s)",
		mcAdmissionWebhook, mcAdmissionWebhookConfiguration, target.name, target.id, targetsSummary)
	webhook := entries[0]

	nsCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ns, err := client.CoreV1().Namespaces().Get(nsCtx, namespace, metav1.GetOptions{})
	cancel()
	require.NoErrorf(t, err, "reading the test namespace %s on cluster %s (%s) (%s)",
		namespace, target.name, target.id, targetsSummary)
	require.Emptyf(t, stockWebhookProblems(webhook, namespace, ns.Labels, deployment.Labels),
		"%s on cluster %s (%s) cannot take the phase's Deployment create (%s)",
		mcAdmissionWebhook, target.name, target.id, targetsSummary)
	return config
}

// requireSamePolicyWebhook fails unless the stock policy webhook configuration
// still has the identity captured before an accepted request: a registration
// changed between the allowed dry-run and the real create could have let the
// create bypass the webhook the probe saw.
func requireSamePolicyWebhook(ctx context.Context, t *testing.T, client *kubernetes.Clientset,
	captured *admissionregistrationv1.ValidatingWebhookConfiguration, target multiClusterTarget, targetsSummary string) {
	t.Helper()
	capturedMsg := fmt.Sprintf("captured UID %s resourceVersion %s", captured.GetUID(), captured.GetResourceVersion())
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	config, err := client.AdmissionregistrationV1().ValidatingWebhookConfigurations().
		Get(callCtx, mcAdmissionWebhookConfiguration, metav1.GetOptions{})
	cancel()
	require.NoErrorf(t, err, "re-reading %s on cluster %s (%s) after the accepted create: %s (%s)",
		mcAdmissionWebhookConfiguration, target.name, target.id, capturedMsg, targetsSummary)
	entries := webhookEntries(config)
	require.Lenf(t, entries, 1,
		"expected exactly one %s entry in %s on cluster %s (%s) after the accepted create: %s (%s)",
		mcAdmissionWebhook, mcAdmissionWebhookConfiguration, target.name, target.id, capturedMsg, targetsSummary)
	require.Equalf(t, captured.GetUID(), config.GetUID(),
		"%s on cluster %s (%s) was replaced between the allowed dry-run and the real create: %s, live UID %s resourceVersion %s (%s)",
		mcAdmissionWebhook, target.name, target.id, capturedMsg, config.GetUID(), config.GetResourceVersion(), targetsSummary)
	require.Equalf(t, captured.GetResourceVersion(), config.GetResourceVersion(),
		"%s on cluster %s (%s) changed between the allowed dry-run and the real create: %s, live resourceVersion %s (%s)",
		mcAdmissionWebhook, target.name, target.id, capturedMsg, config.GetResourceVersion(), targetsSummary)
}

func webhookEntries(config *admissionregistrationv1.ValidatingWebhookConfiguration) []admissionregistrationv1.ValidatingWebhook {
	var webhooks []admissionregistrationv1.ValidatingWebhook
	for _, webhook := range config.Webhooks {
		if webhook.Name == mcAdmissionWebhook {
			webhooks = append(webhooks, webhook)
		}
	}
	return webhooks
}

// stockWebhookProblems returns every reason the live webhook entry cannot take
// the phase's Deployment create: not fail-closed, carrying match conditions,
// no rule covering an apps/v1 Deployment create, or selectors that exclude the
// live namespace or the Deployment.
func stockWebhookProblems(webhook admissionregistrationv1.ValidatingWebhook,
	namespace string, nsLabels, depLabels map[string]string) []string {
	var problems []string
	if ptr.Deref(webhook.FailurePolicy, "") != admissionregistrationv1.Fail {
		problems = append(problems, fmt.Sprintf("failurePolicy %q is not Fail",
			ptr.Deref(webhook.FailurePolicy, "")))
	}
	if len(webhook.MatchConditions) > 0 {
		problems = append(problems, "match conditions would gate participation")
	}
	if !slices.ContainsFunc(webhook.Rules, ruleCoversDeploymentCreate) {
		problems = append(problems, "no rule covers an apps/v1 Deployment create")
	}
	if !selectorMatches(webhook.NamespaceSelector, nsLabels) {
		problems = append(problems, fmt.Sprintf("namespace selector excludes namespace %s", namespace))
	}
	if !selectorMatches(webhook.ObjectSelector, depLabels) {
		problems = append(problems, "object selector excludes the Deployment")
	}
	return problems
}

func selectorMatches(selector *metav1.LabelSelector, labelSet map[string]string) bool {
	if selector == nil {
		return true
	}
	parsed, err := metav1.LabelSelectorAsSelector(selector)
	return err == nil && parsed.Matches(labels.Set(labelSet))
}

// ruleCoversDeploymentCreate reports whether one webhook rule intercepts the
// apps/v1 Deployment creates this suite submits. It is a narrow check, not a
// general webhook matcher.
func ruleCoversDeploymentCreate(rule admissionregistrationv1.RuleWithOperations) bool {
	has := func(list []string, want string) bool {
		return slices.ContainsFunc(list, func(v string) bool { return v == "*" || v == want })
	}
	if rule.Scope != nil && *rule.Scope != admissionregistrationv1.NamespacedScope &&
		*rule.Scope != admissionregistrationv1.AllScopes {
		return false
	}
	if !slices.ContainsFunc(rule.Operations, func(op admissionregistrationv1.OperationType) bool {
		return op == admissionregistrationv1.OperationAll || op == admissionregistrationv1.Create
	}) {
		return false
	}
	return has(rule.APIGroups, "apps") && has(rule.APIVersions, "v1") &&
		(slices.Contains(rule.Resources, "deployments") || slices.Contains(rule.Resources, "*"))
}

// requireAdmissionConverged dry-run creates the probe Deployment on both
// clusters until the enforcing cluster denies with this policy and the other
// cluster allows. The webhook declares sideEffects NoneOnDryRun and admission
// control suppresses attempted alerts for dry-run requests, so the probe
// proves convergence without persisting workloads or polluting the phase
// alerts. The webhooks are fail-closed in this suite, so an allowed create
// proves the webhook was up and out of scope; an unavailable webhook fails the
// create on either side. A denial on the enforcing cluster that does not
// reference this policy, or a denial on the other cluster by a different
// policy, fails immediately with that evidence; a stale denial of the
// scoped-out cluster is retried until Central pushes the flipped settings.
// It returns the live webhook registration captured on the allowing cluster
// just before the accepted dry-run, so the real accepted create can confirm
// the same registration was in effect.
func requireAdmissionConverged(ctx context.Context, t *testing.T, svc mcAdmissionClients, phase mcAdmissionPhase,
	namespace, policyName, annotationValue, targetsSummary string) *admissionregistrationv1.ValidatingWebhookConfiguration {
	t.Helper()
	probeDeployment := mcAdmissionDeployment(namespace, phase.probe, annotationValue)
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

		captured := livePolicyWebhook(ctx, t, svc.clients[phase.allowing.id], phase.allowing,
			namespace, probeDeployment, targetsSummary)
		otherErr := mcAdmissionDryRunCreate(ctx, svc.clients[phase.allowing.id], namespace, phase.probe, annotationValue)
		if otherErr == nil {
			t.Logf("policy %s converged: dry-run probe denied on %s (%s) and allowed on %s (%s)",
				policyName, phase.enforcing.name, phase.enforcing.id, phase.allowing.name, phase.allowing.id)
			return captured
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
	return nil
}

func mcAdmissionCreateNamespace(ctx context.Context, t *testing.T, client *kubernetes.Clientset, name string) {
	t.Helper()
	_, err := client.CoreV1().Namespaces().Create(ctx,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	require.NoErrorf(t, err, "creating namespace %s", name)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := client.CoreV1().Namespaces().Delete(cleanupCtx, name, metav1.DeleteOptions{}); err != nil &&
			!apierrors.IsNotFound(err) {
			t.Errorf("cleanup: deleting namespace %s: %v", name, err)
		}
	})
}

// mcAdmissionPolicy builds the ephemeral policy: it matches only a Deployment
// annotation, so evaluation never needs image data and the two clusters can be
// scoped independently through Scope.Cluster (a Central cluster ID, not a
// name). Sensor forwards a deploy-time policy to admission control only when
// it carries a deploy distribution action (isEnforcedDeployTimePolicy); the
// node constraint is the qualifying action because it never changes replica
// counts, unlike scale-to-zero. Admission control denies creates for any
// forwarded policy and stamps the attempted alert with FAIL_DEPLOYMENT_CREATE
// itself, so the action list needs no FAIL_DEPLOYMENT_CREATE entry. After the
// scope flip, Sensor attempts this enforcement on the other phase's admitted
// Deployment; the webhook denies those updates, so the Deployment stays
// unmodified and the attempts surface as update-stage alerts, which the
// attribution checks tolerate.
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

// isCreateEnforcementAttempt identifies the alerts this suite attributes per
// cluster: admission control stamps FAIL_DEPLOYMENT_CREATE_ENFORCEMENT only on
// denied creates, and detection never emits that action, so the action alone
// discriminates create attribution from everything else.
func isCreateEnforcementAttempt(alert *storage.ListAlert) bool {
	return alert.GetEnforcementAction() == storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT
}

func isUpdateEnforcementAttempt(alert *storage.ListAlert) bool {
	return alert.GetEnforcementAction() == storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT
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

// createAttemptViolations is the exact-one oracle shared by the positive wait
// and the consistency window: each workload must have exactly one
// create-enforcement attempt, with exact attributes. Update attempts and other
// alerts are not create attribution and are ignored.
func createAttemptViolations(alerts []*storage.ListAlert, exps []attemptedAlertExpectation) []string {
	var violations []string
	for _, exp := range exps {
		matches := 0
		for _, alert := range alerts {
			if alert.GetDeployment().GetName() != exp.workload ||
				alert.GetCommonEntityInfo().GetNamespace() != exp.namespace {
				continue
			}
			if !isCreateEnforcementAttempt(alert) {
				continue
			}
			if problems := attemptedAlertProblems(alert, exp); len(problems) > 0 {
				violations = append(violations,
					fmt.Sprintf("alert %s for Deployment %s: %s", alert.GetId(), exp.workload, strings.Join(problems, ", ")))
				continue
			}
			matches++
		}
		if matches == 0 {
			violations = append(violations,
				fmt.Sprintf("no create-enforcement attempt yet for Deployment %s attributed to cluster %s", exp.workload, exp.clusterID))
		}
		if matches > 1 {
			violations = append(violations,
				fmt.Sprintf("%d create-enforcement attempts for Deployment %s attributed to cluster %s", matches, exp.workload, exp.clusterID))
		}
	}
	return violations
}

// requireAttemptedCreateAlert waits for exactly one create-enforcement attempt
// with the exact policy, workload, namespace, create action and enforcing
// cluster ID. The query is scoped to the policy and the ATTEMPTED state only,
// so an alert attributed to the other cluster surfaces here as a violation.
func requireAttemptedCreateAlert(ctx context.Context, t *testing.T, alertSvc v1.AlertServiceClient,
	exp attemptedAlertExpectation, targetsSummary string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		alerts, err := listAttemptedAlerts(ctx, alertSvc, exp.policy)
		require.NoError(c, err)
		require.Emptyf(c, createAttemptViolations(alerts, []attemptedAlertExpectation{exp}),
			"create-attribution alerts for Deployment %s must match exactly one attempt on cluster %s (%s)",
			exp.workload, exp.clusterID, targetsSummary)
	}, 3*time.Minute, 5*time.Second,
		"waiting for the attempted alert for Deployment %s attributed to cluster %s (%s)",
		exp.workload, exp.clusterID, targetsSummary)
}

// requireExclusiveCreateAttempts watches the policy's ATTEMPTED alerts for a
// bounded window after the positive wait: every create-enforcement attempt for
// the given workloads must carry exact attributes, so a late attempt on the
// wrong cluster fails the suite. Update attempts are expected once the flipped
// scope makes Sensor enforce on the other phase's admitted Deployment, and are
// ignored. Query failures fail the check instead of counting as absence. The
// window keeps sampling until the deadline, so it ends on a fresh sample.
func requireExclusiveCreateAttempts(ctx context.Context, t *testing.T, alertSvc v1.AlertServiceClient,
	exps []attemptedAlertExpectation, targetsSummary string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		alerts, err := listAttemptedAlerts(ctx, alertSvc, exps[0].policy)
		require.NoErrorf(t, err, "listing alerts for policy %s during the exclusivity window (%s)", exps[0].policy, targetsSummary)
		require.Emptyf(t, createAttemptViolations(alerts, exps),
			"create-attribution alerts carry unexpected attributes (%s)", targetsSummary)
		if remaining := time.Until(deadline); remaining > 0 {
			time.Sleep(min(remaining, 5*time.Second))
		} else {
			return
		}
	}
}

func listAttemptedAlerts(ctx context.Context, alertSvc v1.AlertServiceClient, policyName string) ([]*storage.ListAlert, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := search.NewQueryBuilder().
		AddExactMatches(search.PolicyName, policyName).
		AddExactMatches(search.ViolationState, storage.ViolationState_ATTEMPTED.String()).Query()
	resp, err := alertSvc.ListAlerts(callCtx, &v1.ListAlertsRequest{Query: query})
	if err != nil {
		return nil, err
	}
	return resp.GetAlerts(), nil
}

// requireSingleIngestedDeployment requires Central to hold exactly one row for
// the workload name and namespace: the accepted Deployment, under the
// accepting cluster's ID with its live Kubernetes UID. The rejected create
// never persisted, so any extra row, or a row with another cluster ID or UID,
// is a failure.
func requireSingleIngestedDeployment(ctx context.Context, t *testing.T, deploySvc v1.DeploymentServiceClient,
	workload, namespace, clusterID, uid, targetsSummary string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		query := search.NewQueryBuilder().
			AddExactMatches(search.DeploymentName, workload).
			AddExactMatches(search.Namespace, namespace).Query()
		resp, err := deploySvc.ListDeployments(callCtx, &v1.RawQuery{Query: query})
		require.NoError(c, err)
		deployments := resp.GetDeployments()
		require.Lenf(c, deployments, 1,
			"Central must hold exactly one row for Deployment %s in namespace %s, with UID %s under cluster %s; got %d rows (%s)",
			workload, namespace, uid, clusterID, len(deployments), targetsSummary)
		require.Equalf(c, clusterID, deployments[0].GetClusterId(),
			"ingested Deployment %s is attributed to the wrong cluster (%s)", workload, targetsSummary)
		require.Equalf(c, uid, deployments[0].GetId(),
			"ingested Deployment %s must carry its live Kubernetes UID (%s)", workload, targetsSummary)
	}, 3*time.Minute, 5*time.Second,
		"waiting for Deployment %s to be ingested under cluster %s (%s)", workload, clusterID, targetsSummary)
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

// TestCreateEnforcementAttemptClassification pins the discriminator for the
// attribution checks: only denied creates count, so a wrong-peer create still
// matches the classifier and fails the attribution, while the update attempts
// the scope flip produces and ordinary detections do not.
func TestCreateEnforcementAttemptClassification(t *testing.T) {
	alertFor := func(action storage.EnforcementAction) *storage.ListAlert {
		return &storage.ListAlert{EnforcementAction: action}
	}
	cases := map[string]struct {
		action storage.EnforcementAction
		create bool
		update bool
	}{
		"denied create attempt": {storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT, true, false},
		"denied update attempt": {storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT, false, true},
		"active detection":      {storage.EnforcementAction_UNSATISFIABLE_NODE_CONSTRAINT_ENFORCEMENT, false, false},
		"unset action":          {storage.EnforcementAction_UNSET_ENFORCEMENT, false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			alert := alertFor(tc.action)
			assert.Equal(t, tc.create, isCreateEnforcementAttempt(alert))
			assert.Equal(t, tc.update, isUpdateEnforcementAttempt(alert))
		})
	}
}

func TestRuleCoversDeploymentCreate(t *testing.T) {
	live := admissionregistrationv1.RuleWithOperations{
		Operations: []admissionregistrationv1.OperationType{
			admissionregistrationv1.Create, admissionregistrationv1.Update,
		},
		Rule: admissionregistrationv1.Rule{
			APIGroups:   []string{"*"},
			APIVersions: []string{"*"},
			Resources:   []string{"pods", "deployments", "deployments/scale"},
		},
	}
	namespaced := live
	namespaced.Scope = ptr.To(admissionregistrationv1.NamespacedScope)
	all := live
	all.Scope = ptr.To(admissionregistrationv1.AllScopes)
	cluster := live
	cluster.Scope = ptr.To(admissionregistrationv1.ClusterScope)
	cases := map[string]struct {
		rule admissionregistrationv1.RuleWithOperations
		want bool
	}{
		"live rule":        {live, true},
		"namespaced scope": {namespaced, true},
		"all scopes":       {all, true},
		"cluster scope":    {cluster, false},
		"wildcards everywhere": {admissionregistrationv1.RuleWithOperations{
			Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.OperationAll},
			Rule: admissionregistrationv1.Rule{
				APIGroups: []string{"apps"}, APIVersions: []string{"v1"}, Resources: []string{"*"},
			},
		}, true},
		"no create": {admissionregistrationv1.RuleWithOperations{
			Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Update},
			Rule:       live.Rule,
		}, false},
		"subresource only": {admissionregistrationv1.RuleWithOperations{
			Operations: live.Operations,
			Rule: admissionregistrationv1.Rule{
				APIGroups: []string{"*"}, APIVersions: []string{"*"}, Resources: []string{"deployments/scale"},
			},
		}, false},
		"other group": {admissionregistrationv1.RuleWithOperations{
			Operations: live.Operations,
			Rule: admissionregistrationv1.Rule{
				APIGroups: []string{"batch"}, APIVersions: []string{"*"}, Resources: []string{"deployments"},
			},
		}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, ruleCoversDeploymentCreate(tc.rule))
		})
	}
}

func TestStockWebhookProblems(t *testing.T) {
	fail := admissionregistrationv1.Fail
	ignore := admissionregistrationv1.Ignore
	stock := func(mutate func(*admissionregistrationv1.ValidatingWebhook)) admissionregistrationv1.ValidatingWebhook {
		webhook := admissionregistrationv1.ValidatingWebhook{
			Name:          mcAdmissionWebhook,
			FailurePolicy: &fail,
			Rules: []admissionregistrationv1.RuleWithOperations{{
				Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Create},
				Rule: admissionregistrationv1.Rule{
					APIGroups: []string{"*"}, APIVersions: []string{"*"}, Resources: []string{"deployments"},
				},
			}},
			ObjectSelector: &metav1.LabelSelector{},
		}
		webhook.NamespaceSelector = &metav1.LabelSelector{
			MatchExpressions: []metav1.LabelSelectorRequirement{{
				Key:      "kubernetes.io/metadata.name",
				Operator: metav1.LabelSelectorOpNotIn,
				Values:   []string{"stackrox", "kube-system", "kube-public", "istio-system"},
			}},
		}
		mutate(&webhook)
		return webhook
	}
	nsLabels := map[string]string{"kubernetes.io/metadata.name": "mc-admission-test"}
	cases := map[string]struct {
		mutate func(*admissionregistrationv1.ValidatingWebhook)
		want   string
	}{
		"stock webhook": {func(*admissionregistrationv1.ValidatingWebhook) {}, ""},
		"fail-open": {func(w *admissionregistrationv1.ValidatingWebhook) {
			w.FailurePolicy = &ignore
		}, "is not Fail"},
		"match conditions": {func(w *admissionregistrationv1.ValidatingWebhook) {
			w.MatchConditions = []admissionregistrationv1.MatchCondition{{Name: "cel", Expression: "true"}}
		}, "match conditions"},
		"cluster-scoped rule": {func(w *admissionregistrationv1.ValidatingWebhook) {
			w.Rules[0].Scope = ptr.To(admissionregistrationv1.ClusterScope)
		}, "no rule covers"},
		"namespace excluded": {func(w *admissionregistrationv1.ValidatingWebhook) {
			w.NamespaceSelector.MatchExpressions[0].Operator = metav1.LabelSelectorOpIn
		}, "namespace selector excludes"},
		"deployment excluded": {func(w *admissionregistrationv1.ValidatingWebhook) {
			w.ObjectSelector.MatchLabels = map[string]string{"missing": "label"}
		}, "object selector excludes"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			problems := stockWebhookProblems(stock(tc.mutate), "mc-admission-test", nsLabels, nil)
			if tc.want == "" {
				require.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], tc.want)
		})
	}
}

func TestCreateAttemptViolations(t *testing.T) {
	exp := attemptedAlertExpectation{policy: "mc-admission-policy", workload: "mc-admission-w1",
		namespace: "mc-admission-ns", clusterID: "cluster-a"}
	alert := func(action storage.EnforcementAction, clusterID string) *storage.ListAlert {
		return &storage.ListAlert{
			Policy: &storage.ListAlertPolicy{Name: exp.policy},
			Entity: &storage.ListAlert_Deployment{
				Deployment: &storage.ListAlertDeployment{Name: exp.workload},
			},
			CommonEntityInfo: &storage.ListAlert_CommonEntityInfo{
				ClusterId: clusterID, Namespace: exp.namespace,
			},
			State:             storage.ViolationState_ATTEMPTED,
			EnforcementAction: action,
			LifecycleStage:    storage.LifecycleStage_DEPLOY,
		}
	}
	correct := alert(storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT, exp.clusterID)
	update := alert(storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT, "cluster-b")
	exps := []attemptedAlertExpectation{exp}

	require.Empty(t, createAttemptViolations([]*storage.ListAlert{correct, update}, exps),
		"one correct create attempt plus an update attempt must not violate")

	violations := createAttemptViolations(nil, exps)
	require.Len(t, violations, 1)
	assert.Contains(t, violations[0], "no create-enforcement attempt yet")

	violations = createAttemptViolations([]*storage.ListAlert{correct, correct}, exps)
	require.Len(t, violations, 1)
	assert.Contains(t, violations[0], "2 create-enforcement attempts")

	violations = createAttemptViolations(
		[]*storage.ListAlert{correct, alert(storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT, "cluster-b")}, exps)
	require.Len(t, violations, 1)
	assert.Contains(t, violations[0], `cluster ID is "cluster-b"`)
}
