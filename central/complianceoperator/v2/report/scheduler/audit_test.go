package scheduler

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/central/complianceoperator/v2/report/manager/watcher"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAuditTerminalScans(t *testing.T) {
	ctx := context.Background()
	anchor := time.Now().UTC()
	for name, tc := range map[string]struct {
		result     string
		count      int
		wantReason string
		wait       bool
	}{
		"operator error":                       {"ERROR", 0, "failed: pod failed", false},
		"ingestion incomplete":                 {"COMPLIANT", 1, "1 of 2", true},
		"noncompliant but completely ingested": {"NON-COMPLIANT", 2, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			m, mocks := newTestScheduler(t)
			scan := auditScan("scan", "cluster", "DONE", tc.result, 0, anchor)
			scan.Errors = "pod failed"
			scan.ScanRefId = "scan-ref"
			scan.Annotations["compliance.openshift.io/check-count"] = "2"
			if tc.result != "ERROR" {
				mocks.checks.EXPECT().CountChecksForRun(ctx, "cluster", "scan-ref", anchor).Return(tc.count, nil)
			}
			reason, wait, err := m.scanReadiness(ctx, scan, anchor)
			require.NoError(t, err)
			assert.Equal(t, tc.wait, wait)
			if tc.wantReason == "" {
				assert.Empty(t, reason)
			} else {
				assert.Contains(t, reason, tc.wantReason)
			}
		})
	}
}

func TestFailedAuditStopsDelivery(t *testing.T) {
	m, mocks := newTestScheduler(t)
	cfg := auditConfig(dailySchedule(0, 0))
	snapshot := &storage.ComplianceOperatorReportSnapshotV2{ReportStatus: &storage.ComplianceOperatorReportStatus{}}
	auditErr := errors.New("audit read failed")
	mocks.scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Return(nil, auditErr)
	mocks.snapshotDS.EXPECT().UpsertSnapshot(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m.generateReport(context.Background(), cfg, time.Now(), snapshot)
	assert.Equal(t, storage.ComplianceOperatorReportStatus_FAILURE, snapshot.GetReportStatus().GetRunState())
	assert.Contains(t, snapshot.GetReportStatus().GetErrorMsg(), auditErr.Error())
}

func TestOptionalCheckCount(t *testing.T) {
	start := time.Now().UTC()
	for name, tc := range map[string]struct {
		annotations map[string]string
		count       bool
		wantReason  string
	}{
		"absent":        {},
		"explicit zero": {annotations: map[string]string{watcher.CheckCountAnnotationKey: "0"}, count: true},
		"malformed":     {annotations: map[string]string{watcher.CheckCountAnnotationKey: ""}, wantReason: "invalid expected check count"},
		"negative":      {annotations: map[string]string{watcher.CheckCountAnnotationKey: "-1"}, wantReason: "invalid expected check count"},
	} {
		t.Run(name, func(t *testing.T) {
			m, mocks := newTestScheduler(t)
			scan := auditScan("scan", "cluster", "DONE", "COMPLIANT", 0, start)
			scan.Annotations = tc.annotations
			if tc.count {
				mocks.checks.EXPECT().CountChecksForRun(gomock.Any(), "cluster", scan.GetScanRefId(), start).Return(0, nil)
			}
			reason, wait, err := m.scanReadiness(context.Background(), scan, start)
			require.NoError(t, err)
			assert.False(t, wait)
			if tc.wantReason == "" {
				assert.Empty(t, reason)
			} else {
				assert.Contains(t, reason, tc.wantReason)
			}
		})
	}
}

func TestCountReadErrorOnlyAffectsThatScan(t *testing.T) {
	for name, persistent := range map[string]bool{"transient": false, "persistent": true} {
		t.Run(name, func(t *testing.T) {
			m, mocks := newTestScheduler(t)
			ctx := context.Background()
			start := time.Now().UTC()
			cfg := scheduledScanConfig("cfg", "daily")
			cfg.Clusters = []*storage.ComplianceOperatorScanConfigurationV2_Cluster{{ClusterId: "cluster"}}
			one := auditScan("one", "cluster", "DONE", "COMPLIANT", 0, start)
			two := auditScan("two", "cluster", "DONE", "COMPLIANT", 0, start)
			one.ScanRefId, two.ScanRefId = "one-ref", "two-ref"
			readErr := errors.New("count unavailable")
			first := mocks.checks.EXPECT().CountChecksForRun(ctx, "cluster", "one-ref", start).Return(0, readErr)
			retry := mocks.checks.EXPECT().CountChecksForRun(ctx, "cluster", "one-ref", start).After(first)
			if persistent {
				retry.Return(0, readErr)
			} else {
				retry.Return(1, nil)
			}
			mocks.checks.EXPECT().CountChecksForRun(ctx, "cluster", "two-ref", start).Return(1, nil)
			mocks.scanDS.EXPECT().SearchScans(ctx, gomock.Any()).Return([]*storage.ComplianceOperatorScanV2{one, two}, nil).Times(2)
			snap := &storage.ComplianceOperatorReportSnapshotV2{
				ReportStatus: &storage.ComplianceOperatorReportStatus{ReportNotificationMethod: storage.ComplianceOperatorReportStatus_DOWNLOAD},
				ReportData: &storage.ComplianceOperatorReportData{
					ScanConfiguration: cfg,
					ClusterStatus:     []*storage.ComplianceOperatorReportData_ClusterStatus{{ClusterId: "cluster"}},
				},
			}
			mocks.snapshotDS.EXPECT().UpsertSnapshot(ctx, gomock.Any()).Return(nil).AnyTimes()
			mocks.reportGen.EXPECT().ProcessReportRequest(gomock.Any()).DoAndReturn(func(req *report.Request) error {
				require.True(t, req.HasSuccessfulScans)
				data := req.ClusterData["cluster"]
				require.NotNil(t, data)
				if persistent {
					assert.Equal(t, 1, req.NumFailedClusters)
					require.NotNil(t, data.FailedInfo)
					assert.Equal(t, []*storage.ComplianceOperatorScanV2{one}, data.FailedInfo.FailedScans)
					require.Len(t, snap.GetFailedClusters(), 1)
					assert.Equal(t, []string{"Could not verify check results for scan one"}, snap.GetFailedClusters()[0].GetReasons())
				} else {
					assert.Zero(t, req.NumFailedClusters)
					assert.Nil(t, data.FailedInfo)
				}
				return nil
			})
			m.generateReport(ctx, cfg, start, snap)
		})
	}
}

func TestSettleWaitsForCheckIngestion(t *testing.T) {
	t.Setenv(env.ComplianceReportSettleTimeout.EnvVar(), "15m")
	synctest.Test(t, func(t *testing.T) {
		m, mocks := newTestScheduler(t)
		start := time.Now().UTC()
		scan := auditScan("scan", "cluster-1", "DONE", "COMPLIANT", 0, start)
		scan.ScanRefId = "ref"
		mocks.scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Return([]*storage.ComplianceOperatorScanV2{scan}, nil).Times(2)
		gomock.InOrder(
			mocks.checks.EXPECT().CountChecksForRun(gomock.Any(), "cluster-1", "ref", start).Return(0, nil),
			mocks.checks.EXPECT().CountChecksForRun(gomock.Any(), "cluster-1", "ref", start).Return(1, nil),
		)
		m.settleRunningScans(context.Background(), auditConfig(dailySchedule(0, 0)), start)
		assert.Equal(t, settlePollInterval, time.Since(start))
	})
}
