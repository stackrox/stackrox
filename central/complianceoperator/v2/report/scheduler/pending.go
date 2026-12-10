package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/uuid"
)

// Serialize submission, replacement and claim of a configuration's requests across
// Centrals. The two-int advisory lock namespace is disjoint from the bigint leader lock.
func requestTransaction(db postgres.DB) func(context.Context, string, func(context.Context) error) error {
	return func(ctx context.Context, id string, f func(context.Context) error) error {
		tx, txCtx, err := postgres.GetTransaction(ctx, db)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('compliance report request'), hashtext($1))`, id); err == nil {
			err = f(txCtx)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		return tx.Commit(ctx)
	}
}

// WAITING snapshots are the durable inbox. An automatic one-shot stores its trigger
// time in StartedAt; another trigger replaces it until a worker claims it. Configuration
// edits affect only the recurring schedule. Configuration deletion cascades to snapshots.
func (m *managerImpl) persistRequest(ctx context.Context, snap *storage.ComplianceOperatorReportSnapshotV2) error {
	id := snap.GetScanConfigurationId()
	kind := snap.GetReportStatus().GetReportRequestType()
	err := m.configTx(ctx, id, func(ctx context.Context) error {
		states := []string{storage.ComplianceOperatorReportStatus_WAITING.String()}
		if kind == storage.ComplianceOperatorReportStatus_ON_DEMAND {
			// If a worker cannot persist its terminal state, PREPARING blocks
			// another request until takeover cleanup succeeds. Don't replay it:
			// an email might already have been delivered.
			states = append(states, storage.ComplianceOperatorReportStatus_PREPARING.String())
		}
		pending, err := m.snapshotDataStore.SearchSnapshots(ctx, search.NewQueryBuilder().
			AddExactMatches(search.ComplianceOperatorScanConfig, id).
			AddExactMatches(search.ComplianceOperatorReportRequestType, kind.String()).
			AddExactMatches(search.ComplianceOperatorReportState, states...).ProtoQuery())
		if err != nil {
			return err
		}
		if len(pending) != 0 {
			if kind == storage.ComplianceOperatorReportStatus_ON_DEMAND {
				return fmt.Errorf("report request for scan configuration %q already in process", snap.GetName())
			}
			snap.ReportId = pending[0].GetReportId()
			if pending[0].GetReportStatus().GetStartedAt().AsTime().After(snap.GetReportStatus().GetStartedAt().AsTime()) {
				return nil
			}
		}
		return m.snapshotDataStore.UpsertSnapshot(ctx, snap)
	})
	if err == nil {
		select {
		case m.refresh <- struct{}{}:
		default:
		}
	}
	return err
}

func (m *managerImpl) ScheduleOneShotReport(ctx context.Context, cfg *storage.ComplianceOperatorScanConfigurationV2) error {
	if !m.enabled() || len(cfg.GetNotifiers()) == 0 {
		return nil
	}
	return m.persistRequest(ctx, &storage.ComplianceOperatorReportSnapshotV2{
		ReportId: uuid.NewV4().String(), ScanConfigurationId: cfg.GetId(), Name: cfg.GetScanConfigName(),
		User: cfg.GetModifiedBy(), Description: cfg.GetDescription(),
		ReportStatus: &storage.ComplianceOperatorReportStatus{
			RunState: storage.ComplianceOperatorReportStatus_WAITING, StartedAt: protocompat.TimestampNow(),
			ReportRequestType: storage.ComplianceOperatorReportStatus_SCHEDULED, ReportNotificationMethod: storage.ComplianceOperatorReportStatus_EMAIL,
		},
	})
}

func isDue(s *storage.ComplianceOperatorReportSnapshotV2, now time.Time) bool {
	status := s.GetReportStatus()
	return status.GetRunState() == storage.ComplianceOperatorReportStatus_WAITING &&
		(status.GetReportRequestType() == storage.ComplianceOperatorReportStatus_ON_DEMAND ||
			!status.GetStartedAt().AsTime().Add(env.ComplianceReportScheduleDelay.DurationSetting()).After(now))
}

func (m *managerImpl) queueWaiting(ctx context.Context) {
	pending, err := m.snapshotDataStore.SearchSnapshots(ctx, search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorReportState, storage.ComplianceOperatorReportStatus_WAITING.String()).ProtoQuery())
	if err != nil {
		log.Errorf("Listing waiting compliance reports: %v", err)
		return
	}
	now := time.Now()
	for _, snap := range pending {
		if isDue(snap, now) {
			m.submitJob(&reportJob{scanConfigID: snap.GetScanConfigurationId(), scanConfigName: snap.GetName(), snapshotID: snap.GetReportId()})
		}
	}
}

func (m *managerImpl) claim(ctx context.Context, job *reportJob) (*storage.ComplianceOperatorReportSnapshotV2, error) {
	var claimed *storage.ComplianceOperatorReportSnapshotV2
	err := m.configTx(ctx, job.scanConfigID, func(ctx context.Context) error {
		snap, found, err := m.snapshotDataStore.GetSnapshot(ctx, job.snapshotID)
		if err != nil || !found {
			return err
		}
		// It may have been claimed already, or postponed by a newer rerun.
		if !isDue(snap, time.Now()) {
			return nil
		}
		snap.ReportStatus.RunState = storage.ComplianceOperatorReportStatus_PREPARING
		claimed = snap
		return m.snapshotDataStore.UpsertSnapshot(ctx, snap)
	})
	return claimed, err
}
