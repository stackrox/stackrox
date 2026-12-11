package olmmonitor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestMonitorLifecycleAndMetrics(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(sch))
	require.NoError(t, platform.AddToScheme(sch))

	unsafeSCRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: "securedclusters.platform.stackrox.io-v1alpha1-edit",
			Labels: map[string]string{
				common.OLMManagedLabelKey:      "true",
				common.AggregateToEditLabelKey: "true",
			},
		},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{"platform.stackrox.io"},
			Resources: []string{"securedclusters"},
			Verbs:     []string{"create", "update", "patch", "delete"},
		}},
	}

	unsafeCentralRole := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: "centrals.platform.stackrox.io-v1alpha1-edit",
			Labels: map[string]string{
				common.OLMManagedLabelKey:      "true",
				common.AggregateToEditLabelKey: "true",
			},
		},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{"platform.stackrox.io"},
			Resources: []string{"centrals"},
			Verbs:     []string{"create", "update", "patch", "delete"},
		}},
	}

	sc1 := &platform.SecuredCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox", Name: "sc-1"},
		Status:     platform.SecuredClusterStatus{ProductVersion: "4.10.0"},
	}
	sc2 := &platform.SecuredCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-a", Name: "sc-2"},
		Status: platform.SecuredClusterStatus{
			Conditions: []platform.StackRoxCondition{{
				Type:   platform.ConditionTainted,
				Status: platform.StatusTrue,
				Reason: platform.ReasonUnsafeRBAC,
			}},
		},
	}

	central1 := &platform.Central{
		ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox", Name: "central-1"},
		Status:     platform.CentralStatus{ProductVersion: "4.10.0"},
	}
	central2 := &platform.Central{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-b", Name: "central-2"},
		Status: platform.CentralStatus{
			Conditions: []platform.StackRoxCondition{{
				Type:   platform.ConditionTainted,
				Status: platform.StatusTrue,
				Reason: platform.ReasonUnsafeRBAC,
			}},
		},
	}

	// Distinct cached client (must never be queried for ClusterRoles) and direct API reader.
	cachedClient := fake.NewClientBuilder().
		WithScheme(sch).
		WithStatusSubresource(&platform.SecuredCluster{}, &platform.Central{}).
		WithObjects(sc1, sc2, central1, central2).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c ctrlClient.WithWatch, list ctrlClient.ObjectList, opts ...ctrlClient.ListOption) error {
				if _, ok := list.(*rbacv1.ClusterRoleList); ok {
					return errors.New("ClusterRole must not be listed via cached client")
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()

	directReader := fake.NewClientBuilder().
		WithScheme(sch).
		WithObjects(unsafeSCRole, unsafeCentralRole).
		Build()

	recorder := events.NewFakeRecorder(20)

	mon := NewMonitor(cachedClient, directReader, recorder, logr.Discard(), time.Minute)
	assert.True(t, mon.NeedLeaderElection())

	// First check: unsafe OLM roles for both resources, 2 SCs (1 tainted), 2 Centrals (1 tainted).
	mon.CheckOnce(context.Background())

	assert.Equal(t, float64(1), testutil.ToFloat64(unsafeOLMRBACDetected.WithLabelValues(common.ResourceSecuredClusters)))
	assert.Equal(t, float64(1), testutil.ToFloat64(unsafeOLMRBACDetected.WithLabelValues(common.ResourceCentrals)))
	assert.Equal(t, float64(1), testutil.ToFloat64(taintedCRs.WithLabelValues(common.ResourceSecuredClusters)))
	assert.Equal(t, float64(1), testutil.ToFloat64(taintedCRs.WithLabelValues(common.ResourceCentrals)))
	assert.Equal(t, float64(1), testutil.ToFloat64(multipleSecuredClustersDetected))

	// Warning events emitted on transition (2 SC unsafe + 2 Central unsafe + 2 multiple SC).
	assert.Len(t, recorder.Events, 6)
	for len(recorder.Events) > 0 {
		<-recorder.Events
	}

	// Non-fatal condition set on existing SecuredCluster and Central CRs.
	updatedSC1 := &platform.SecuredCluster{}
	require.NoError(t, cachedClient.Get(context.Background(), ctrlClient.ObjectKeyFromObject(sc1), updatedSC1))
	cond := updatedSC1.GetCondition(platform.ConditionUnsafeOLMRoleAggregation)
	require.NotNil(t, cond)
	assert.Equal(t, platform.StatusTrue, cond.Status)
	assert.Equal(t, platform.ReasonUnsafeOLMRoleAggregationDetected, cond.Reason)

	updatedCentral1 := &platform.Central{}
	require.NoError(t, cachedClient.Get(context.Background(), ctrlClient.ObjectKeyFromObject(central1), updatedCentral1))
	cCond := updatedCentral1.GetCondition(platform.ConditionUnsafeOLMRoleAggregation)
	require.NotNil(t, cCond)
	assert.Equal(t, platform.StatusTrue, cCond.Status)
	assert.Equal(t, platform.ReasonUnsafeOLMRoleAggregationDetected, cCond.Reason)

	// Second check with unchanged state must not re-emit events.
	mon.CheckOnce(context.Background())
	assert.Empty(t, recorder.Events)

	// Remediate: strip aggregate-to-edit labels and delete duplicate/tainted CRs.
	patchedSCRole := unsafeSCRole.DeepCopy()
	delete(patchedSCRole.Labels, common.AggregateToEditLabelKey)
	require.NoError(t, directReader.Update(context.Background(), patchedSCRole))

	patchedCentralRole := unsafeCentralRole.DeepCopy()
	delete(patchedCentralRole.Labels, common.AggregateToEditLabelKey)
	require.NoError(t, directReader.Update(context.Background(), patchedCentralRole))

	require.NoError(t, cachedClient.Delete(context.Background(), sc2))
	require.NoError(t, cachedClient.Delete(context.Background(), central2))

	mon.CheckOnce(context.Background())

	assert.Equal(t, float64(0), testutil.ToFloat64(unsafeOLMRBACDetected.WithLabelValues(common.ResourceSecuredClusters)))
	assert.Equal(t, float64(0), testutil.ToFloat64(unsafeOLMRBACDetected.WithLabelValues(common.ResourceCentrals)))
	assert.Equal(t, float64(0), testutil.ToFloat64(taintedCRs.WithLabelValues(common.ResourceSecuredClusters)))
	assert.Equal(t, float64(0), testutil.ToFloat64(taintedCRs.WithLabelValues(common.ResourceCentrals)))
	assert.Equal(t, float64(0), testutil.ToFloat64(multipleSecuredClustersDetected))

	// Non-fatal condition cleared to False on both sc1 and central1.
	require.NoError(t, cachedClient.Get(context.Background(), ctrlClient.ObjectKeyFromObject(sc1), updatedSC1))
	cond = updatedSC1.GetCondition(platform.ConditionUnsafeOLMRoleAggregation)
	require.NotNil(t, cond)
	assert.Equal(t, platform.StatusFalse, cond.Status)
	assert.Equal(t, platform.ReasonOLMRoleAggregationDisabled, cond.Reason)

	require.NoError(t, cachedClient.Get(context.Background(), ctrlClient.ObjectKeyFromObject(central1), updatedCentral1))
	cCond = updatedCentral1.GetCondition(platform.ConditionUnsafeOLMRoleAggregation)
	require.NotNil(t, cCond)
	assert.Equal(t, platform.StatusFalse, cCond.Status)
	assert.Equal(t, platform.ReasonOLMRoleAggregationDisabled, cCond.Reason)
}
