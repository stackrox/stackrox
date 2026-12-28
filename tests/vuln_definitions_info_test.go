//go:build test_e2e

package tests

import (
	"context"
	"slices"
	"testing"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/testutils/centralgrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// vulnUpdateEpoch is the value the Scanner V4 last_vuln_update reset
// migration writes to mark vulnerability data as unknown until the next
// import. Central reports such timestamps as unset, so any timestamp present
// in the response is expected to be later than the epoch.
var vulnUpdateEpoch = time.Unix(0, 0).UTC()

// skipUnlessScannerV4Enabled skips the test unless Central reports the
// ROX_SCANNER_V4 feature flag as enabled.
func skipUnlessScannerV4Enabled(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn := centralgrpc.GRPCConnectionToCentral(t)
	resp, err := v1.NewFeatureFlagServiceClient(conn).GetFeatureFlags(ctx, &v1.Empty{})
	require.NoError(t, err, "failed to retrieve feature flags")

	envVar := features.ScannerV4.EnvVar()
	for _, flag := range resp.GetFeatureFlags() {
		if flag.GetEnvVar() == envVar {
			if !flag.GetEnabled() {
				t.Skipf("%s is disabled on Central", envVar)
			}
			return
		}
	}
	t.Skipf("feature flag %s not reported by Central", envVar)
}

// TestVulnDefinitionsInfoSources verifies that Central reports the last
// update time of each Scanner V4 vulnerability source through
// GetVulnDefinitionsInfo, the API the System Health vulnerability definitions
// view is built on. Sources must be present with normalized, unique names
// that are sorted, and every timestamp must be set, post-epoch, and not in
// the future.
//
// CI deployments gate matcher readiness on the vulnerability load
// (SCANNER_V4_MATCHER_READINESS=vulnerability), so the test runs after the
// initial import completed and asserts the settled state.
func TestVulnDefinitionsInfoSources(t *testing.T) {
	skipUnlessScannerV4Enabled(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	conn := centralgrpc.GRPCConnectionToCentral(t)
	resp, err := v1.NewIntegrationHealthServiceClient(conn).GetVulnDefinitionsInfo(ctx, &v1.VulnDefinitionsInfoRequest{
		Component: v1.VulnDefinitionsInfoRequest_SCANNER_V4,
	})
	require.NoError(t, err, "failed to obtain vulnerability definitions information")

	sources := resp.GetSources()
	require.NotEmptyf(t, sources, "expected vulnerability definition sources for Scanner V4, got none")

	names := make(map[string]struct{}, len(sources))
	sortedNames := make([]string, 0, len(sources))
	now := time.Now()
	for _, source := range sources {
		name := source.GetName()
		require.NotEmptyf(t, name, "vulnerability source has an empty name")
		assert.NotContainsf(t, name, "/", "vulnerability source name %q is not normalized", name)
		assert.NotContainsf(t, name, ".", "vulnerability source name %q is not normalized", name)
		_, duplicate := names[name]
		assert.Falsef(t, duplicate, "duplicate vulnerability source name %q", name)
		names[name] = struct{}{}
		sortedNames = append(sortedNames, name)

		ts := source.GetLastUpdatedTimestamp()
		require.NotNilf(t, ts, "vulnerability source %q has no last update timestamp", name)
		updateTime := ts.AsTime()
		assert.Truef(t, updateTime.After(vulnUpdateEpoch),
			"vulnerability source %q update time %v is not after the epoch", name, updateTime)
		assert.Falsef(t, updateTime.After(now.Add(5*time.Minute)),
			"vulnerability source %q update time %v is in the future", name, updateTime)
	}

	// Contract of the GetVulnDefinitionsInfo() API includes the sources being sorted alphabetically. UI depends
	// on this, so we test it.
	assert.Truef(t, slices.IsSorted(sortedNames), "vulnerability sources are not sorted by name: %v", sortedNames)
}
