package controller

import (
	"testing"

	"github.com/stackrox/rox/config-controller/api/v1alpha1"
	"github.com/stackrox/rox/config-controller/pkg/client/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func TestReconcileExistingPolicy(t *testing.T) {
	tests := map[string]struct {
		change     func(*v1alpha1.SecurityPolicy, *storage.Policy)
		missing    bool
		wantUpdate bool
		wantStatus bool
	}{
		"unchanged and accepted": {},
		"unchanged and previously rejected": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Status.Conditions.UpdateCondition(v1alpha1.SecurityPolicyCondition{
					Type: v1alpha1.AcceptedByCentral, Status: "False", Message: "Propagation failed",
				})
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"unchanged with a different status ID": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Status.PolicyId = "previous-policy-id"
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"Central policy disabled": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Disabled = true
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"Central notifiers changed": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Notifiers = []string{"unexpected-notifier-id"}
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"Central evaluation filter changed": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.EvaluationFilter = &storage.EvaluationFilter{SkipImageLayers: storage.SkipImageLayers_SKIP_BASE}
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"Central category casing differs after canonicalization": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Categories[0] = "NETWORK"
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"Central category is ambiguous": {
			change: func(cr *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				cr.Spec.Categories = []string{"Uncategorized"}
				stored.Categories = []string{"Uncategorized"}
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"resource spec changed": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Spec.Description = "New description"
			},
			wantUpdate: true,
			wantStatus: true,
		},
		"missing Central policy uses status ID": {
			missing:    true,
			wantUpdate: true,
			wantStatus: true,
		},
		"server-managed differences only": {
			change: func(cr *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				cr.Spec.PolicyName = "  " + cr.Spec.PolicyName + "  "
				cr.Spec.Categories = []string{"supply Chain", "network"}
				cr.Spec.LifecycleStages = []v1alpha1.LifecycleStage{"DEPLOY", "BUILD"}
				cr.Spec.EnforcementActions = []v1alpha1.EnforcementAction{"KILL_POD_ENFORCEMENT", "FAIL_BUILD_ENFORCEMENT"}
				cr.Spec.EvaluationFilter = &v1alpha1.EvaluationFilter{}
				stored.LifecycleStages = []storage.LifecycleStage{storage.LifecycleStage_BUILD, storage.LifecycleStage_DEPLOY}
				stored.EnforcementActions = []storage.EnforcementAction{storage.EnforcementAction_FAIL_BUILD_ENFORCEMENT}
				stored.LastUpdated = timestamppb.Now()
				stored.SORTName = stored.GetName()
				stored.SORTLifecycleStage = "BUILD,DEPLOY"
				stored.SORTEnforcement = true
			},
		},
		"unchanged policy with stale cache condition": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Status.Conditions.UpdateCondition(v1alpha1.SecurityPolicyCondition{
					Type: v1alpha1.CentralDataFresh, Status: "False", Message: "Central unavailable",
				})
			},
			wantStatus: true,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cr := &v1alpha1.SecurityPolicy{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-policy", Namespace: "stackrox", Finalizers: []string{policyFinalizer}, ResourceVersion: "100",
				},
				Spec: v1alpha1.SecurityPolicySpec{
					PolicyName: "Test policy", Categories: []string{"Network", "Supply Chain"},
					LifecycleStages: []v1alpha1.LifecycleStage{"DEPLOY"}, Severity: "LOW_SEVERITY",
				},
				Status: v1alpha1.SecurityPolicyStatus{
					PolicyId: "central-policy-id",
					Conditions: v1alpha1.SecurityPolicyConditions{
						{Type: v1alpha1.CentralDataFresh, Status: "True", Message: "Central caches refreshed successfully."},
						{Type: v1alpha1.PolicyValidated, Status: "True", Message: "Policy successfully validated."},
						{Type: v1alpha1.AcceptedByCentral, Status: "True", Message: "Policy was accepted by Central."},
					},
				},
			}
			stored, err := cr.Spec.ToProtobuf(nil)
			require.NoError(t, err)
			stored = stored.CloneVT()
			stored.Id = cr.Status.PolicyId
			if test.change != nil {
				test.change(cr, stored)
			}
			if test.missing {
				stored = nil
			}
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(cr).WithObjects(cr).Build()
			centralClient := mocks.NewMockCachedCentralClient(gomock.NewController(t))
			centralClient.EXPECT().EnsureFresh(ctx).Return(nil)
			centralClient.EXPECT().GetNotifiers().Return(nil)
			centralClient.EXPECT().GetClusters().Return(nil)
			centralClient.EXPECT().GetPolicy(ctx, cr.Spec.PolicyName).Return(stored, !test.missing, nil)
			if test.wantUpdate {
				request, err := cr.Spec.ToProtobuf(nil)
				require.NoError(t, err)
				request.Id = cr.Status.PolicyId
				if !test.missing {
					request.Id = stored.GetId()
				}
				centralClient.EXPECT().UpdatePolicy(ctx, protomock.GoMockMatcherEqualMessage(request)).Return(nil)
			}
			r := &SecurityPolicyReconciler{K8sClient: k8sClient, Scheme: scheme, CentralClient: centralClient}
			key := client.ObjectKeyFromObject(cr)
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, result)

			after := &v1alpha1.SecurityPolicy{}
			require.NoError(t, k8sClient.Get(ctx, key, after))
			assert.Equal(t, test.wantStatus, after.ResourceVersion != cr.ResourceVersion)
			if test.wantUpdate {
				assert.Equal(t, "Policy was updated in Central.", after.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral).Message)
			} else {
				assert.Equal(t, cr.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral),
					after.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral))
			}
		})
	}
}

func TestPolicyEventFilter(t *testing.T) {
	tests := map[string]struct {
		generation      int64
		resourceVersion string
		want            bool
	}{
		"generation change":  {generation: 2, resourceVersion: "101", want: true},
		"status-only update": {generation: 1, resourceVersion: "101"},
		"cache resync":       {generation: 1, resourceVersion: "100", want: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			old := &v1alpha1.SecurityPolicy{ObjectMeta: metav1.ObjectMeta{Generation: 1, ResourceVersion: "100"}}
			updated := &v1alpha1.SecurityPolicy{ObjectMeta: metav1.ObjectMeta{Generation: test.generation, ResourceVersion: test.resourceVersion}}
			assert.Equal(t, test.want, getEventFilter().Update(event.UpdateEvent{ObjectOld: old, ObjectNew: updated}))
		})
	}
}
