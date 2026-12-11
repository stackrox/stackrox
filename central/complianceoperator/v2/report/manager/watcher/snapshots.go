package watcher

import (
	"context"

	"github.com/pkg/errors"
	snapshotDataStore "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/timestamp"
)

// ScanRunAlreadyReported returns true when a report snapshot of the given scan configuration
// already recorded the given scan run, i.e. a scan with the same reference that started at the
// same time or later. It is used to detect scan results that were already handled by a
// previous ScanConfigWatcher, e.g. duplicate scan-watcher completions arriving after that
// watcher finished.
//
// The scan reference and start time are matched with nested predicates on the snapshot's
// scans child table, so a snapshot matches only when one of its scans satisfies both. The
// same-row semantics of that conjunction are pinned by the sql_integration test-suite
// (TestSearchSnapshotsByNestedScanPredicates, which includes a snapshot holding the
// reference and the timestamp on different scans). The query only hydrates the matching
// snapshots instead of the scan configuration's full report history.
func ScanRunAlreadyReported(ctx context.Context, snapshotDS snapshotDataStore.DataStore, scanConfigID, scanRefID string, startTime *protocompat.Timestamp) (bool, error) {
	query := search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorScanConfig, scanConfigID).
		AddExactMatches(search.ComplianceOperatorScanRef, scanRefID)
	if startTime != nil {
		query.AddTimeRangeField(search.ComplianceOperatorScanLastStartedTime,
			startTime.AsTime(), timestamp.InfiniteFuture.GoTime())
	}
	snapshots, err := snapshotDS.SearchSnapshots(ctx, query.ProtoQuery())
	if err != nil {
		return false, errors.Wrap(err, "unable to retrieve snapshots from the store")
	}
	// The tr/ time-range format truncates the SQL comparison to second granularity, so
	// the exact at-or-newer comparison against the probe is re-evaluated here with full
	// sub-second precision. This runs only on the snapshots the query returned, which
	// are the ones already carrying the scan reference.
	for _, snapshot := range snapshots {
		for _, scan := range snapshot.GetScans() {
			if scan.GetScanRefId() != scanRefID {
				continue
			}
			// A snapshot with the same start time or newer means this run was already
			// handled; only strictly newer runs may be handled again.
			if startTime == nil || protocompat.CompareTimestamps(scan.GetLastStartedTime(), startTime) >= 0 {
				return true, nil
			}
		}
	}
	return false, nil
}
