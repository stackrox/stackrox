package enricher

import (
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/images/integration"
	"github.com/stackrox/rox/pkg/logging"
	scannerTypes "github.com/stackrox/rox/pkg/scanners/types"
	"github.com/stackrox/rox/pkg/sync"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// vulnDefsTTL bounds how long a vulnerability-definitions timestamp fetched
// from a scanner is trusted before it is refreshed. The timestamp only
// advances when the matcher imports new definitions (hours apart in
// practice), so a short TTL adds at most one metadata RPC per scanner per
// TTL window to enrichment.
const vulnDefsTTL = 1 * time.Minute

var vulnDefsLog = logging.LoggerForModule()

// vulnDefsInfo caches the latest vulnerability-definitions update timestamp
// across all integrated scanners. It exists so scan-reuse decisions can
// reject scans that predate the current definitions (ROX-36267): without it,
// a scan stored during or before a definitions change is served indefinitely
// on every non-forced path.
//
// The zero value is ready to use.
type vulnDefsInfo struct {
	mu         sync.Mutex
	fetchedAt  time.Time
	latest     *timestamppb.Timestamp // nil = unknown, fail open
	lastErrAt  time.Time
	lastLogged bool
}

// latestUpdate returns the most recent definitions timestamp across all
// integrated scanners, or nil when it cannot be determined (no scanners, RPC
// errors, or no timestamp reported). Callers must treat nil as "cannot
// validate" and preserve pre-existing reuse behavior — never as "stale".
func (v *vulnDefsInfo) latestUpdate(scanners []scannerTypes.ImageScannerWithDataSource) *timestamppb.Timestamp {
	if ts, fresh := concurrency.WithLock2(&v.mu, func() (*timestamppb.Timestamp, bool) {
		return v.latest, time.Since(v.fetchedAt) < vulnDefsTTL
	}); fresh {
		return ts
	}

	var latest *timestamppb.Timestamp
	for _, s := range scanners {
		info, err := s.GetScanner().GetVulnDefinitionsInfo()
		if err != nil || info == nil {
			continue
		}
		ts := info.GetLastUpdatedTimestamp()
		if ts == nil || ts.AsTime().IsZero() {
			continue
		}
		if latest == nil || ts.AsTime().After(latest.AsTime()) {
			latest = ts
		}
	}

	concurrency.WithLock(&v.mu, func() {
		v.fetchedAt = time.Now()
		v.latest = latest
		// Surface fetch failures sparsely: an unreachable matcher makes every
		// reuse decision hit this path, and one log line per process is enough.
		if latest == nil && time.Since(v.lastErrAt) > time.Hour {
			if !v.lastLogged {
				vulnDefsLog.Warnf("Could not determine vulnerability-definitions timestamp from any scanner; scan-staleness checks are disabled until it is available")
				v.lastLogged = true
			}
			v.lastErrAt = time.Now()
		} else if latest != nil {
			v.lastLogged = false
		}
	})
	return latest
}

// scanPredatesDefs reports whether the scan completed before the given
// definitions timestamp, i.e. whether it was necessarily matched against
// older vulnerability data. A scan that finishes after the timestamp may
// still have raced an in-flight update (see the defs-update gap scenario);
// this check is a floor for freshness, not a guarantee.
func scanPredatesDefs(scanTime, defsUpdate *timestamppb.Timestamp) bool {
	if scanTime == nil || defsUpdate == nil {
		return false
	}
	return !scanTime.AsTime().After(defsUpdate.AsTime())
}

// scannersOrNil returns the integrated scanners, or nil when no integration
// set is configured (e.g. partially constructed in tests).
func scannersOrNil(set integration.Set) []scannerTypes.ImageScannerWithDataSource {
	if set == nil {
		return nil
	}
	ss := set.ScannerSet()
	if ss == nil {
		return nil
	}
	return ss.GetAll()
}

// scanPredatesCurrentDefs reports whether the V2-enricher scan predates the
// current vulnerability definitions across all integrated scanners. Fails
// open when the definitions timestamp cannot be determined.
func (e *enricherV2Impl) scanPredatesCurrentDefs(scan *storage.ImageScan) bool {
	return scanPredatesDefs(scan.GetScanTime(), e.vulnDefs.latestUpdate(scannersOrNil(e.integrations)))
}

// scanPredatesCurrentDefs is the V1 enricher equivalent.
func (e *enricherImpl) scanPredatesCurrentDefs(scan *storage.ImageScan) bool {
	return scanPredatesDefs(scan.GetScanTime(), e.vulnDefs.latestUpdate(scannersOrNil(e.integrations)))
}
