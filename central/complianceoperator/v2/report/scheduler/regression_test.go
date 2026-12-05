package scheduler

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestRegisterAfterIdle(t *testing.T) {
	t.Setenv(env.ComplianceReportScheduleDelay.EnvVar(), "1h")
	synctest.Test(t, func(t *testing.T) {
		m, _ := newTestScheduler(t)
		m.cron.Start()
		defer m.cron.Stop()
		time.Sleep(72 * time.Hour)
		anchor := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)
		cfg := scanConfig("cfg", "daily", dailySchedule(int32(anchor.Hour()), int32(anchor.Minute())))
		m.UpsertScanConfig(cfg)
		time.Sleep(time.Until(anchor.Add(time.Hour)) - time.Nanosecond)
		require.Zero(t, m.jobQueue.Len(), "no reports for days before registration")
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		job := m.jobQueue.dequeue()
		require.NotNil(t, job)
		assert.True(t, anchor.Equal(job.cycleStart))
		assert.Zero(t, m.jobQueue.Len())
	})
}

func TestOnDemandPreconditions(t *testing.T) {
	m, _ := newTestScheduler(t)
	cfg := scanConfig("cfg", "cfg", nil)
	require.Error(t, m.SubmitReportRequest(context.Background(), cfg, storage.ComplianceOperatorReportStatus_DOWNLOAD))
	ctx := contextWithUser(t, context.Background(), &storage.SlimUser{Id: "id"})
	require.ErrorIs(t, m.SubmitReportRequest(ctx, cfg, storage.ComplianceOperatorReportStatus_EMAIL), report.ErrNoNotifiersConfigured)
}

func TestStandbyTakesLeadership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, mocks := newTestScheduler(t)
		attempts, released := 0, false
		m.tryLock = func(context.Context) (*lease, error) {
			attempts++
			if attempts == 1 {
				return nil, nil
			}
			return &lease{check: func(context.Context) error { return nil }, release: func() { released = true }}, nil
		}
		mocks.snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		mocks.scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).Return(nil, nil)
		m.Start()
		synctest.Wait()
		time.Sleep(refreshInterval)
		synctest.Wait()
		m.Stop()
		assert.True(t, released)
	})
}

func TestCleanupErrorDoesNotBlockOrRepeatDuringLeadership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, mocks := newTestScheduler(t)
		pending := &storage.ComplianceOperatorReportSnapshotV2{
			ReportId: "pending", ScanConfigurationId: "cfg",
			ReportStatus: &storage.ComplianceOperatorReportStatus{ReportRequestType: storage.ComplianceOperatorReportStatus_ON_DEMAND},
		}
		waitingQuery := search.NewQueryBuilder().AddExactMatches(search.ComplianceOperatorReportState, storage.ComplianceOperatorReportStatus_WAITING.String()).ProtoQuery()
		gomock.InOrder(
			mocks.snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Return(nil, errors.New("cleanup failed")).Times(2),
			mocks.snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), waitingQuery).Return([]*storage.ComplianceOperatorReportSnapshotV2{pending}, nil),
			mocks.snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), waitingQuery).Return(nil, nil),
		)
		mocks.scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)
		mocks.scanConfigDS.EXPECT().GetScanConfiguration(gomock.Any(), "cfg").Return(nil, false, nil)
		m.Start()
		defer m.Stop()
		synctest.Wait()
		time.Sleep(refreshInterval)
		synctest.Wait()
	})
}
