//go:build sql_integration

package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	snapshotDS "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	scanConfigDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestSharedReportInbox(t *testing.T) {
	db := pgtest.ForT(t)
	ctx := sac.WithAllAccess(context.Background())
	requester := &storage.SlimUser{Id: "user", Name: "User"}
	userCtx := contextWithUser(t, ctx, requester)
	configs := scanConfigDS.GetTestPostgresDataStore(t, db)
	snapshots := snapshotDS.GetTestPostgresDataStore(t, db)
	cfg := scheduledScanConfig(uuid.NewV4().String(), "daily")
	cfg.Notifiers[0].Ref = &storage.NotifierConfiguration_Id{Id: uuid.NewV4().String()}
	_, err := db.Exec(ctx, "INSERT INTO notifiers (id) VALUES ($1)", cfg.GetNotifiers()[0].GetId())
	require.NoError(t, err)
	require.NoError(t, configs.UpsertScanConfiguration(ctx, cfg))
	replica := func() (*managerImpl, *schedulerMocks) {
		m, mocks := newTestScheduler(t)
		m.configTx = requestTransaction(db)
		m.snapshotDataStore = snapshots
		m.scanConfigDataStore = configs
		mocks.suiteDS.EXPECT().GetSuites(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		return m, mocks
	}
	follower, _ := replica()
	leader, mocks := replica()
	// Concurrent requests on different replicas contend on the same configuration.
	submissions := make(chan error, 2)
	for _, m := range []*managerImpl{follower, leader} {
		go func() {
			submissions <- m.SubmitReportRequest(userCtx, cfg, storage.ComplianceOperatorReportStatus_DOWNLOAD)
		}()
	}
	first, second := <-submissions, <-submissions
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorContains(t, second, "already in process")
	assert.Zero(t, follower.jobQueue.Len())
	require.NoError(t, snapshotDS.DeleteInterruptedReportSnapshots(ctx, snapshots))
	leader.queueWaiting(ctx)
	leader.queueWaiting(ctx)
	require.Equal(t, 1, leader.jobQueue.Len())
	job := leader.jobQueue.dequeue()
	require.NotNil(t, job)
	mocks.scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mocks.reportGen.EXPECT().ProcessReportRequest(gomock.Any()).DoAndReturn(func(req *report.Request) error {
		assert.Equal(t, job.snapshotID, req.SnapshotID)
		assert.Equal(t, storage.ComplianceOperatorReportStatus_DOWNLOAD, req.NotificationMethod)
		return nil
	})
	leader.runReportJob(ctx, job)
	leader.jobQueue.markDone(cfg.GetId())
	claimed, exists, err := snapshots.GetSnapshot(ctx, job.snapshotID)
	require.NoError(t, err)
	require.True(t, exists)
	assert.Equal(t, requester.GetId(), claimed.GetUser().GetId())
	assert.Equal(t, storage.ComplianceOperatorReportStatus_PREPARING, claimed.GetReportStatus().GetRunState())
	again, err := follower.claim(ctx, job)
	require.NoError(t, err)
	require.Nil(t, again)

	// A config edit and a new trigger must leave exactly one one-shot, due one
	// delay after the latest trigger. Even a previously enqueued job rechecks it.
	t.Setenv(env.ComplianceReportScheduleDelay.EnvVar(), "1ns")
	require.NoError(t, follower.ScheduleOneShotReport(ctx, cfg))
	leader.queueWaiting(ctx)
	shot := leader.jobQueue.dequeue()
	require.NotNil(t, shot)
	t.Setenv(env.ComplianceReportScheduleDelay.EnvVar(), "1h")
	cfg.Description = "updated"
	require.NoError(t, configs.UpsertScanConfiguration(ctx, cfg))
	follower.UpsertScanConfig(cfg)
	require.NoError(t, follower.ScheduleOneShotReport(ctx, cfg))
	notYet, err := leader.claim(ctx, shot)
	require.NoError(t, err)
	require.Nil(t, notYet)
	snap, exists, err := snapshots.GetSnapshot(ctx, shot.snapshotID)
	require.NoError(t, err)
	require.True(t, exists)
	assert.Equal(t, "updated", snap.GetDescription())
	anchor := snap.GetReportStatus().GetStartedAt().AsTime()
	assert.False(t, isDue(snap, anchor.Add(time.Hour-time.Nanosecond)))
	assert.True(t, isDue(snap, anchor.Add(time.Hour)))
}
