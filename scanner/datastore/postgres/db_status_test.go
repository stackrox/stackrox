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
	runningMajor, _, _ := strings.Cut(serverVersion, ".")

	status, err := GetDatabaseStatus(ctx, pool)
	require.NoError(t, err)

	assert.Equal(t, runningMajor, status.GetRunningVersion())
	assert.Equal(t, strconv.Itoa(expectedPostgresMajor), status.GetExpectedVersion())
}
