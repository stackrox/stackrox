// Package compliancemc holds the pure comparison logic the multi-cluster
// compliance e2e test (build tag compliance_multicluster) uses to verify
// Central's per-cluster check results are attributed to the cluster that
// produced them. Plain package, no e2e build tag, so the repo's standard
// unit-test invocation runs its tests (same pattern as tests/k8sutil).
package compliancemc

import (
	"fmt"
	"slices"

	complianceoperatorv1 "github.com/ComplianceAsCode/compliance-operator/pkg/apis/compliance/v1alpha1"
	v2 "github.com/stackrox/rox/generated/api/v2"
)

type CentralRow struct {
	ClusterID string
	CheckUID  string
	Status    v2.ComplianceCheckStatus
}

// NormalizeCOStatus maps a CO check status to the v2 status Central reports
// for the same check. Kept in lockstep with the production converters, which
// do not agree on unknown statuses: sensor maps the seven real statuses
// one-to-one and drops the rest, central's storage-to-v2 converter reports
// the leftovers as MANUAL.
func NormalizeCOStatus(status complianceoperatorv1.ComplianceCheckStatus) v2.ComplianceCheckStatus {
	switch status {
	case complianceoperatorv1.CheckResultPass:
		return v2.ComplianceCheckStatus_PASS
	case complianceoperatorv1.CheckResultFail:
		return v2.ComplianceCheckStatus_FAIL
	case complianceoperatorv1.CheckResultInfo:
		return v2.ComplianceCheckStatus_INFO
	case complianceoperatorv1.CheckResultManual:
		return v2.ComplianceCheckStatus_MANUAL
	case complianceoperatorv1.CheckResultError:
		return v2.ComplianceCheckStatus_ERROR
	case complianceoperatorv1.CheckResultNotApplicable:
		return v2.ComplianceCheckStatus_NOT_APPLICABLE
	case complianceoperatorv1.CheckResultInconsistent:
		return v2.ComplianceCheckStatus_INCONSISTENT
	default:
		return v2.ComplianceCheckStatus_MANUAL
	}
}

// CompareCheckResults returns nil when Central's rows attribute each
// cluster's results to exactly that cluster -- same check UIDs with the same
// statuses per cluster ID, no duplicate rows, no rows for cluster IDs
// outside expected -- and one human-readable line per mismatch otherwise.
func CompareCheckResults(expected map[string]map[string]complianceoperatorv1.ComplianceCheckStatus, central []CentralRow) []string {
	centralByCluster := make(map[string]map[string]v2.ComplianceCheckStatus, len(expected))
	var mismatches []string
	for _, row := range central {
		if _, staged := expected[row.ClusterID]; !staged {
			mismatches = append(mismatches, fmt.Sprintf(
				"cluster id %s: Central reports check uid %s (%s) but that cluster is not part of this scan",
				row.ClusterID, row.CheckUID, row.Status))
			continue
		}
		if centralByCluster[row.ClusterID] == nil {
			centralByCluster[row.ClusterID] = make(map[string]v2.ComplianceCheckStatus)
		}
		if _, dup := centralByCluster[row.ClusterID][row.CheckUID]; dup {
			mismatches = append(mismatches, fmt.Sprintf(
				"cluster id %s: duplicate Central rows for check uid %s", row.ClusterID, row.CheckUID))
			continue
		}
		centralByCluster[row.ClusterID][row.CheckUID] = row.Status
	}
	for clusterID, expectedChecks := range expected {
		centralChecks := centralByCluster[clusterID]
		for uid, coStatus := range expectedChecks {
			centralStatus, ok := centralChecks[uid]
			if !ok {
				mismatches = append(mismatches, fmt.Sprintf(
					"cluster id %s: Central is missing the result for check uid %s (cluster's Compliance Operator reports %s)",
					clusterID, uid, NormalizeCOStatus(coStatus)))
				continue
			}
			if centralStatus != NormalizeCOStatus(coStatus) {
				mismatches = append(mismatches, fmt.Sprintf(
					"cluster id %s: check uid %s: Central reports %s, the cluster's Compliance Operator reports %s",
					clusterID, uid, centralStatus, NormalizeCOStatus(coStatus)))
			}
		}
		for uid, status := range centralChecks {
			if _, expectedUID := expectedChecks[uid]; !expectedUID {
				mismatches = append(mismatches, fmt.Sprintf(
					"cluster id %s: Central reports check uid %s (%s) which the cluster's Compliance Operator does not have",
					clusterID, uid, status))
			}
		}
	}
	slices.Sort(mismatches)
	return mismatches
}
