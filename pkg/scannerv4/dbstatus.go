package scannerv4

import (
	"github.com/Masterminds/semver"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protocompat"
)

// DatabaseStatusToStorage converts a database status reported by Scanner V4 and derives
// the mode from it. It returns nil when Scanner V4 reported nothing.
func DatabaseStatusToStorage(status *v4.DatabaseStatus) *storage.ScannerV4DatabaseStatus {
	if status == nil {
		return nil
	}

	return &storage.ScannerV4DatabaseStatus{
		Mode:                    databaseStatusMode(status),
		RunningPostgresVersion:  status.GetRunningVersion(),
		ExpectedPostgresVersion: status.GetExpectedVersion(),
		LastUpdated:             protocompat.TimestampNow(),
	}
}

// databaseStatusMode decides the mode from the two versions the indexer sends. Only the
// majors are compared: the expected version is a bare major, so a running 16.1 would
// otherwise rank above an expected 16. Equal is normal, behind is a fallback.
//
// Everything else is MODE_INVALID: a version that does not parse could not be
// determined, and running ahead of expected means the scanner was built wrong, which the
// indexer already asserts on.
func databaseStatusMode(status *v4.DatabaseStatus) storage.ScannerV4DatabaseStatus_Mode {
	running, runningErr := semver.NewVersion(status.GetRunningVersion())
	expected, expectedErr := semver.NewVersion(status.GetExpectedVersion())

	if runningErr != nil || expectedErr != nil {
		return storage.ScannerV4DatabaseStatus_MODE_INVALID
	}
	if running.Major() == expected.Major() {
		return storage.ScannerV4DatabaseStatus_MODE_NORMAL
	}
	if running.Major() < expected.Major() {
		return storage.ScannerV4DatabaseStatus_MODE_FALLBACK
	}
	return storage.ScannerV4DatabaseStatus_MODE_INVALID
}
