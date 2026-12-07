package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/stackrox/rox/config-controller/api/v1alpha1"
	"github.com/stackrox/rox/config-controller/pkg/client/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

func TestReconcileExistingPolicy(t *testing.T) {
	tests := map[string]struct {
		change           func(*v1alpha1.SecurityPolicy, *storage.Policy)
		missing          bool
		wantUpdate       bool
		wantStatusWrites int
	}{
		"unchanged and accepted": {wantStatusWrites: 0},
		"unchanged and previously rejected": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Status.Conditions.UpdateCondition(v1alpha1.SecurityPolicyCondition{
					Type: v1alpha1.AcceptedByCentral, Status: "False", Message: "Propagation failed",
				})
			},
			wantUpdate:       true,
			wantStatusWrites: 1,
		},
		"unchanged with a different status ID": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Status.PolicyId = "previous-policy-id"
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"Central policy disabled": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Disabled = true
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"Central notifiers changed": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Notifiers = []string{"unexpected-notifier-id"}
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"Central evaluation filter changed": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.EvaluationFilter = &storage.EvaluationFilter{SkipImageLayers: storage.SkipImageLayers_SKIP_BASE}
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"Central category casing differs after canonicalization": {
			change: func(_ *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				stored.Categories[0] = "NETWORK"
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"Central category is ambiguous": {
			change: func(cr *v1alpha1.SecurityPolicy, stored *storage.Policy) {
				cr.Spec.Categories = []string{"Uncategorized"}
				stored.Categories = []string{"Uncategorized"}
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"resource spec changed": {
			change: func(cr *v1alpha1.SecurityPolicy, _ *storage.Policy) {
				cr.Spec.Description = "New description"
			},
			wantUpdate:       true,
			wantStatusWrites: 2,
		},
		"missing Central policy uses status ID": {
			missing:          true,
			wantUpdate:       true,
			wantStatusWrites: 2,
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
			wantStatusWrites: 1,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cr := newTestSecurityPolicy()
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
			apiReader := newTestPolicyClient(t, cr)
			statusWrites := 0
			k8sClient := interceptor.NewClient(apiReader, interceptor.Funcs{
				SubResourceUpdate: func(ctx context.Context, c ctrlClient.Client, subResource string, obj ctrlClient.Object, opts ...ctrlClient.SubResourceUpdateOption) error {
					require.Equal(t, "status", subResource)
					statusWrites++
					return c.Status().Update(ctx, obj, opts...)
				},
			})
			centralClient := mocks.NewMockCachedCentralClient(gomock.NewController(t))
			expectPolicyLookup(ctx, centralClient, cr.Spec.PolicyName, stored)
			if test.wantUpdate {
				request, err := cr.Spec.ToProtobuf(nil)
				require.NoError(t, err)
				request.Id = cr.Status.PolicyId
				if !test.missing {
					request.Id = stored.GetId()
				}
				centralClient.EXPECT().UpdatePolicy(ctx, protomock.GoMockMatcherEqualMessage(request)).Return(nil)
			} else {
				centralClient.EXPECT().UpdatePolicy(ctx, gomock.Any()).Times(0)
			}
			r := &SecurityPolicyReconciler{K8sClient: k8sClient, CentralClient: centralClient, apiReader: apiReader}
			key := ctrlClient.ObjectKeyFromObject(cr)
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, result)

			after := &v1alpha1.SecurityPolicy{}
			require.NoError(t, k8sClient.Get(ctx, key, after))
			assert.Equal(t, test.wantStatusWrites, statusWrites)
			if test.wantUpdate {
				assert.Equal(t, "Policy was updated in Central.", after.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral).Message)
			} else {
				assert.Equal(t, cr.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral),
					after.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral))
			}
		})
	}
}

func TestReconcileUpdateRetry(t *testing.T) {
	putErr := errors.New("Central failed to propagate the persisted update")
	statusErr := errors.New("Kubernetes status update failed")
	tests := map[string]struct {
		failStatusWrite int
		staleCache      bool
	}{
		"failed PUT retries equivalent policy":             {},
		"failed result status write leaves retry pending":  {failStatusWrite: 2},
		"failed pending status write prevents PUT":         {failStatusWrite: 1},
		"retry reads persisted status despite stale cache": {staleCache: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cr := newTestSecurityPolicy()
			key := ctrlClient.ObjectKeyFromObject(cr)
			request := ctrl.Request{NamespacedName: key}
			apiReader := newTestPolicyClient(t, cr)
			getStoredCondition := func() *v1alpha1.SecurityPolicyCondition {
				storedCR := &v1alpha1.SecurityPolicy{}
				require.NoError(t, apiReader.Get(ctx, key, storedCR))
				condition := storedCR.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral)
				require.NotNil(t, condition)
				return condition
			}
			statusWrites := 0
			k8sClient := interceptor.NewClient(apiReader, interceptor.Funcs{
				Get: func(ctx context.Context, c ctrlClient.WithWatch, key ctrlClient.ObjectKey, obj ctrlClient.Object, opts ...ctrlClient.GetOption) error {
					if test.staleCache {
						cr.DeepCopyInto(obj.(*v1alpha1.SecurityPolicy))
						return nil
					}
					return c.Get(ctx, key, obj, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, c ctrlClient.Client, subResource string, obj ctrlClient.Object, opts ...ctrlClient.SubResourceUpdateOption) error {
					require.Equal(t, "status", subResource)
					statusWrites++
					if statusWrites == test.failStatusWrite {
						return statusErr
					}
					return c.Status().Update(ctx, obj, opts...)
				},
			})
			centralClient := mocks.NewMockCachedCentralClient(gomock.NewController(t))
			r := &SecurityPolicyReconciler{K8sClient: k8sClient, CentralClient: centralClient, apiReader: apiReader}
			desired, err := cr.Spec.ToProtobuf(nil)
			require.NoError(t, err)
			desired.Id = cr.Status.PolicyId
			stored := desired.CloneVT()
			stored.Disabled = true
			expectPolicyLookup(ctx, centralClient, cr.Spec.PolicyName, stored)

			if test.failStatusWrite == 1 {
				centralClient.EXPECT().UpdatePolicy(ctx, gomock.Any()).Times(0)
				_, err := r.Reconcile(ctx, request)
				require.ErrorIs(t, err, statusErr)
				assert.Equal(t, "True", getStoredCondition().Status)
				return
			}

			centralClient.EXPECT().UpdatePolicy(ctx, protomock.GoMockMatcherEqualMessage(desired)).DoAndReturn(
				func(_ context.Context, policy *storage.Policy) error {
					condition := getStoredCondition()
					assert.Equal(t, "False", condition.Status)
					assert.Equal(t, "Policy write pending.", condition.Message)
					stored = policy.CloneVT()
					return putErr
				},
			)
			centralClient.EXPECT().FlushCache(ctx).Return(nil)
			_, err = r.Reconcile(ctx, request)
			condition := getStoredCondition()
			assert.Equal(t, "False", condition.Status)
			if test.failStatusWrite == 2 {
				require.ErrorIs(t, err, statusErr)
				assert.Equal(t, "Policy write pending.", condition.Message)
			} else {
				require.ErrorIs(t, err, putErr)
				assert.Contains(t, condition.Message, putErr.Error())
			}
			if test.staleCache {
				cachedCR := &v1alpha1.SecurityPolicy{}
				require.NoError(t, k8sClient.Get(ctx, key, cachedCR))
				assert.True(t, cachedCR.Status.Conditions.IsAcceptedByCentral())
			}

			expectPolicyLookup(ctx, centralClient, cr.Spec.PolicyName, stored)
			centralClient.EXPECT().UpdatePolicy(ctx, protomock.GoMockMatcherEqualMessage(desired)).Return(nil)
			result, err := r.Reconcile(ctx, request)
			require.NoError(t, err)
			assert.Equal(t, ctrl.Result{}, result)
			assert.Equal(t, "True", getStoredCondition().Status)
			assert.Equal(t, 3, statusWrites)
		})
	}
}

func TestReconcileDeleteAfterFailedAcceptanceStatus(t *testing.T) {
	ctx := t.Context()
	cr := newTestSecurityPolicy()
	key := ctrlClient.ObjectKeyFromObject(cr)
	request := ctrl.Request{NamespacedName: key}
	apiReader := newTestPolicyClient(t, cr)
	statusErr := errors.New("failed to record successful PUT")
	statusWrites := 0
	k8sClient := interceptor.NewClient(apiReader, interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c ctrlClient.Client, subResource string, obj ctrlClient.Object, opts ...ctrlClient.SubResourceUpdateOption) error {
			require.Equal(t, "status", subResource)
			statusWrites++
			if statusWrites == 2 {
				return statusErr
			}
			return c.Status().Update(ctx, obj, opts...)
		},
	})
	centralClient := mocks.NewMockCachedCentralClient(gomock.NewController(t))
	r := &SecurityPolicyReconciler{K8sClient: k8sClient, CentralClient: centralClient, apiReader: apiReader}
	desired, err := cr.Spec.ToProtobuf(nil)
	require.NoError(t, err)
	desired.Id = cr.Status.PolicyId
	stored := desired.CloneVT()
	stored.Disabled = true
	expectPolicyLookup(ctx, centralClient, cr.Spec.PolicyName, stored)
	centralClient.EXPECT().UpdatePolicy(ctx, protomock.GoMockMatcherEqualMessage(desired)).Return(nil)
	_, err = r.Reconcile(ctx, request)
	require.ErrorIs(t, err, statusErr)

	confirmedCR := &v1alpha1.SecurityPolicy{}
	require.NoError(t, apiReader.Get(ctx, key, confirmedCR))
	require.Equal(t, "False", confirmedCR.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral).Status)
	require.Equal(t, desired.GetId(), confirmedCR.Status.PolicyId)
	require.NoError(t, k8sClient.Delete(ctx, confirmedCR))
	centralClient.EXPECT().EnsureFresh(ctx).Return(nil)
	centralClient.EXPECT().GetNotifiers().Return(nil)
	centralClient.EXPECT().GetClusters().Return(nil)
	centralClient.EXPECT().DeletePolicy(ctx, desired.GetId()).Return(nil)
	result, err := r.Reconcile(ctx, request)
	require.NoError(t, err)
	assert.Equal(t, ctrl.Result{}, result)
	assert.True(t, k8serr.IsNotFound(apiReader.Get(ctx, key, confirmedCR)))
}

func TestReconcileCreatePolicy(t *testing.T) {
	postErr := errors.New("Central create failed")
	tests := map[string]struct {
		conditions func(*v1alpha1.SecurityPolicy) v1alpha1.SecurityPolicyConditions
		createErr  error
	}{
		"new resource accepted with assigned ID": {},
		"previously accepted resource rejects failed POST": {
			conditions: func(cr *v1alpha1.SecurityPolicy) v1alpha1.SecurityPolicyConditions { return cr.Status.Conditions },
			createErr:  postErr,
		},
		"missing acceptance condition is recorded before POST": {
			conditions: func(cr *v1alpha1.SecurityPolicy) v1alpha1.SecurityPolicyConditions { return cr.Status.Conditions[:2] },
			createErr:  postErr,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cr := newTestSecurityPolicy()
			cr.Status.PolicyId = ""
			if test.conditions == nil {
				cr.Status.Conditions = nil
			} else {
				cr.Status.Conditions = test.conditions(cr)
			}
			key := ctrlClient.ObjectKeyFromObject(cr)
			k8sClient := newTestPolicyClient(t, cr)
			centralClient := mocks.NewMockCachedCentralClient(gomock.NewController(t))
			r := &SecurityPolicyReconciler{K8sClient: k8sClient, CentralClient: centralClient, apiReader: k8sClient}
			desired, err := cr.Spec.ToProtobuf(nil)
			require.NoError(t, err)
			const assignedID = "new-central-policy-id"
			expectPolicyLookup(ctx, centralClient, cr.Spec.PolicyName, nil)
			centralClient.EXPECT().CreatePolicy(ctx, protomock.GoMockMatcherEqualMessage(desired)).DoAndReturn(
				func(_ context.Context, policy *storage.Policy) (*storage.Policy, error) {
					before := &v1alpha1.SecurityPolicy{}
					require.NoError(t, k8sClient.Get(ctx, key, before))
					condition := before.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral)
					require.NotNil(t, condition)
					assert.Equal(t, "False", condition.Status)
					assert.Empty(t, before.Status.PolicyId)
					if test.createErr != nil {
						return nil, test.createErr
					}
					created := policy.CloneVT()
					created.Id = assignedID
					return created, nil
				},
			)
			if test.createErr != nil {
				centralClient.EXPECT().FlushCache(ctx).Return(nil)
			}
			result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			assert.Equal(t, ctrl.Result{}, result)
			after := &v1alpha1.SecurityPolicy{}
			require.NoError(t, k8sClient.Get(ctx, key, after))
			condition := after.Status.Conditions.GetCondition(v1alpha1.AcceptedByCentral)
			require.NotNil(t, condition)
			if test.createErr != nil {
				require.ErrorIs(t, err, test.createErr)
				assert.Equal(t, "False", condition.Status)
				assert.Contains(t, condition.Message, test.createErr.Error())
				assert.Empty(t, after.Status.PolicyId)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "True", condition.Status)
				assert.Equal(t, assignedID, after.Status.PolicyId)
			}
		})
	}
}

func newTestPolicyClient(t *testing.T, cr *v1alpha1.SecurityPolicy) ctrlClient.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(cr).WithObjects(cr).Build()
}

func expectPolicyLookup(ctx context.Context, centralClient *mocks.MockCachedCentralClient, name string, stored *storage.Policy) {
	centralClient.EXPECT().EnsureFresh(ctx).Return(nil)
	centralClient.EXPECT().GetNotifiers().Return(nil)
	centralClient.EXPECT().GetClusters().Return(nil)
	centralClient.EXPECT().GetPolicy(ctx, name).Return(stored, stored != nil, nil)
}

func newTestSecurityPolicy() *v1alpha1.SecurityPolicy {
	return &v1alpha1.SecurityPolicy{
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
}

func TestPoliciesMatchEnforcementActions(t *testing.T) {
	stages := map[storage.EnforcementAction]storage.LifecycleStage{
		storage.EnforcementAction_FAIL_BUILD_ENFORCEMENT:                    storage.LifecycleStage_BUILD,
		storage.EnforcementAction_KILL_POD_ENFORCEMENT:                      storage.LifecycleStage_RUNTIME,
		storage.EnforcementAction_FAIL_KUBE_REQUEST_ENFORCEMENT:             storage.LifecycleStage_RUNTIME,
		storage.EnforcementAction_SCALE_TO_ZERO_ENFORCEMENT:                 storage.LifecycleStage_DEPLOY,
		storage.EnforcementAction_UNSATISFIABLE_NODE_CONSTRAINT_ENFORCEMENT: storage.LifecycleStage_DEPLOY,
		storage.EnforcementAction_UNSET_ENFORCEMENT:                         storage.LifecycleStage_DEPLOY,
		storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT:        storage.LifecycleStage_DEPLOY,
		storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT:        storage.LifecycleStage_DEPLOY,
	}
	for value, name := range storage.EnforcementAction_name {
		t.Run(name, func(t *testing.T) {
			action := storage.EnforcementAction(value)
			actionStage, known := stages[action]
			require.True(t, known, "check the lifecycle for new enforcement action %s in Central's validator", action)
			for _, stage := range []storage.LifecycleStage{storage.LifecycleStage_BUILD, storage.LifecycleStage_DEPLOY, storage.LifecycleStage_RUNTIME} {
				stored := &storage.Policy{LifecycleStages: []storage.LifecycleStage{stage}}
				desired := stored.CloneVT()
				desired.EnforcementActions = []storage.EnforcementAction{action}
				assert.Equal(t, stage != actionStage, policiesMatch(desired, stored), "lifecycle stage %s", stage)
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
