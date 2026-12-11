package extensions

import (
	"context"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestRejectUnsafeRBACExtension(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(sch))
	require.NoError(t, platform.AddToScheme(sch))

	makeRole := func(name, resource string, aggregated bool) *rbacv1.ClusterRole {
		labels := map[string]string{common.OLMManagedLabelKey: "true"}
		if aggregated {
			labels[common.AggregateToEditLabelKey] = "true"
		}
		return &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{"platform.stackrox.io"},
				Resources: []string{resource},
				Verbs:     []string{"create", "update", "patch", "delete"},
			}},
		}
	}

	unsafeSCRole := makeRole("securedclusters.platform.stackrox.io-v1alpha1-edit", "securedclusters", true)
	patchedSCRole := makeRole("securedclusters.platform.stackrox.io-v1alpha1-edit", "securedclusters", false)
	unsafeCentralRole := makeRole("centrals.platform.stackrox.io-v1alpha1-edit", "centrals", true)

	makeCR := func(gvk schema.GroupVersionKind, productVersion string, tainted, deleting bool) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace("tenant-a")
		u.SetName("rogue-cr")
		if deleting {
			now := metav1.Now()
			u.SetDeletionTimestamp(&now)
		}
		if productVersion != "" {
			require.NoError(t, unstructured.SetNestedField(u.Object, productVersion, "status", "productVersion"))
		}
		if tainted {
			require.NoError(t, unstructured.SetNestedSlice(u.Object, []interface{}{
				map[string]interface{}{
					"type":    string(platform.ConditionTainted),
					"status":  string(metav1.ConditionTrue),
					"reason":  string(platform.ReasonUnsafeRBAC),
					"message": "previously tainted",
				},
			}, "status", "conditions"))
		}
		return u
	}

	tests := map[string]struct {
		resource     string
		target       *unstructured.Unstructured
		objects      []ctrlClient.Object
		listErr      error
		ignoreEnv    bool
		wantErr      bool
		wantTerminal bool
		wantTainted  bool
		wantEvent    bool
	}{
		"new Central CR with unsafe OLM aggregation labels is tainted and rejected with TerminalError": {
			resource:     common.ResourceCentrals,
			target:       makeCR(platform.CentralGVK, "", false, false),
			objects:      []ctrlClient.Object{unsafeCentralRole},
			wantErr:      true,
			wantTerminal: true,
			wantTainted:  true,
			wantEvent:    true,
		},
		"new Central CR is not blocked when only SecuredCluster aggregation is active": {
			resource: common.ResourceCentrals,
			target:   makeCR(platform.CentralGVK, "", false, false),
			objects:  []ctrlClient.Object{unsafeSCRole},
		},
		"new CR on patched cluster (ClusterRole exists without aggregate labels) is allowed": {
			target:  makeCR(platform.SecuredClusterGVK, "", false, false),
			objects: []ctrlClient.Object{patchedSCRole},
		},
		"new CR with unsafe OLM aggregation labels is tainted and rejected with TerminalError": {
			target:       makeCR(platform.SecuredClusterGVK, "", false, false),
			objects:      []ctrlClient.Object{unsafeSCRole},
			wantErr:      true,
			wantTerminal: true,
			wantTainted:  true,
			wantEvent:    true,
		},
		"already tainted CR stays blocked even after OLM aggregation is disabled (upgrade-race)": {
			target:       makeCR(platform.SecuredClusterGVK, "", true, false),
			objects:      []ctrlClient.Object{patchedSCRole},
			wantErr:      true,
			wantTerminal: true,
		},
		"deleting a tainted CR is allowed so uninstall finalizer can be removed": {
			target:  makeCR(platform.SecuredClusterGVK, "", true, true),
			objects: []ctrlClient.Object{unsafeSCRole},
		},
		"transient API error fails closed with retryable error and does not taint": {
			target:  makeCR(platform.SecuredClusterGVK, "", false, false),
			listErr: errors.New("apiserver timeout"),
			wantErr: true,
		},
		"already reconciled CR is never blocked even when unsafe labels exist": {
			target:  makeCR(platform.SecuredClusterGVK, "4.10.0", false, false),
			objects: []ctrlClient.Object{unsafeSCRole},
		},
		"IGNORE_UNSAFE_RBAC=true bypasses rejection": {
			target:    makeCR(platform.SecuredClusterGVK, "", false, false),
			objects:   []ctrlClient.Object{unsafeSCRole},
			ignoreEnv: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if tc.ignoreEnv {
				t.Setenv("IGNORE_UNSAFE_RBAC", "true")
			}

			builder := fake.NewClientBuilder().WithScheme(sch).WithObjects(tc.objects...)
			if tc.listErr != nil {
				builder = builder.WithInterceptorFuncs(interceptor.Funcs{
					List: func(_ context.Context, _ ctrlClient.WithWatch, _ ctrlClient.ObjectList, _ ...ctrlClient.ListOption) error {
						return tc.listErr
					},
				})
			}
			client := builder.Build()
			recorder := events.NewFakeRecorder(5)
			statusObj := &unstructured.Unstructured{Object: map[string]interface{}{}}

			resource := tc.resource
			if resource == "" {
				resource = common.ResourceSecuredClusters
			}
			err := RejectUnsafeRBACExtension(client, recorder, resource)(
				context.Background(), tc.target, func(fn extensions.UpdateStatusFunc) { fn(statusObj) }, logr.Discard(),
			)
			if tc.wantErr {
				require.Error(t, err)
				if tc.wantTerminal {
					assert.ErrorIs(t, err, reconcile.TerminalError(nil))
				} else {
					assert.NotErrorIs(t, err, reconcile.TerminalError(nil))
				}
			} else {
				require.NoError(t, err)
			}

			cond := utils.FindStatusCondition(statusObj.Object, string(platform.ConditionTainted), "conditions")
			if tc.wantTainted {
				require.NotNil(t, cond)
				assert.Equal(t, metav1.ConditionTrue, cond.Status)
				assert.Equal(t, string(platform.ReasonUnsafeRBAC), cond.Reason)
			} else {
				assert.Nil(t, cond)
			}

			if tc.wantEvent {
				require.Len(t, recorder.Events, 1)
				assert.Contains(t, <-recorder.Events, string(platform.ReasonUnsafeRBAC))
			} else {
				assert.Empty(t, recorder.Events)
			}
		})
	}
}
