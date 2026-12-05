package scheduler

import (
	"context"
	"fmt"
	"time"

	co "github.com/ComplianceAsCode/compliance-operator/pkg/apis/compliance/v1alpha1"
	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/central/complianceoperator/v2/report/manager/watcher"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/search"
)

const (
	// scanPhaseDone is the compliance operator's terminal scan phase; scans in any other phase
	// (PENDING, LAUNCHING, RUNNING, AGGREGATING) are still in flight. The phase is transported
	// as a raw string from the operator's ComplianceScanStatusPhase.
	scanPhaseDone = "DONE"

	// auditFreshnessTolerance absorbs compliance operator trigger jitter and clock skew between
	// the cluster and Central when classifying a scan's start time against the cycle cutoff.
	// The report schedule delay is the primary buffer: by the time the report fires, the
	// cycle's scans have long since started.
	auditFreshnessTolerance = 15 * time.Minute
)

type expectationAudit struct {
	failedClusters     map[string]*report.FailedCluster
	hasSuccessfulScans bool
}

// auditExpectations is the decoupled reporting redesign's failure accounting (see
// compliance-report-partial-cycles.md, proposal 1): it replaces the report manager's
// wait-set-timeout accounting with an explicit, datastore-driven one. Every scan of the scan
// configuration, per cluster, is classified against the expected scan cycle:
//
//   - fresh: started within the current cycle and finished
//   - unfinished: still running at report time, after the settler's bounded wait
//   - overdue: has not started within the current cycle
//
// Clusters of the configuration without any scans at all are overdue as a whole, which keeps
// the "all sensors down" failure mode visible. The output feeds the existing labeling: a
// failures make the report PARTIAL if any applicable scan succeeded, otherwise FAILURE.
//
// Without a cycle anchor we can still verify completion and result counts; only the
// age check needs a schedule.
func (m *managerImpl) auditExpectations(ctx context.Context, scanConfig *storage.ComplianceOperatorScanConfigurationV2, cycleStart time.Time) (expectationAudit, error) {
	clusters := scanConfig.GetClusters()
	if len(clusters) == 0 {
		return expectationAudit{}, nil
	}
	cutoff := cycleStart.Add(-auditFreshnessTolerance)

	// The scan universe is the same one the report content is assembled from: every scan
	// referencing the configuration, across its clusters.
	scans, err := m.scanDataStore.SearchScans(ctx, search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorScanConfigName, scanConfig.GetScanConfigName()).
		ProtoQuery())
	if err != nil {
		return expectationAudit{}, fmt.Errorf("listing scans for expectation audit: %w", err)
	}
	scansByCluster := make(map[string][]*storage.ComplianceOperatorScanV2, len(clusters))
	for _, scan := range scans {
		scansByCluster[scan.GetClusterId()] = append(scansByCluster[scan.GetClusterId()], scan)
	}

	audit := expectationAudit{failedClusters: make(map[string]*report.FailedCluster)}
	for _, cluster := range clusters {
		clusterID := cluster.GetClusterId()
		clusterScans := scansByCluster[clusterID]

		var failedScans []*storage.ComplianceOperatorScanV2
		var reasons, verificationErrors []string
		applicableScanSeen := false
		for _, scan := range clusterScans {
			if watcher.IsScanNotApplicable(scan) {
				continue
			}
			applicableScanSeen = true
			reason, _, err := m.scanReadiness(ctx, scan, cutoff)
			if err != nil && ctx.Err() == nil {
				// Retry the read once. A count error is local to this scan; we
				// already know the scan set and can still report the other runs.
				reason, _, err = m.scanReadiness(ctx, scan, cutoff)
			}
			if err != nil {
				if ctx.Err() != nil {
					return expectationAudit{}, ctx.Err()
				}
				log.Warnf("Compliance report audit for cluster %q: %v", clusterID, err)
				verificationErrors = append(verificationErrors, fmt.Sprintf("Could not verify check results for scan %s", scan.GetScanName()))
				failedScans = append(failedScans, scan)
				continue
			}
			if reason == "" {
				audit.hasSuccessfulScans = true
				continue
			}
			failedScans = append(failedScans, scan)
			reasons = append(reasons, reason)
		}

		switch {
		case len(clusterScans) == 0:
			// The cluster has no scans for this configuration at all.
			audit.failedClusters[clusterID] = m.failedCluster(ctx, clusterID, nil, []string{report.NO_SCANS_STARTED})
		case !applicableScanSeen:
			// Every scan of the cluster is NOT-APPLICABLE: reported like the report manager
			// reports it, as a cluster-level note rather than a scan failure.
			audit.failedClusters[clusterID] = &report.FailedCluster{
				ClusterId: clusterID,
				Reasons:   []string{report.SCAN_NOT_APPLICABLE},
			}
		case len(failedScans) > 0:
			// Operator health can explain a failed scan, but not a Central DB read error.
			fc := &report.FailedCluster{ClusterId: clusterID, FailedScans: failedScans}
			if len(reasons) > 0 {
				fc = m.failedCluster(ctx, clusterID, failedScans, reasons)
			}
			fc.Reasons = append(fc.Reasons, verificationErrors...)
			audit.failedClusters[clusterID] = fc
		}
	}
	return audit, nil
}

// scanReadiness returns a failure reason and whether waiting could resolve it. DONE is
// the operator's state, not an acknowledgement that Central received the check results.
func (m *managerImpl) scanReadiness(ctx context.Context, scan *storage.ComplianceOperatorScanV2, cutoff time.Time) (string, bool, error) {
	start := scan.GetLastStartedTime()
	name := scan.GetScanName()
	switch {
	case start == nil || start.AsTime().Before(cutoff):
		return fmt.Sprintf(report.SCAN_NOT_STARTED_FMT, name), false, nil
	case scan.GetStatus().GetPhase() != scanPhaseDone:
		return fmt.Sprintf(report.SCAN_STILL_RUNNING_FMT, name), true, nil
	case scan.GetStatus().GetResult() == string(co.ResultError):
		return fmt.Sprintf("Scan %s failed: %s", name, scan.GetErrors()), false, nil
	}
	if _, advertised := scan.GetAnnotations()[watcher.CheckCountAnnotationKey]; !advertised {
		// Operators that omit the optional count only provide phase/result evidence.
		return "", false, nil
	}
	expected, err := watcher.GetExpectedNumChecks(scan)
	if err != nil || expected < 0 {
		return fmt.Sprintf("Scan %s has an invalid expected check count", name), false, nil
	}
	seen, err := m.checkResults.CountChecksForRun(ctx, scan.GetClusterId(), scan.GetScanRefId(), start.AsTime())
	if err != nil {
		return "", false, fmt.Errorf("counting check results for scan %s: %w", name, err)
	}
	if seen != expected {
		return fmt.Sprintf("Scan %s received %d of %d expected check results", name, seen, expected), seen < expected, nil
	}
	return "", false, nil
}

// failedCluster assembles the failed-cluster entry for the cluster. Compliance operator health
// reasons take precedence over the scan-level reasons, mirroring the report manager's
// validator: an installation or operator problem explains the whole cluster.
func (m *managerImpl) failedCluster(ctx context.Context, clusterID string, failedScans []*storage.ComplianceOperatorScanV2, reasons []string) *report.FailedCluster {
	health := watcher.ValidateClusterHealth(ctx, clusterID, m.integrationDataStore)
	if len(health.Reasons) > 0 {
		return &report.FailedCluster{
			ClusterId:       clusterID,
			Reasons:         health.Reasons,
			OperatorVersion: health.OperatorVersion,
			FailedScans:     failedScans,
		}
	}
	return &report.FailedCluster{
		ClusterId:   clusterID,
		Reasons:     reasons,
		FailedScans: failedScans,
	}
}
