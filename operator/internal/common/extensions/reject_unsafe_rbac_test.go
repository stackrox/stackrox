package extensions

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestRejectUnsafeRBAC(t *testing.T) {
	taintedStatus := map[string]interface{}{
		"conditions": []interface{}{
			map[string]interface{}{
				"type":   taintedConditionType,
				"status": string(metav1.ConditionTrue),
				"reason": taintedConditionReason,
			},
		},
	}
	reconciledStatus := map[string]interface{}{
		"productVersion": "5.0.0",
	}
	unsafeEdit := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "edit"},
		Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{"platform.stackrox.io"},
			Resources: []string{"securedclusters"},
			Verbs:     []string{"create"},
		}},
	}

	tests := map[string]struct {
		status       map[string]interface{}
		deleting     bool
		roles        []ctrlClient.Object
		lookupErr    error
		wantErr      bool
		wantTerminal bool
		wantLookup   bool
		wantTainted  bool
	}{
		"deleting tainted resource": {
			status:   taintedStatus,
			deleting: true,
		},
		"deleting new resource with unsafe RBAC": {
			deleting: true,
			roles:    []ctrlClient.Object{unsafeEdit},
		},
		"tainted resource": {
			status:       taintedStatus,
			wantErr:      true,
			wantTerminal: true,
		},
		"already reconciled resource": {
			status: reconciledStatus,
			roles:  []ctrlClient.Object{unsafeEdit},
		},
		"new resource with safe RBAC": {
			wantLookup: true,
		},
		"new resource with unsafe RBAC": {
			roles:       []ctrlClient.Object{unsafeEdit},
			wantErr:     true,
			wantLookup:  true,
			wantTainted: true,
		},
		"new resource with failed lookup": {
			lookupErr:   assert.AnError,
			wantErr:     true,
			wantLookup:  true,
			wantTainted: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			u := &unstructured.Unstructured{Object: map[string]interface{}{}}
			if tt.status != nil {
				u.Object["status"] = tt.status
			}
			if tt.deleting {
				u.SetDeletionTimestamp(&metav1.Time{Time: time.Now()})
			}

			lookedUp := false
			sch := runtime.NewScheme()
			require.NoError(t, rbacv1.AddToScheme(sch))
			client := fake.NewClientBuilder().
				WithScheme(sch).
				WithObjects(tt.roles...).
				WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c ctrlClient.WithWatch, key ctrlClient.ObjectKey, obj ctrlClient.Object, opts ...ctrlClient.GetOption) error {
						lookedUp = true
						if tt.lookupErr != nil {
							return tt.lookupErr
						}
						return c.Get(ctx, key, obj, opts...)
					},
				}).
				Build()

			status := &unstructured.Unstructured{Object: map[string]interface{}{}}
			statusUpdater := func(f extensions.UpdateStatusFunc) { f(status) }

			recorder := events.NewFakeRecorder(1)
			err := rejectUnsafeRBAC(context.Background(), client, recorder, u, logr.Discard(), "securedclusters", statusUpdater)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			if tt.wantTerminal {
				assert.ErrorIs(t, err, reconcile.TerminalError(nil))
			} else {
				assert.NotErrorIs(t, err, reconcile.TerminalError(nil))
			}
			assert.Equal(t, tt.wantLookup, lookedUp, "RBAC lookup")
			tainted, _ := isTainted(&unstructured.Unstructured{Object: map[string]interface{}{"status": status.Object}})
			assert.Equal(t, tt.wantTainted, tainted, "taint set")
			if tt.wantTainted {
				require.Len(t, recorder.Events, 1)
				assert.Equal(t, "Warning UnsafeRBAC "+taintedConditionMessage, <-recorder.Events)
			} else {
				assert.Empty(t, recorder.Events)
			}
		})
	}
}

func Test_isTainted(t *testing.T) {
	tests := map[string]struct {
		u       *unstructured.Unstructured
		want    bool
		wantStr string
	}{
		"nil": {},
		"no status": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{},
			},
		},
		"no conditions": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{},
				},
			},
		},
		"empty conditions": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{},
					},
				},
			},
		},
		"no tainted cond": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type": "Ready",
							},
						},
					},
				},
			},
		},
		"tainted false": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":   "Tainted",
								"status": "False",
							},
						},
					},
				},
			},
		},
		"tainted with another reason": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":   "Tainted",
								"status": "True",
								"reason": "Other",
							},
						},
					},
				},
			},
		},
		"tainted with no message": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":   "Tainted",
								"status": "True",
								"reason": "UnsafeRBAC",
							},
						},
					},
				},
			},
			want:    true,
			wantStr: taintedConditionMessage,
		},
		"tainted with invalid message": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":    "Tainted",
								"status":  "True",
								"reason":  "UnsafeRBAC",
								"message": nil,
							},
						},
					},
				},
			},
			want:    true,
			wantStr: taintedConditionMessage,
		},
		"tainted with different message": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":    "Tainted",
								"status":  "True",
								"reason":  "UnsafeRBAC",
								"message": "Original message.",
							},
						},
					},
				},
			},
			want:    true,
			wantStr: "Original message.",
		},
		"tainted with current message": {
			u: &unstructured.Unstructured{
				Object: map[string]interface{}{
					"status": map[string]interface{}{
						"conditions": []interface{}{
							map[string]interface{}{
								"type":    "Tainted",
								"status":  "True",
								"reason":  "UnsafeRBAC",
								"message": taintedConditionMessage,
							},
						},
					},
				},
			},
			want:    true,
			wantStr: taintedConditionMessage,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, gotStr := isTainted(tt.u)
			assert.Equalf(t, tt.want, got, "isTainted(%v)", tt.u)
			assert.Equalf(t, tt.wantStr, gotStr, "isTainted(%v)", tt.u)
		})
	}
}
