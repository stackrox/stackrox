package pgadmin

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stackrox/rox/pkg/buildinfo"
	"github.com/stackrox/rox/pkg/postgres"
	pgMocks "github.com/stackrox/rox/pkg/postgres/mocks"
	"github.com/stackrox/rox/pkg/postgres/pgconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestAdminAndClonePoolConfig(t *testing.T) {
	baseCfg, err := postgres.ParseConfig(
		"host=localhost port=5432 dbname=central_active user=postgres pool_min_conns=10 pool_min_idle_conns=5 pool_max_conns=90",
	)
	require.NoError(t, err)

	adminCfg := adminPoolConfig(baseCfg)
	assert.Equal(t, int32(0), adminCfg.MinConns)
	assert.Equal(t, int32(0), adminCfg.MinIdleConns)
	assert.Equal(t, int32(2), adminCfg.MaxConns)
	assert.Equal(t, pgx.QueryExecModeExec, adminCfg.ConnConfig.DefaultQueryExecMode)
	assert.Equal(t, AdminDB, adminCfg.ConnConfig.Database)

	cloneCfg := clonePoolConfig(baseCfg, "central_restore")
	assert.Equal(t, int32(0), cloneCfg.MinConns)
	assert.Equal(t, int32(0), cloneCfg.MinIdleConns)
	assert.Equal(t, int32(90), cloneCfg.MaxConns)
	assert.Equal(t, "central_restore", cloneCfg.ConnConfig.Database)

	// Verify caller's config was not mutated.
	assert.Equal(t, int32(10), baseCfg.MinConns)
	assert.Equal(t, int32(5), baseCfg.MinIdleConns)
	assert.Equal(t, int32(90), baseCfg.MaxConns)
	assert.Equal(t, "central_active", baseCfg.ConnConfig.Database)
}

func TestGetRemainingCapacityWithDB_FallbackOnAcquireError(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	acquireErr := errors.New("acquire failed")
	mockDB.EXPECT().Acquire(gomock.Any()).Return(nil, acquireErr)

	const sizeUsed int64 = 1024
	capBytes, err := GetRemainingCapacityWithDB(context.Background(), mockDB, sizeUsed)
	assert.ErrorIs(t, err, acquireErr)
	assert.Equal(t, pgconfig.GetPostgresCapacity()-sizeUsed, capBytes)
}

func TestGetRemainingCapacityWithDB_ManagedCentral(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "true")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	if buildinfo.ReleaseBuild {
		capBytes, err := GetRemainingCapacityWithDB(context.Background(), mockDB, 1024)
		require.NoError(t, err)
		assert.Equal(t, pgconfig.GetPostgresCapacity(), capBytes)
		return
	}

	assert.Panics(t, func() {
		_, _ = GetRemainingCapacityWithDB(context.Background(), mockDB, 1024)
	})
}
