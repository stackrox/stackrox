package extensions

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	ctrlReconcile "sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestVerifySingletonSecuredCluster(t *testing.T) {
	sch := runtime.NewScheme()
	require.NoError(t, platform.AddToScheme(sch))

	makeUnstructuredSC := func(ns, name string, uid types.UID, productVersion string, deleting, hadViolation bool) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(platform.SecuredClusterGVK)
		u.SetNamespace(ns)
		u.SetName(name)
		u.SetUID(uid)
		if deleting {
			now := metav1.Now()
			u.SetDeletionTimestamp(&now)
		}
		if productVersion != "" {
			require.NoError(t, unstructured.SetNestedField(u.Object, productVersion, "status", "productVersion"))
		}
		if hadViolation {
			require.NoError(t, unstructured.SetNestedSlice(u.Object, []interface{}{
				map[string]interface{}{
					"type":   string(platform.ConditionSingletonViolation),
					"status": string(metav1.ConditionTrue),
					"reason": string(platform.ReasonMultipleSecuredClustersNotAllowed),
				},
			}, "status", "conditions"))
		}
		return u
	}

	makeTypedSC := func(ns, name string, uid types.UID) *platform.SecuredCluster {
		return &platform.SecuredCluster{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: uid}}
	}

	tests := map[string]struct {
		target         *unstructured.Unstructured
		existing       []ctrlClient.Object
		allowMultiple  bool
		wantErr        bool
		wantEvent      bool
		wantCondStatus metav1.ConditionStatus
	}{
		"single brand-new SecuredCluster is allowed": {
			target:   makeUnstructuredSC("stackrox", "stackrox-secured-cluster-services", "uid-1", "", false, false),
			existing: []ctrlClient.Object{makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1")},
		},
		"second brand-new SecuredCluster in another namespace is rejected": {
			target: makeUnstructuredSC("tenant-a", "rogue-sc", "uid-2", "", false, false),
			existing: []ctrlClient.Object{
				makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1"),
				makeTypedSC("tenant-a", "rogue-sc", "uid-2"),
			},
			wantErr:        true,
			wantEvent:      true,
			wantCondStatus: metav1.ConditionTrue,
		},
		"previously rejected SecuredCluster clears SingletonViolation to False once conflict resolves": {
			target:         makeUnstructuredSC("tenant-a", "recovered-sc", "uid-2", "", false, true),
			existing:       []ctrlClient.Object{makeTypedSC("tenant-a", "recovered-sc", "uid-2")},
			wantCondStatus: metav1.ConditionFalse,
		},
		"already reconciled SecuredCluster is never disrupted": {
			target: makeUnstructuredSC("stackrox", "stackrox-secured-cluster-services", "uid-1", "4.10.0", false, false),
			existing: []ctrlClient.Object{
				makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1"),
				makeTypedSC("tenant-a", "rogue-sc", "uid-2"),
			},
		},
		"deleting duplicate SecuredCluster is allowed so finalizer can be removed": {
			target: makeUnstructuredSC("tenant-a", "rogue-sc", "uid-2", "", true, false),
			existing: []ctrlClient.Object{
				makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1"),
				makeTypedSC("tenant-a", "rogue-sc", "uid-2"),
			},
		},
		"ALLOW_MULTIPLE_SECURED_CLUSTERS=true bypasses check and clears prior violation": {
			target: makeUnstructuredSC("tenant-a", "second-sc", "uid-2", "", false, true),
			existing: []ctrlClient.Object{
				makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1"),
				makeTypedSC("tenant-a", "second-sc", "uid-2"),
			},
			allowMultiple:  true,
			wantCondStatus: metav1.ConditionFalse,
		},
		"already-reconciled SecuredCluster preempts newer-or-older unreconciled duplicate": {
			target: makeUnstructuredSC("a-tenant", "rogue-sc", "uid-2", "", false, false),
			existing: []ctrlClient.Object{
				func() *platform.SecuredCluster {
					sc := makeTypedSC("stackrox", "stackrox-secured-cluster-services", "uid-1")
					sc.CreationTimestamp = metav1.NewTime(time.Unix(200, 0))
					sc.Status.ProductVersion = "4.10.0"
					return sc
				}(),
				makeTypedSC("a-tenant", "rogue-sc", "uid-2"),
			},
			wantErr:        true,
			wantEvent:      true,
			wantCondStatus: metav1.ConditionTrue,
		},
		"earlier unreconciled SecuredCluster is not blocked by later unreconciled duplicate": {
			target: func() *unstructured.Unstructured {
				u := makeUnstructuredSC("z-stackrox", "stackrox-secured-cluster-services", "uid-1", "", false, false)
				u.SetCreationTimestamp(metav1.NewTime(time.Unix(100, 0)))
				return u
			}(),
			existing: []ctrlClient.Object{
				func() *platform.SecuredCluster {
					sc := makeTypedSC("z-stackrox", "stackrox-secured-cluster-services", "uid-1")
					sc.CreationTimestamp = metav1.NewTime(time.Unix(100, 0))
					return sc
				}(),
				func() *platform.SecuredCluster {
					sc := makeTypedSC("a-tenant", "later-duplicate", "uid-2")
					sc.CreationTimestamp = metav1.NewTime(time.Unix(105, 0))
					return sc
				}(),
			},
		},
		"tainted unreconciled SecuredCluster does not block clean unreconciled SecuredCluster": {
			target: func() *unstructured.Unstructured {
				u := makeUnstructuredSC("stackrox", "stackrox-secured-cluster-services", "uid-2", "", false, false)
				u.SetCreationTimestamp(metav1.NewTime(time.Unix(200, 0)))
				return u
			}(),
			existing: []ctrlClient.Object{
				func() *platform.SecuredCluster {
					sc := makeTypedSC("a-tenant", "tainted-rogue", "uid-1")
					sc.CreationTimestamp = metav1.NewTime(time.Unix(100, 0))
					sc.SetCondition(platform.StackRoxCondition{
						Type:   platform.ConditionTainted,
						Status: platform.StatusTrue,
						Reason: platform.ReasonUnsafeRBAC,
					})
					return sc
				}(),
			},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if tc.allowMultiple {
				t.Setenv("ALLOW_MULTIPLE_SECURED_CLUSTERS", "true")
			}

			client := fake.NewClientBuilder().WithScheme(sch).WithObjects(tc.existing...).Build()
			recorder := events.NewFakeRecorder(5)
			statusObj := &unstructured.Unstructured{Object: map[string]interface{}{}}

			err := VerifySingletonSecuredCluster(client, recorder)(
				context.Background(), tc.target, func(fn extensions.UpdateStatusFunc) { fn(statusObj) }, logr.Discard(),
			)
			if tc.wantErr {
				require.Error(t, err)
				assert.NotErrorIs(t, err, ctrlReconcile.TerminalError(nil))
				assert.Contains(t, err.Error(), "stackrox/stackrox-secured-cluster-services")
			} else {
				require.NoError(t, err)
			}

			if tc.wantEvent {
				require.Len(t, recorder.Events, 1)
				assert.Contains(t, <-recorder.Events, string(platform.ReasonMultipleSecuredClustersNotAllowed))
			} else {
				assert.Empty(t, recorder.Events)
			}

			cond := utils.FindStatusCondition(statusObj.Object, string(platform.ConditionSingletonViolation), "conditions")
			if tc.wantCondStatus == "" {
				assert.Nil(t, cond)
			} else {
				require.NotNil(t, cond)
				assert.Equal(t, tc.wantCondStatus, cond.Status)
			}
		})
	}
}
