package scannerv4

import (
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

// databaseStatusMode decides the mode from the two majors the indexer sends. Equal is
// normal. A running major behind the expected one is a fallback.
//
// Everything else is MODE_INVALID: a zero means the version could not be determined,
// and running ahead of expected means the scanner was built wrong, which the indexer
// already asserts on.
func databaseStatusMode(status *v4.DatabaseStatus) storage.ScannerV4DatabaseStatus_Mode {
	running := status.GetRunningVersion()
	expected := status.GetExpectedVersion()

	if running <= 0 || expected <= 0 {
		return storage.ScannerV4DatabaseStatus_MODE_INVALID
	}
	if running == expected {
		return storage.ScannerV4DatabaseStatus_MODE_NORMAL
	}
	if running < expected {
		return storage.ScannerV4DatabaseStatus_MODE_FALLBACK
	}
	return storage.ScannerV4DatabaseStatus_MODE_INVALID
}
