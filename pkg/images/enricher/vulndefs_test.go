package enricher

import (
	"context"
	"testing"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/scanners/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// fakeDefsScanner is a minimal scanner whose definitions timestamp can be
// set or made to fail.
type fakeDefsScanner struct {
	scenarioScanner
	defs *timestamppb.Timestamp
	err  error
}

// GetScanner overrides the promoted scenarioScanner method so that
// GetVulnDefinitionsInfo below is the one invoked.
func (f *fakeDefsScanner) GetScanner() types.Scanner { return f }

func (f *fakeDefsScanner) GetVulnDefinitionsInfo() (*v1.VulnDefinitionsInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.defs == nil {
		return &v1.VulnDefinitionsInfo{}, nil
	}
	return &v1.VulnDefinitionsInfo{LastUpdatedTimestamp: f.defs}, nil
}

func TestVulnDefsLatestUpdate(t *testing.T) {
	t.Run("no scanners fails open", func(t *testing.T) {
		var v vulnDefsInfo
		assert.Nil(t, v.latestUpdate(nil))
	})

	t.Run("uses max timestamp across scanners", func(t *testing.T) {
		older := &fakeDefsScanner{defs: timestamppb.New(time.Now().Add(-2 * time.Hour))}
		newer := &fakeDefsScanner{defs: timestamppb.New(time.Now().Add(-1 * time.Hour))}
		var v vulnDefsInfo
		got := v.latestUpdate([]types.ImageScannerWithDataSource{older, newer})
		require.NotNil(t, got)
		assert.Equal(t, newer.defs.AsTime(), got.AsTime())
	})

	t.Run("scanner errors are skipped", func(t *testing.T) {
		broken := &fakeDefsScanner{err: assert.AnError}
		ok := &fakeDefsScanner{defs: timestamppb.New(time.Now().Add(-time.Hour))}
		var v vulnDefsInfo
		got := v.latestUpdate([]types.ImageScannerWithDataSource{broken, ok})
		require.NotNil(t, got)
	})

	t.Run("result is cached for the TTL", func(t *testing.T) {
		f := &fakeDefsScanner{defs: timestamppb.New(time.Now().Add(-time.Hour))}
		var v vulnDefsInfo
		first := v.latestUpdate([]types.ImageScannerWithDataSource{f})
		// Change the scanner's answer; within the TTL the cached value wins.
		f.defs = timestamppb.New(time.Now())
		second := v.latestUpdate([]types.ImageScannerWithDataSource{f})
		assert.Equal(t, first.AsTime(), second.AsTime())
	})

	t.Run("zero timestamp is treated as unavailable", func(t *testing.T) {
		f := &fakeDefsScanner{defs: timestamppb.New(time.Time{})}
		var v vulnDefsInfo
		assert.Nil(t, v.latestUpdate([]types.ImageScannerWithDataSource{f}))
	})
}

func TestScanPredatesDefs(t *testing.T) {
	defs := timestamppb.New(time.Now())
	cases := map[string]struct {
		scanTime *timestamppb.Timestamp
		defs     *timestamppb.Timestamp
		expected bool
	}{
		"scan before defs": {
			scanTime: timestamppb.New(time.Now().Add(-time.Hour)),
			defs:     defs,
			expected: true,
		},
		"scan after defs": {
			scanTime: timestamppb.New(time.Now().Add(time.Hour)),
			defs:     defs,
			expected: false,
		},
		"scan exactly at defs (ambiguous, treated as stale)": {
			scanTime: defs,
			defs:     defs,
			expected: true,
		},
		"no defs timestamp fails open": {
			scanTime: timestamppb.New(time.Now().Add(-time.Hour)),
			defs:     nil,
			expected: false,
		},
		"no scan time fails open": {
			scanTime: nil,
			defs:     defs,
			expected: false,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.expected, scanPredatesDefs(c.scanTime, c.defs))
		})
	}
}

// TestReuseDecisionRespectsDefs wires the defs check through the full V2
// reuse path: a stored scan predating the definitions must not be reused.
func TestReuseDecisionRespectsDefs(t *testing.T) {
	scanner := &scenarioScanner{}
	now := time.Now()

	scanner.setScan(scanWithVulns(now.Add(-2 * time.Hour)))
	scanner.setVulnDefinitions(timestamppb.New(now))

	enricher, stored := setupScenarioEnricher(t, scanner)
	img1 := newScenarioImage()
	_, err := enricher.EnrichImage(context.Background(),
		EnrichmentContext{FetchOpt: UseCachesIfPossible}, img1)
	require.NoError(t, err)
	*stored = img1

	// The scanner now returns different (newer) data.
	scanner.setScan(scanWithVulns(now))
	scanner.setVulnDefinitions(timestamppb.New(now))

	img2 := newScenarioImage()
	result, err := enricher.EnrichImage(context.Background(),
		EnrichmentContext{FetchOpt: UseCachesIfPossible}, img2)
	require.NoError(t, err)
	assert.NotEqual(t, ScanReused, result.ScanResult,
		"a stored scan predating the current definitions must trigger a re-scan")
	// The re-scan happened.
	assert.Equal(t, 2, scanner.callCount())
}

// TestReuseDecisionFailsOpenOnDefsError verifies availability: when the
// definitions timestamp cannot be fetched, stored scans keep being served.
func TestReuseDecisionFailsOpenOnDefsError(t *testing.T) {
	scanner := &scenarioScanner{}
	now := time.Now()

	scanner.setScan(scanWithVulns(now.Add(-2 * time.Hour)))

	enricher, stored := setupScenarioEnricher(t, scanner)
	img1 := newScenarioImage()
	_, err := enricher.EnrichImage(context.Background(),
		EnrichmentContext{FetchOpt: UseCachesIfPossible}, img1)
	require.NoError(t, err)
	*stored = img1

	// Defs timestamp never becomes available; the stored scan is still reused.
	img2 := newScenarioImage()
	result, err := enricher.EnrichImage(context.Background(),
		EnrichmentContext{FetchOpt: UseCachesIfPossible}, img2)
	require.NoError(t, err)
	assert.Equal(t, ScanReused, result.ScanResult)
	assert.Equal(t, 1, scanner.callCount(), "no re-scan when defs info is unavailable")
}
