package globaldb

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stackrox/rox/pkg/postgres"
	pgMocks "github.com/stackrox/rox/pkg/postgres/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type fakeDBSizeRow struct {
	name string
	size int64
}

type fakeDBSizeRows struct {
	pgx.Rows
	rows    []fakeDBSizeRow
	idx     int
	scanErr error
	err     error
}

func (f *fakeDBSizeRows) Close()                                       {}
func (f *fakeDBSizeRows) Err() error                                   { return f.err }
func (f *fakeDBSizeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (f *fakeDBSizeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (f *fakeDBSizeRows) Values() ([]any, error)                       { return nil, nil }
func (f *fakeDBSizeRows) RawValues() [][]byte                          { return nil }
func (f *fakeDBSizeRows) Conn() *pgx.Conn                              { return nil }

func (f *fakeDBSizeRows) Next() bool {
	if f.idx < len(f.rows) {
		f.idx++
		return true
	}
	return false
}
func (f *fakeDBSizeRows) Scan(dest ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	row := f.rows[f.idx-1]
	*(dest[0].(*string)) = row.name
	*(dest[1].(*int64)) = row.size
	return nil
}

type fakeSingleSizeRow struct {
	size int64
	err  error
}

func (f fakeSingleSizeRow) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}
	*(dest[0].(*int64)) = f.size
	return nil
}

func TestCollectPostgresDatabaseSizes_Internal(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	rows := &fakeDBSizeRows{
		rows: []fakeDBSizeRow{
			{name: "central_active", size: 1024},
			{name: "postgres", size: 512},
		},
	}
	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(&postgres.Rows{Rows: rows}, nil)

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	require.NoError(t, err)
	require.Len(t, details, 2)
	assert.Equal(t, "central_active", details[0].DatabaseName)
	assert.Equal(t, int64(1024), details[0].DatabaseSize)
	assert.Equal(t, "postgres", details[1].DatabaseName)
	assert.Equal(t, int64(512), details[1].DatabaseSize)
}

func TestCollectPostgresDatabaseSizes_QueryError(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(nil, errors.New("db error"))

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	assert.Error(t, err)
	assert.Empty(t, details)
}

func TestCollectPostgresDatabaseSizes_RowsErr(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	rows := &fakeDBSizeRows{
		rows: []fakeDBSizeRow{{name: "central_active", size: 1024}},
		err:  errors.New("row iteration error"),
	}
	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(&postgres.Rows{Rows: rows}, nil)

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	assert.Error(t, err)
	assert.Len(t, details, 1)
}

func TestCollectPostgresDatabaseSizes_ManagedSingleDB(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "true")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	mockDB.EXPECT().
		QueryRow(gomock.Any(), "SELECT pg_catalog.pg_database_size($1)", "central_active").
		Return(fakeSingleSizeRow{size: 2048})

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	require.NoError(t, err)
	require.Len(t, details, 1)
	assert.Equal(t, "central_active", details[0].DatabaseName)
	assert.Equal(t, int64(2048), details[0].DatabaseSize)
}

func TestCollectPostgresDatabaseStats(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	rows := &fakeDBSizeRows{
		rows: []fakeDBSizeRow{{name: "central_active", size: 4096}},
	}
	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(&postgres.Rows{Rows: rows}, nil)
	mockDB.EXPECT().
		Acquire(gomock.Any()).
		Return(nil, errors.New("acquire failed"))

	CollectPostgresDatabaseStats(context.Background(), mockDB, cfg)
}

func TestCollectPostgresDatabaseSizes_ScanError(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	rows := &fakeDBSizeRows{
		rows:    []fakeDBSizeRow{{name: "central_active", size: 1024}},
		scanErr: errors.New("scan failed"),
	}
	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(&postgres.Rows{Rows: rows}, nil)

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	assert.Error(t, err)
	assert.Empty(t, details)
}

func TestCollectPostgresDatabaseSizes_ManagedSingleDBError(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "true")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	mockDB.EXPECT().
		QueryRow(gomock.Any(), "SELECT pg_catalog.pg_database_size($1)", "central_active").
		Return(fakeSingleSizeRow{err: errors.New("scan failed")})

	details, err := CollectPostgresDatabaseSizes(context.Background(), mockDB, cfg)
	assert.Error(t, err)
	assert.Nil(t, details)
}

func TestCollectPostgresDatabaseStats_QueryErrorSkipsCapacity(t *testing.T) {
	t.Setenv("ROX_MANAGED_CENTRAL", "false")
	ctrl := gomock.NewController(t)
	mockDB := pgMocks.NewMockDB(ctrl)

	cfg, err := postgres.ParseConfig("host=localhost port=5432 dbname=central_active user=postgres")
	require.NoError(t, err)

	mockDB.EXPECT().
		Query(gomock.Any(), "SELECT datname, pg_catalog.pg_database_size(datname) FROM pg_catalog.pg_database").
		Return(nil, errors.New("query failed"))

	// Acquire must not be called when size collection fails.
	CollectPostgresDatabaseStats(context.Background(), mockDB, cfg)
}
