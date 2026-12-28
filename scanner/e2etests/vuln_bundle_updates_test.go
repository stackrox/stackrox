package e2etests

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stackrox/rox/scanner/datastore/postgres"
	vuln "github.com/stackrox/rox/scanner/matcher/updater/vuln"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// vulnUpdateEpoch is the value the last_vuln_update reset migration
// (matcher/migrations/03-reset-last-vuln-update.sql) writes to mark
// vulnerability data as unknown until the next import. Real bundle update
// times are always later than the epoch.
var vulnUpdateEpoch = time.Unix(0, 0).UTC()

// TestVulnerabilityBundleUpdates verifies that the Scanner V4 matcher database
// stores a distinct update timestamp per vulnerability bundle and that the
// aggregate last update time equals the oldest bundle timestamp.
//
// These are the timestamps reported per source through Central's
// GetVulnDefinitionsInfo and shown in System Health.
//
// The test requires a Scanner V4 DB with vulnerability data loaded, e.g.:
//
// ```sh
// kubectl port-forward -n stackrox svc/scanner-v4-db 5432:5432
//
// export PGPASSWORD="<something>"
// go test -run ^TestVulnerabilityBundleUpdates$ github.com/stackrox/rox/scanner/e2etests -v
// ```
//
// Deployments that gate matcher readiness on the vulnerability load
// (SCANNER_V4_MATCHER_READINESS=vulnerability, the default for CI deployments)
// have completed the initial import by the time the matcher is ready.
func TestVulnerabilityBundleUpdates(t *testing.T) {
	ctx := context.Background()

	// Get database connection string
	//
	// For DBs that require auth either set PGPASSWORD env var or add password to connection string.
	connString := os.Getenv("SCANNER_E2E_DB_CONN_STRING")
	if connString == "" {
		connString = "host=127.0.0.1 port=5432 user=postgres sslmode=disable"
	}

	pool, err := postgres.Connect(ctx, connString, "test")
	require.NoError(t, err)
	defer pool.Close()

	// DO NOT run migrations (not needed) - doMigration=false
	store, err := postgres.InitPostgresMatcherMetadataStore(ctx, pool, false)
	require.NoError(t, err)

	t.Log("Querying vulnerability bundle update times")
	updates, err := store.GetVulnerabilityUpdates(ctx)
	require.NoError(t, err)
	require.NotEmptyf(t, updates, "No vulnerability bundle update times found, verify vulnerability data has been loaded into Scanner V4 DB")

	t.Logf("Found %d vulnerability bundle update times in database", len(updates))

	// keys maps each normalized bundle name back to the raw key it was derived
	// from, to report duplicates with context.
	keys := make(map[string]string, len(updates))
	times := make([]time.Time, 0, len(updates))
	now := time.Now()
	for key, ts := range updates {
		assert.Truef(t, ts.After(vulnUpdateEpoch),
			"Bundle %q update time %v is not after the epoch, i.e. its data was reset but never re-imported", key, ts)
		// Future check with some headroom for clock skew between different systems involved (from CI workflow pushing
		// new bundles to the machine executing this test).
		assert.Falsef(t, ts.After(now.Add(5*time.Minute)), "Bundle %q update time %v is in the future", key, ts)

		name := vuln.BundleName(key)
		assert.NotEmptyf(t, name, "Bundle key %q normalizes to an empty bundle name", key)
		assert.NotContainsf(t, name, "/", "Bundle name %q (from key %q) is not normalized", name, key)
		assert.NotContainsf(t, name, ".", "Bundle name %q (from key %q) is not normalized", name, key)
		if prev, ok := keys[name]; ok {
			assert.Failf(t, "duplicate bundle name", "Bundle keys %q and %q normalize to the same name %q", prev, key, name)
		}
		keys[name] = key
		times = append(times, ts)
	}

	t.Log("Querying aggregate last vulnerability update time")
	last, err := store.GetLastVulnerabilityUpdate(ctx)
	require.NoError(t, err)
	require.Falsef(t, last.IsZero(), "No last vulnerability update timestamp found, verify vulnerability data has been loaded into Scanner V4 DB")

	oldest := slices.MinFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	assert.Truef(t, last.Equal(oldest),
		"Aggregate last update time %v is not the oldest per-bundle update time %v", last, oldest)
}
