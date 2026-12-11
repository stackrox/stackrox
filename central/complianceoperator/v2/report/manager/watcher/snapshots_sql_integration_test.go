//go:build sql_integration

package watcher

import (
	"context"
	"testing"
	"time"

	snapshotDS "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	reportStorage "github.com/stackrox/rox/central/complianceoperator/v2/report/store/postgres"
	scanConfigDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestScanRunAlreadyReportedSQLIntegration exercises ScanRunAlreadyReported against a real
// Postgres: the duplicate-run check must reach into the snapshots' nested scans so that a
// run counts as already reported only when one nested scan carries both the scan reference
// and a start time at-or-after the probe.
func TestScanRunAlreadyReportedSQLIntegration(t *testing.T) {
	t.Setenv(features.ComplianceEnhancements.EnvVar(), "true")
	if !features.ComplianceEnhancements.Enabled() {
		t.Skipf("Skip test when %s is disabled", features.ComplianceEnhancements.EnvVar())
	}

	ctx := sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Compliance)))

	db := pgtest.ForT(t)
	snapshotDataStore := snapshotDS.New(reportStorage.New(db))
	scanConfigDataStore := scanConfigDS.GetTestPostgresDataStore(t, db)

	const (
		matchingRef = "aabbcc01-0000-4000-8000-000000000001"
		otherRef    = "aabbcc02-0000-4000-8000-000000000002"
	)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	older := base.Add(-time.Hour)
	mustTS := func(ts time.Time) *timestamppb.Timestamp {
		timestamp, err := protocompat.ConvertTimeToTimestampOrError(ts)
		require.NoError(t, err)
		return timestamp
	}

	// newSeededConfig upserts a fresh scan configuration (required by the snapshot FK)
	// and returns a function upserting a report snapshot of that configuration.
	newSeededConfig := func(t *testing.T) (configID string, upsertSnapshot func(t *testing.T, scans ...*storage.ComplianceOperatorReportSnapshotV2_Scan)) {
		configID = uuid.NewV4().String()
		require.NoError(t, scanConfigDataStore.UpsertScanConfiguration(ctx,
			&storage.ComplianceOperatorScanConfigurationV2{Id: configID, ScanConfigName: configID}))
		status := &storage.ComplianceOperatorReportStatus{
			RunState:    storage.ComplianceOperatorReportStatus_GENERATED,
			StartedAt:   mustTS(older),
			CompletedAt: mustTS(base),
		}
		return configID, func(t *testing.T, scans ...*storage.ComplianceOperatorReportSnapshotV2_Scan) {
			require.NoError(t, snapshotDataStore.UpsertSnapshot(ctx, &storage.ComplianceOperatorReportSnapshotV2{
				ReportId:            uuid.NewV4().String(),
				ScanConfigurationId: configID,
				Name:                configID,
				ReportStatus:        status,
				Scans:               scans,
			}))
		}
	}

	t.Run("ref and start time on different scans do not count as reported", func(t *testing.T) {
		configID, upsertSnapshot := newSeededConfig(t)
		// The matching ref carries the OLDER start time; the probe-time start time belongs
		// to a different scan. Neither nested scan satisfies both predicates, so a
		// cross-row join in the SQL query would surface this snapshot and let the
		// duplicate check misfire below.
		upsertSnapshot(t,
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: matchingRef, LastStartedTime: mustTS(older)},
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: otherRef, LastStartedTime: mustTS(base)},
		)
		// A control snapshot that must never match the probe.
		upsertSnapshot(t,
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: otherRef, LastStartedTime: mustTS(older)},
		)

		handled, err := ScanRunAlreadyReported(ctx, snapshotDataStore, configID, matchingRef, mustTS(base))
		require.NoError(t, err)
		require.False(t, handled,
			"snapshot has the ref on one scan and the probe time on another; it must not count as reported")
	})

	t.Run("run recorded at the probe time counts as reported", func(t *testing.T) {
		configID, upsertSnapshot := newSeededConfig(t)
		upsertSnapshot(t,
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: matchingRef, LastStartedTime: mustTS(base)},
		)

		handled, err := ScanRunAlreadyReported(ctx, snapshotDataStore, configID, matchingRef, mustTS(base))
		require.NoError(t, err)
		require.True(t, handled, "a scan with the matching ref started at the probe time was already reported")

		// The recorded run predates this probe, so it does not count: only runs at or
		// newer than the probe are considered reported.
		handled, err = ScanRunAlreadyReported(ctx, snapshotDataStore, configID, matchingRef, mustTS(base.Add(time.Hour)))
		require.NoError(t, err)
		require.False(t, handled, "a scan older than the probe must not count as reported")
	})

	t.Run("nil probe matches any recorded run of the scan", func(t *testing.T) {
		configID, upsertSnapshot := newSeededConfig(t)
		upsertSnapshot(t,
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: matchingRef, LastStartedTime: mustTS(older)},
		)

		handled, err := ScanRunAlreadyReported(ctx, snapshotDataStore, configID, matchingRef, nil)
		require.NoError(t, err)
		require.True(t, handled, "without a start time any recorded run of the scan counts as reported")
	})

	t.Run("run recorded under another scan configuration is not matched", func(t *testing.T) {
		// The run is recorded only under otherConfig: querying the configuration
		// without it must not leak the other configuration's snapshots.
		configID, _ := newSeededConfig(t)
		otherConfigID, upsertOtherSnapshot := newSeededConfig(t)
		upsertOtherSnapshot(t,
			&storage.ComplianceOperatorReportSnapshotV2_Scan{ScanRefId: matchingRef, LastStartedTime: mustTS(base)},
		)

		handled, err := ScanRunAlreadyReported(ctx, snapshotDataStore, configID, matchingRef, mustTS(base))
		require.NoError(t, err)
		require.False(t, handled,
			"no snapshot of this scan configuration carries the run; it cannot have been reported here")

		handled, err = ScanRunAlreadyReported(ctx, snapshotDataStore, otherConfigID, matchingRef, mustTS(base))
		require.NoError(t, err)
		require.True(t, handled, "sanity: the run is recorded under the other scan configuration")
	})
}
