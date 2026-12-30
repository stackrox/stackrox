package e2etests

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stackrox/rox/scanner/datastore/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// vulnUpdateEpoch is the value the last_vuln_update reset migration
// (matcher/migrations/03-reset-last-vuln-update.sql) writes to mark
// vulnerability data as unknown until the next import. Real bundle update
// times are always later than the epoch.
var vulnUpdateEpoch = time.Unix(0, 0).UTC()

// connectMatcherMetadataStore connects to the Scanner V4 DB and returns a
// read-only metadata store. It does NOT run migrations.
//
// For DBs that require auth either set PGPASSWORD env var or add password to connection string.
func connectMatcherMetadataStore(t *testing.T) postgres.MatcherMetadataStore {
	t.Helper()

	// Get database connection string
	connString := os.Getenv("SCANNER_E2E_DB_CONN_STRING")
	if connString == "" {
		connString = "host=127.0.0.1 port=5432 user=postgres sslmode=disable"
	}

	pool, err := postgres.Connect(context.Background(), connString, "test")
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })

	// DO NOT run migrations (not needed) - doMigration=false
	store, err := postgres.InitPostgresMatcherMetadataStore(context.Background(), pool, false)
	require.NoError(t, err)
	return store
}

// TestVulnerabilityBundleUpdates verifies that the Scanner V4 matcher database
// stores a distinct update timestamp per vulnerability bundle and that the
// aggregate last update time equals the oldest bundle timestamp.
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
	store := connectMatcherMetadataStore(t)

	t.Log("Querying vulnerability bundle update times")
	updates, err := store.GetVulnerabilityUpdates(context.Background())
	require.NoError(t, err)
	require.NotEmptyf(t, updates,
		"No vulnerability bundle update times found, verify vulnerability data has been loaded into Scanner V4 DB")

	t.Logf("Found %d vulnerability bundle update times in database", len(updates))

	// Verify that every per-bundle timestamp is later than epoch.
	times := make([]time.Time, 0, len(updates))
	now := time.Now()
	for key, ts := range updates {
		assert.Truef(t, ts.After(vulnUpdateEpoch),
			"Bundle %q update time %v is not after the epoch, i.e. its data was reset but never re-imported", key, ts)
		// Future check with some headroom for clock skew between different systems involved (from CI workflow pushing
		// new bundles to the machine executing this test).
		assert.Falsef(t, ts.After(now.Add(5*time.Minute)), "Bundle %q update time %v is in the future", key, ts)
		times = append(times, ts)
	}

	// Verify that the aggregate timestamp is the oldest timestamp among the per-bundle timestamps.
	t.Log("Querying aggregate last vulnerability update time")
	last, err := store.GetLastVulnerabilityUpdate(context.Background())
	require.NoError(t, err)
	require.Falsef(t, last.IsZero(),
		"No last vulnerability update timestamp found, verify vulnerability data has been loaded into Scanner V4 DB")

	oldest := slices.MinFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	assert.Truef(t, last.Equal(oldest),
		"Aggregate last update time %v is not the oldest per-bundle update time %v", last, oldest)
}
