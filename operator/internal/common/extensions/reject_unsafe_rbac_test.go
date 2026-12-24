package extensions

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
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
	activationTime := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	const policyName = "rhacs-require-cluster-privileges"

	tests := map[string]struct {
		status        map[string]interface{}
		deleting      bool
		created       time.Time
		roles         []ctrlClient.Object
		lookupErr     error
		policyReadErr error
		wantErr       bool
		wantTerminal  bool
		wantLookup    bool
		wantTainted   bool
		wantMessage   string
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
		"unsafe RBAC and resource created at activation time": {
			created:     activationTime,
			roles:       []ctrlClient.Object{unsafeEdit},
			wantErr:     true,
			wantLookup:  true,
			wantTainted: true,
			wantMessage: "The operator stopped this deployment because it couldn't verify that the account " +
				"that created this resource had the required cluster-wide permissions. " +
				"Delete and recreate the resource from a trusted manifest after 2026-12-17T12:00:00Z. " +
				"For RHACS-specific instructions, see https://access.redhat.com/kb/7151037.",
		},
		"unsafe RBAC and resource created after activation time": {
			created: activationTime.Add(time.Second),
			roles:   []ctrlClient.Object{unsafeEdit},
		},
		"unsafe RBAC and admission policy API unavailable": {
			created:       activationTime.Add(time.Second),
			roles:         []ctrlClient.Object{unsafeEdit},
			policyReadErr: &meta.NoKindMatchError{GroupKind: admissionv1.SchemeGroupVersion.WithKind("ValidatingAdmissionPolicy").GroupKind()},
			wantErr:       true,
			wantLookup:    true,
			wantTainted:   true,
		},
		"unsafe RBAC and admission policy read failed": {
			created:       activationTime.Add(time.Second),
			roles:         []ctrlClient.Object{unsafeEdit},
			policyReadErr: assert.AnError,
			wantErr:       true,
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
			require.NoError(t, admissionv1.AddToScheme(sch))
			objects := tt.roles
			if !tt.created.IsZero() {
				u.SetCreationTimestamp(metav1.NewTime(tt.created))
				objects = append(objects,
					&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{
						Name: policyName, UID: "policy", Generation: 1,
					}},
					&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{
						Name: policyName, UID: "binding", Generation: 1,
						Annotations: map[string]string{
							"platform.stackrox.io/admission-policy-activation": `{"policy":"policy/1","binding":"binding/1","after":"2026-12-17T12:00:00Z"}`,
						},
					}},
				)
			}
			client := fake.NewClientBuilder().
				WithScheme(sch).
				WithObjects(objects...).
				WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c ctrlClient.WithWatch, key ctrlClient.ObjectKey, obj ctrlClient.Object, opts ...ctrlClient.GetOption) error {
						switch obj.(type) {
						case *admissionv1.ValidatingAdmissionPolicy:
							if tt.policyReadErr != nil {
								return tt.policyReadErr
							}
						case *rbacv1.ClusterRole:
							lookedUp = true
							if tt.lookupErr != nil {
								return tt.lookupErr
							}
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
			tainted, message := isTainted(&unstructured.Unstructured{Object: map[string]interface{}{"status": status.Object}})
			assert.Equal(t, tt.wantTainted, tainted, "taint set")
			if tt.wantTainted {
				require.Len(t, recorder.Events, 1)
				wantMessage := tt.wantMessage
				if wantMessage == "" {
					wantMessage = taintedConditionMessage
				}
				assert.Equal(t, wantMessage, message)
				assert.Equal(t, "Warning UnsafeRBAC "+wantMessage, <-recorder.Events)
			} else {
				assert.Empty(t, recorder.Events)
			}
		})
	}
}

func TestClearTaint(t *testing.T) {
	taintedCond := func() map[string]interface{} {
		return map[string]interface{}{
			"type":   taintedConditionType,
			"status": string(metav1.ConditionTrue),
			"reason": taintedConditionReason,
		}
	}
	deployedCond := func() map[string]interface{} {
		return map[string]interface{}{
			"type":   "Deployed",
			"status": string(metav1.ConditionTrue),
		}
	}
	otherReasonCond := func() map[string]interface{} {
		return map[string]interface{}{
			"type":   taintedConditionType,
			"status": string(metav1.ConditionTrue),
			"reason": "Other",
		}
	}
	statusWith := func(conds ...func() map[string]interface{}) map[string]interface{} {
		list := make([]interface{}, 0, len(conds))
		for _, cond := range conds {
			list = append(list, cond())
		}
		return map[string]interface{}{"conditions": list}
	}

	tests := map[string]struct {
		conds     []func() map[string]interface{}
		deleting  bool
		wantClear bool     // whether the extension removes the Tainted condition
		wantTypes []string // condition types remaining after the extension runs
	}{
		"tainted resource": {
			conds:     []func() map[string]interface{}{taintedCond},
			wantClear: true,
		},
		"tainted resource with other conditions": {
			conds:     []func() map[string]interface{}{deployedCond, taintedCond},
			wantClear: true,
			wantTypes: []string{"Deployed"},
		},
		"deleting tainted resource": {
			conds:     []func() map[string]interface{}{taintedCond},
			deleting:  true,
			wantTypes: []string{taintedConditionType},
		},
		"resource without status": {},
		"untainted resource": {
			conds:     []func() map[string]interface{}{deployedCond},
			wantTypes: []string{"Deployed"},
		},
		"taint with another reason": {
			conds:     []func() map[string]interface{}{otherReasonCond},
			wantTypes: []string{taintedConditionType},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv(envIgnoreUnsafeRBAC, "true")

			u := &unstructured.Unstructured{Object: map[string]interface{}{}}
			if tt.conds != nil {
				u.Object["status"] = statusWith(tt.conds...)
			}
			if tt.deleting {
				u.SetDeletionTimestamp(&metav1.Time{Time: time.Now()})
			}

			status := &unstructured.Unstructured{Object: map[string]interface{}{}}
			if tt.conds != nil {
				status.Object = statusWith(tt.conds...)
			}
			statusUpdater := func(f extensions.UpdateStatusFunc) { f(status) }

			recorder := events.NewFakeRecorder(1)
			ext := RejectUnsafeRBAC(nil, recorder, "securedclusters")
			assert.NoError(t, ext(t.Context(), u, statusUpdater, logr.Discard()))

			var gotTypes []string
			conds, found, err := unstructured.NestedSlice(status.Object, "conditions")
			require.NoError(t, err)
			if found {
				for _, cond := range conds {
					condObj, ok := cond.(map[string]interface{})
					require.True(t, ok)
					gotTypes = append(gotTypes, condObj["type"].(string))
				}
			}
			assert.Equal(t, tt.wantTypes, gotTypes, "condition types after run")
			if tt.wantClear {
				require.Len(t, recorder.Events, 1)
				assert.Equal(t, "Normal UnsafeRBACIgnored "+unsafeRBACIgnoredMessage, <-recorder.Events)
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
