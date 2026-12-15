package scannerv4

import (
	"testing"

	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDatabaseStatusToStorage(t *testing.T) {
	cases := map[string]struct {
		status   *v4.DatabaseStatus
		expected *storage.ScannerV4DatabaseStatus
	}{
		"scanner did not report": {
			status:   nil,
			expected: nil,
		},
		"database running the major expected": {
			status: &v4.DatabaseStatus{
				RunningVersion:  "16",
				ExpectedVersion: "16",
			},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode:                    storage.ScannerV4DatabaseStatus_MODE_NORMAL,
				RunningPostgresVersion:  "16",
				ExpectedPostgresVersion: "16",
			},
		},
		"database fell back to the previous major": {
			status: &v4.DatabaseStatus{
				RunningVersion:  "15",
				ExpectedVersion: "16",
			},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode:                    storage.ScannerV4DatabaseStatus_MODE_FALLBACK,
				RunningPostgresVersion:  "15",
				ExpectedPostgresVersion: "16",
			},
		},
		"database ahead of the major expected is not normal": {
			status: &v4.DatabaseStatus{
				RunningVersion:  "17",
				ExpectedVersion: "16",
			},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode:                    storage.ScannerV4DatabaseStatus_MODE_FALLBACK,
				RunningPostgresVersion:  "17",
				ExpectedPostgresVersion: "16",
			},
		},
		"database did not state the major it runs": {
			status: &v4.DatabaseStatus{
				RunningVersion:  "",
				ExpectedVersion: "16",
			},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode:                    storage.ScannerV4DatabaseStatus_MODE_INVALID,
				ExpectedPostgresVersion: "16",
			},
		},
		"scanner did not state the major it expects": {
			status: &v4.DatabaseStatus{
				RunningVersion:  "16",
				ExpectedVersion: "",
			},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode:                   storage.ScannerV4DatabaseStatus_MODE_INVALID,
				RunningPostgresVersion: "16",
			},
		},
		"neither major stated": {
			status: &v4.DatabaseStatus{},
			expected: &storage.ScannerV4DatabaseStatus{
				Mode: storage.ScannerV4DatabaseStatus_MODE_INVALID,
			},
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			actual := DatabaseStatusToStorage(c.status)

			if c.expected == nil {
				assert.Nil(t, actual)
				return
			}

			require.NotNil(t, actual)
			assert.NotNil(t, actual.GetLastUpdated(), "every reported status records when it was read")

			actual.LastUpdated = nil
			assert.Equal(t, c.expected, actual)
		})
	}
}
