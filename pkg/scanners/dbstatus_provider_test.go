package scanners

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/scanners/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reportingScanner is a Scanner V4 that reports a database status. The embedded
// interface is nil, so any method the provider is not meant to call panics.
type reportingScanner struct {
	types.Scanner

	status *storage.ScannerV4DatabaseStatus
	err    error
	calls  int
}

func (s *reportingScanner) Type() string { return types.ScannerV4 }

func (s *reportingScanner) GetDatabaseStatus(context.Context) (*storage.ScannerV4DatabaseStatus, error) {
	s.calls++
	return s.status, s.err
}

// silentScanner cannot report a database status.
type silentScanner struct {
	types.Scanner

	scannerType string
}

func (s silentScanner) Type() string { return s.scannerType }

type scannerWithDataSource struct {
	scanner types.Scanner
}

func (w scannerWithDataSource) GetScanner() types.Scanner       { return w.scanner }
func (w scannerWithDataSource) DataSource() *storage.DataSource { return nil }

type scannerSet struct {
	Set

	all []types.ImageScannerWithDataSource
}

func (s scannerSet) GetAll() []types.ImageScannerWithDataSource { return s.all }

func setOf(scanners ...types.Scanner) Set {
	var set scannerSet
	for _, scanner := range scanners {
		set.all = append(set.all, scannerWithDataSource{scanner: scanner})
	}
	return set
}

func fallbackStatus() *storage.ScannerV4DatabaseStatus {
	return &storage.ScannerV4DatabaseStatus{
		Mode:                    storage.ScannerV4DatabaseStatus_MODE_FALLBACK,
		RunningPostgresVersion:  "15.17",
		ExpectedPostgresVersion: "16",
	}
}

func TestNewDatabaseStatusProvider(t *testing.T) {
	provider := NewDatabaseStatusProvider(setOf())
	require.NotNil(t, provider)

	_, err := provider.GetDatabaseStatus(context.Background())
	assert.ErrorIs(t, err, ErrNoScannerV4)
}

func TestDatabaseStatusProviderFetch(t *testing.T) {
	cases := map[string]struct {
		scanners    []types.Scanner
		expected    *storage.ScannerV4DatabaseStatus
		expectedErr error
	}{
		"reads the status from the Scanner V4 integration": {
			scanners: []types.Scanner{&reportingScanner{status: fallbackStatus()}},
			expected: fallbackStatus(),
		},
		"skips integrations that are not Scanner V4": {
			scanners: []types.Scanner{
				silentScanner{scannerType: types.Clairify},
				&reportingScanner{status: fallbackStatus()},
			},
			expected: fallbackStatus(),
		},
		"a Scanner V4 that cannot report is not a status": {
			scanners:    []types.Scanner{silentScanner{scannerType: types.ScannerV4}},
			expectedErr: ErrNoScannerV4,
		},
		"no integration at all": {
			expectedErr: ErrNoScannerV4,
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			provider := &databaseStatusProviderImpl{scanners: setOf(c.scanners...), ttl: time.Hour}

			actual, err := provider.GetDatabaseStatus(context.Background())

			if c.expectedErr != nil {
				assert.ErrorIs(t, err, c.expectedErr)
				assert.Nil(t, actual)
				return
			}
			require.NoError(t, err)
			protoassert.Equal(t, c.expected, actual)
		})
	}
}

func TestDatabaseStatusProviderCaching(t *testing.T) {
	scanner := &reportingScanner{status: fallbackStatus()}
	provider := &databaseStatusProviderImpl{scanners: setOf(scanner), ttl: time.Hour}

	first, err := provider.GetDatabaseStatus(context.Background())
	require.NoError(t, err)
	second, err := provider.GetDatabaseStatus(context.Background())
	require.NoError(t, err)

	assert.Equal(t, 1, scanner.calls, "the second read came from the cache")
	protoassert.Equal(t, first, second)
	assert.NotSame(t, first, second, "every caller gets its own copy")
}

func TestDatabaseStatusProviderExpiry(t *testing.T) {
	scanner := &reportingScanner{status: fallbackStatus()}
	provider := &databaseStatusProviderImpl{scanners: setOf(scanner), ttl: 0}

	for range 3 {
		_, err := provider.GetDatabaseStatus(context.Background())
		require.NoError(t, err)
	}

	assert.Equal(t, 3, scanner.calls, "an expired entry is read again")
}

func TestDatabaseStatusProviderCachesErrors(t *testing.T) {
	scanner := &reportingScanner{err: errors.New("indexer unreachable")}
	provider := &databaseStatusProviderImpl{scanners: setOf(scanner), ttl: time.Hour}

	_, firstErr := provider.GetDatabaseStatus(context.Background())
	_, secondErr := provider.GetDatabaseStatus(context.Background())

	require.Error(t, firstErr)
	assert.Equal(t, firstErr, secondErr)
	assert.Equal(t, 1, scanner.calls, "a scanner that failed is left alone until the entry expires")
}

func TestDatabaseStatusProviderDoesNotCacheCancellation(t *testing.T) {
	scanner := &reportingScanner{err: context.Canceled}
	provider := &databaseStatusProviderImpl{scanners: setOf(scanner), ttl: time.Hour}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := provider.GetDatabaseStatus(cancelled)
	require.ErrorIs(t, err, context.Canceled)

	_, err = provider.GetDatabaseStatus(context.Background())
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 2, scanner.calls, "the caller gave up, which says nothing about the scanner")
}

func TestDatabaseStatusProviderDropsStaleAnswer(t *testing.T) {
	provider := &databaseStatusProviderImpl{scanners: setOf(), ttl: time.Hour}
	normal := &storage.ScannerV4DatabaseStatus{Mode: storage.ScannerV4DatabaseStatus_MODE_NORMAL}

	readAt := time.Now()
	_, err := provider.store(readAt, normal, nil)
	require.NoError(t, err)
	_, err = provider.store(readAt.Add(-time.Minute), fallbackStatus(), nil)
	require.NoError(t, err)

	cached, cachedErr, ok := provider.cachedResult()

	require.True(t, ok)
	require.NoError(t, cachedErr)
	protoassert.Equal(t, normal, cached)
}
