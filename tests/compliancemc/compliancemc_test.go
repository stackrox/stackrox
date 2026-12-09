//go:build test && !test_e2e && !test_e2e_vm

package compliancemc

import (
	"strings"
	"testing"

	complianceoperatorv1 "github.com/ComplianceAsCode/compliance-operator/pkg/apis/compliance/v1alpha1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stretchr/testify/assert"
)

// Two clusters running the same profile: identical check names and statuses,
// different check UIDs -- the realistic multi-cluster fan-out shape, and the
// shape a copied or swapped result set must fail on.
var (
	clusterA = map[string]complianceoperatorv1.ComplianceCheckStatus{
		"uid-a1": complianceoperatorv1.CheckResultPass,
		"uid-a2": complianceoperatorv1.CheckResultFail,
	}
	clusterB = map[string]complianceoperatorv1.ComplianceCheckStatus{
		"uid-b1": complianceoperatorv1.CheckResultPass,
		"uid-b2": complianceoperatorv1.CheckResultNotApplicable,
	}
)

func rowsFor(clusterID string, checks map[string]complianceoperatorv1.ComplianceCheckStatus) []CentralRow {
	rows := make([]CentralRow, 0, len(checks))
	for uid, status := range checks {
		rows = append(rows, CentralRow{ClusterID: clusterID, CheckUID: uid, Status: NormalizeCOStatus(status)})
	}
	return rows
}

func TestCompareCheckResults(t *testing.T) {
	cases := map[string]struct {
		expected map[string]map[string]complianceoperatorv1.ComplianceCheckStatus
		central  []CentralRow
		// want holds substrings that must appear in the mismatches; empty
		// means the comparison must pass with no mismatches.
		want []string
	}{
		"identical checks correctly attributed pass": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA, "B": clusterB},
			central:  append(rowsFor("A", clusterA), rowsFor("B", clusterB)...),
		},
		"swapped result sets fail": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA, "B": clusterB},
			central:  append(rowsFor("A", clusterB), rowsFor("B", clusterA)...),
			want:     []string{"missing the result for check uid uid-a1", "does not have", "missing the result for check uid uid-b2"},
		},
		"one result set copied to both clusters fails": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA, "B": clusterB},
			central:  append(rowsFor("A", clusterA), rowsFor("B", clusterA)...),
			want:     []string{"missing the result for check uid uid-b1", "missing the result for check uid uid-b2", "does not have"},
		},
		"duplicate rows fail": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA},
			central:  append(rowsFor("A", clusterA), CentralRow{ClusterID: "A", CheckUID: "uid-a1", Status: v2.ComplianceCheckStatus_PASS}),
			want:     []string{"duplicate Central rows for check uid uid-a1"},
		},
		"rows for unstaged clusters fail": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA},
			central: append(rowsFor("A", clusterA),
				CentralRow{ClusterID: "unstaged", CheckUID: "uid-x", Status: v2.ComplianceCheckStatus_PASS}),
			want: []string{"unstaged"},
		},
		"status mismatch fails": {
			expected: map[string]map[string]complianceoperatorv1.ComplianceCheckStatus{"A": clusterA},
			central: []CentralRow{
				{ClusterID: "A", CheckUID: "uid-a1", Status: v2.ComplianceCheckStatus_FAIL},
				{ClusterID: "A", CheckUID: "uid-a2", Status: v2.ComplianceCheckStatus_FAIL},
			},
			want: []string{"check uid uid-a1: Central reports FAIL, the cluster's Compliance Operator reports PASS"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mismatches := CompareCheckResults(tc.expected, tc.central)
			if len(tc.want) == 0 {
				assert.Empty(t, mismatches)
				return
			}
			joined := strings.Join(mismatches, "\n")
			assert.NotEmpty(t, mismatches)
			for _, want := range tc.want {
				assert.Contains(t, joined, want)
			}
		})
	}
}

func TestNormalizeCOStatus(t *testing.T) {
	cases := map[complianceoperatorv1.ComplianceCheckStatus]v2.ComplianceCheckStatus{
		complianceoperatorv1.CheckResultPass:          v2.ComplianceCheckStatus_PASS,
		complianceoperatorv1.CheckResultFail:          v2.ComplianceCheckStatus_FAIL,
		complianceoperatorv1.CheckResultInfo:          v2.ComplianceCheckStatus_INFO,
		complianceoperatorv1.CheckResultManual:        v2.ComplianceCheckStatus_MANUAL,
		complianceoperatorv1.CheckResultError:         v2.ComplianceCheckStatus_ERROR,
		complianceoperatorv1.CheckResultNotApplicable: v2.ComplianceCheckStatus_NOT_APPLICABLE,
		complianceoperatorv1.CheckResultInconsistent:  v2.ComplianceCheckStatus_INCONSISTENT,
		// Unknown statuses end up reported as MANUAL by the pipeline
		// (sensor drops them to UNSET, central's converter defaults to MANUAL).
		complianceoperatorv1.CheckResultNoResult: v2.ComplianceCheckStatus_MANUAL,
		"PENDING":                                v2.ComplianceCheckStatus_MANUAL,
	}
	for coStatus, want := range cases {
		assert.Equalf(t, want, NormalizeCOStatus(coStatus), "normalizing CO status %q", coStatus)
	}
}
