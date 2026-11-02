package extensions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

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
