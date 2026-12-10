package watcher

import (
	"context"

	"github.com/pkg/errors"
	snapshotDataStore "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/search"
)

// ScanRunAlreadyReported returns true when a report snapshot of the given scan configuration
// already recorded the given scan run, i.e. a scan with the same reference that started at the
// same time or later. It is used to detect scan results that were already handled by a
// previous ScanConfigWatcher, e.g. duplicate scan-watcher completions arriving after that
// watcher finished.
//
// Only the scan configuration ID, a top-level snapshot column, is used in the query: search
// predicates on the snapshot's nested scans did not reliably match, which let duplicate scan
// results spawn orphaned ScanConfigWatchers and snapshots stuck in WAITING until the schedule
// watcher timeout. The per-scan comparison is therefore done in memory on the hydrated
// snapshots, whose scans are part of the serialized payload.
func ScanRunAlreadyReported(ctx context.Context, snapshotDS snapshotDataStore.DataStore, scanConfigID, scanRefID string, startTime *protocompat.Timestamp) (bool, error) {
	snapshots, err := snapshotDS.SearchSnapshots(ctx, search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorScanConfig, scanConfigID).ProtoQuery())
	if err != nil {
		return false, errors.Wrap(err, "unable to retrieve snapshots from the store")
	}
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
