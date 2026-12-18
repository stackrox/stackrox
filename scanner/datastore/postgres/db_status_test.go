//go:build scanner_db_integration

package postgres

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetDatabaseStatus checks the query against a real server
func TestGetDatabaseStatus(t *testing.T) {
	ctx := context.Background()
	pool := testDB(t, ctx, "get_database_status")

	var serverVersion string
	require.NoError(t, pool.QueryRow(ctx, `SHOW server_version`).Scan(&serverVersion))
	major, _, _ := strings.Cut(serverVersion, ".")
	runningMajor, err := strconv.Atoi(major)
	require.NoError(t, err)

	status, err := GetDatabaseStatus(ctx, pool)
	require.NoError(t, err)

	assert.Equal(t, int32(runningMajor), status.GetRunningVersion())
	assert.EqualValues(t, expectedPostgresMajor, status.GetExpectedVersion())
}
