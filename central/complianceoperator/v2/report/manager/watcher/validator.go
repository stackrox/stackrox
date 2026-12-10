package watcher

import (
	"context"
	"fmt"
	"strings"

	"github.com/pkg/errors"
	complianceIntegrationDS "github.com/stackrox/rox/central/complianceoperator/v2/integration/datastore"
	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/set"
)

// ValidateScanConfigResults returns a map with the clusters that failed to be scanned.
// The same *ScanConfigWatcherResults is shared by every snapshot subscribed to a run
// (e.g. a scheduled and an on-demand report) and is validated once per snapshot, so
// this function must not mutate it.
func ValidateScanConfigResults(ctx context.Context, results *ScanConfigWatcherResults, integrationDataStore complianceIntegrationDS.DataStore) (map[string]*report.FailedCluster, error) {
	failedClusters := make(map[string]*report.FailedCluster)
	errList := errorhelpers.NewErrorList("failed clusters")
	clustersWithResults := set.NewStringSet()
	clustersNotApplicable := set.NewStringSet()
	for _, scanResult := range results.ScanResults {
		if IsScanNotApplicable(scanResult.Scan) {
			// A completed not-applicable scan is a legitimate terminal outcome, not a
			// missing result. It is counted as received rather than removed from the
			// expected set, so a cluster with a not-applicable scan alongside one that
			// never reported is still flagged as partially covered below instead of
			// falling through to the all-not-applicable fallback.
			clustersNotApplicable.Add(scanResult.Scan.GetClusterId())
			continue
		}
		clustersWithResults.Add(scanResult.Scan.GetClusterId())
		failedClusterInfo, isInstallationError := ValidateScanResults(ctx, scanResult, integrationDataStore)
		if failedClusterInfo == nil {
			continue
		}
		errList.AddError(errors.New(fmt.Sprintf("scan %s failed in cluster %s", scanResult.Scan.GetScanName(), failedClusterInfo.ClusterId)))
		if previousFailedInfo, ok := failedClusters[failedClusterInfo.ClusterId]; ok && !isInstallationError {
			previousFailedInfo.Reasons = append(previousFailedInfo.Reasons, failedClusterInfo.Reasons...)
			previousFailedInfo.FailedScans = append(previousFailedInfo.FailedScans, failedClusterInfo.FailedScans...)
			continue
		}
		failedClusters[failedClusterInfo.ClusterId] = failedClusterInfo

	}
	// A cluster with some but not all of the expected scan results must not be reported as
	// successful: partial coverage produces a misleading report (e.g. one of three node scans
	// received). Scan keys are clusterID:scanID, and cluster IDs never contain a colon.
	// Not-applicable results count as received here (see the loop above), so this check runs
	// before the all-not-applicable fallback below and flags a cluster whose not-applicable
	// scan hides one that never reported.
	receivedPerCluster := make(map[string]int)
	for key := range results.ScanResults {
		receivedPerCluster[clusterIDFromScanKey(key)]++
	}
	expectedPerCluster := make(map[string]int)
	for key := range results.ExpectedScans {
		expectedPerCluster[clusterIDFromScanKey(key)]++
	}
	for clusterID, received := range receivedPerCluster {
		expected := expectedPerCluster[clusterID]
		if expected == 0 || received >= expected {
			continue
		}
		if _, alreadyFailed := failedClusters[clusterID]; alreadyFailed {
			continue
		}
		failedClusters[clusterID] = &report.FailedCluster{
			ClusterId: clusterID,
			Reasons:   []string{fmt.Sprintf(report.SCAN_RESULTS_INCOMPLETE_FMT, received, expected)},
		}
		errList.AddError(errors.New(fmt.Sprintf("cluster %s received %d of %d expected scan results", clusterID, received, expected)))
	}
	// If we have less results than the number of clusters*profiles in the scan configuration,
	// we need to add those missing clusters as failed clusters. *len(results.ScanConfig.GetProfiles())
	if len(results.ScanConfig.GetClusters()) > len(clustersWithResults) {
		for _, cluster := range results.ScanConfig.GetClusters() {
			if clustersWithResults.Contains(cluster.GetClusterId()) {
				continue
			}
			if _, alreadyFailed := failedClusters[cluster.GetClusterId()]; alreadyFailed {
				// The coverage check above flagged this cluster as partially covered (e.g.
				// a not-applicable scan alongside one that never reported); keep the more
				// precise reason instead of overwriting it with the blanket fallback.
				continue
			}
			if clustersNotApplicable.Contains(cluster.GetClusterId()) {
				failedClusters[cluster.GetClusterId()] = &report.FailedCluster{
					ClusterId: cluster.GetClusterId(),
					Reasons:   []string{report.SCAN_NOT_APPLICABLE},
				}
				errList.AddError(errors.New(fmt.Sprintf("cluster %s: all scans not applicable", cluster.GetClusterId())))
				continue
			}
			clusterInfo := ValidateClusterHealth(ctx, cluster.GetClusterId(), integrationDataStore)
			errList.AddError(errors.New(fmt.Sprintf("cluster %s failed", clusterInfo.ClusterId)))
			if len(clusterInfo.Reasons) == 0 {
				clusterInfo.Reasons = []string{report.INTERNAL_ERROR}
			}
			failedClusters[clusterInfo.ClusterId] = clusterInfo
		}
	}
	if results.Error != nil && errors.Is(results.Error, ErrScanConfigTimeout) {
		return failedClusters, report.ErrScanConfigWatcherTimeout
	}
	if results.Error != nil {
		return failedClusters, report.ErrScanWatchersFailed
	}
	if len(failedClusters) > 0 {
		return failedClusters, errList.ToError()
	}
	return failedClusters, nil
}

// clusterIDFromScanKey extracts the cluster ID from a clusterID:scanID scan key.
func clusterIDFromScanKey(key string) string {
	clusterID, _, _ := strings.Cut(key, ":")
	return clusterID
}

// ValidateScanResults if there are no errors in the scan results, it returns nil; otherwise it returns the failed cluster information
func ValidateScanResults(ctx context.Context, results *ScanWatcherResults, integrationDataStore complianceIntegrationDS.DataStore) (failedCluster *report.FailedCluster, isInstallationError bool) {
	if results.Error == nil {
		return nil, false
	}
	ret := ValidateClusterHealth(ctx, results.Scan.GetClusterId(), integrationDataStore)
	if len(ret.Reasons) > 0 {
		return ret, true
	}
	ret.FailedScans = []*storage.ComplianceOperatorScanV2{results.Scan}
	if errors.Is(results.Error, ErrScanRemoved) {
		ret.Reasons = []string{fmt.Sprintf(report.SCAN_REMOVED_FMT, results.Scan.GetScanName())}
		return ret, false
	}
	if checkContextIsDone(results.SensorCtx) {
		ret.Reasons = []string{fmt.Sprintf(report.SCAN_TIMEOUT_SENSOR_DISCONNECTED_FMT, results.Scan.GetScanName())}
		return ret, false
	}
	if errors.Is(results.Error, ErrScanTimeout) {
		ret.Reasons = []string{fmt.Sprintf(report.SCAN_TIMEOUT_FMT, results.Scan.GetScanName())}
		return ret, false
	}
	ret.Reasons = []string{report.INTERNAL_ERROR}
	return ret, false
}

// ValidateClusterHealth returns the health status of the Compliance Operator Integration
func ValidateClusterHealth(ctx context.Context, clusterID string, integrationDataStore complianceIntegrationDS.DataStore) *report.FailedCluster {
	ret := &report.FailedCluster{
		ClusterId: clusterID,
	}
	coStatus, err := IsComplianceOperatorHealthy(ctx, clusterID, integrationDataStore)
	if errors.Is(err, ErrComplianceOperatorIntegrationDataStore) || errors.Is(err, ErrComplianceOperatorIntegrationZeroIntegrations) {
		ret.Reasons = []string{report.INTERNAL_ERROR}
		return ret
	}
	if errors.Is(err, ErrComplianceOperatorNotInstalled) {
		ret.Reasons = []string{report.COMPLIANCE_NOT_INSTALLED}
		return ret
	}
	ret.OperatorVersion = coStatus.GetVersion()
	if errors.Is(err, ErrComplianceOperatorVersion) {
		ret.Reasons = []string{report.COMPLIANCE_VERSION_ERROR}
		return ret
	}
	return ret
}

func checkContextIsDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
	}
	return false
}
