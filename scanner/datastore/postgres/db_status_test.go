//go:build scanner_db_integration

package postgres

import (
	"context"
	"fmt"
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

	status, err := GetDatabaseStatus(ctx, pool)
	require.NoError(t, err)

	assert.True(t, strings.HasPrefix(serverVersion, status.GetRunningVersion()),
		"reported %q is not how the server names itself, %q", status.GetRunningVersion(), serverVersion)
	assert.Equal(t, fmt.Sprintf("%d", expectedPostgresMajor), status.GetExpectedVersion())
}
