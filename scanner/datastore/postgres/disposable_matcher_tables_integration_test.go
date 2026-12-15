//go:build scanner_db_integration

package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/quay/claircore/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisposableMatcherTablesFreshDatabaseAndRestart(t *testing.T) {
	ctx := test.Logging(t)
	pool := testDB(t, ctx, "disposable_matcher_fresh_test")
	requireDisposablePostgresSettings(t, ctx, pool)
	t.Setenv(disposableMatcherDBEnv, "true")

	_, err := InitPostgresMatcherStore(ctx, pool, true)
	require.NoError(t, err)
	_, err = InitPostgresMatcherMetadataStore(ctx, pool, true)
	require.NoError(t, err)
	assertMatcherTablesPersistence(t, ctx, pool, "u")

	_, err = pool.Exec(ctx, `INSERT INTO update_operation (updater, kind) VALUES ('test', 'vulnerability')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO last_vuln_update (key, timestamp) VALUES ('test', '2026-12-15T00:00:00Z')`)
	require.NoError(t, err)

	_, err = InitPostgresMatcherMetadataStore(ctx, pool, true)
	require.NoError(t, err, "already-unlogged tables must allow restart with existing data")
	assertMatcherTablesPersistence(t, ctx, pool, "u")
}

func TestDisposableMatcherTablesRefusePopulatedLoggedDatabase(t *testing.T) {
	ctx := test.Logging(t)
	pool := testDB(t, ctx, "disposable_matcher_populated_test")
	_, err := InitPostgresMatcherStore(ctx, pool, true)
	require.NoError(t, err)
	_, err = InitPostgresMatcherMetadataStore(ctx, pool, true)
	require.NoError(t, err)
	assertMatcherTablesPersistence(t, ctx, pool, "p")
	requireDisposablePostgresSettings(t, ctx, pool)

	_, err = pool.Exec(ctx, `INSERT INTO update_operation (updater, kind) VALUES ('existing', 'vulnerability')`)
	require.NoError(t, err)
	t.Setenv(disposableMatcherDBEnv, "true")
	_, err = InitPostgresMatcherMetadataStore(ctx, pool, true)
	require.ErrorContains(t, err, "refusing to make populated matcher table update_operation unlogged")
	assertMatcherTablesPersistence(t, ctx, pool, "p")
}

func requireDisposablePostgresSettings(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var fsync, synchronousCommit string
	require.NoError(t, pool.QueryRow(ctx, "SHOW fsync").Scan(&fsync))
	require.NoError(t, pool.QueryRow(ctx, "SHOW synchronous_commit").Scan(&synchronousCommit))
	if fsync != "off" || synchronousCommit != "off" {
		t.Skipf("disposable matcher table tests require fsync=off and synchronous_commit=off (got fsync=%s, synchronous_commit=%s)", fsync, synchronousCommit)
	}
}

func assertMatcherTablesPersistence(t *testing.T, ctx context.Context, pool *pgxpool.Pool, want string) {
	t.Helper()
	for _, table := range matcherTables {
		var persistence string
		require.NoError(t, pool.QueryRow(ctx, "SELECT relpersistence FROM pg_class WHERE oid = $1::regclass", table).Scan(&persistence))
		assert.Equalf(t, want, persistence, "unexpected persistence for %s", table)
	}
}
