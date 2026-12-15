package postgres

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
)

// expectedPostgresMajor is the PostgreSQL major version this release expects
// scanner-v4-db to serve. It must match the base image of Dockerfiles,
// which TestExpectedPostgresMajor enforces.
const expectedPostgresMajor = 16

// server_version_num is an integer the server derives itself, e.g. 150020 for 15.20.
const databaseStatusQuery = `SELECT current_setting('server_version_num')::int`

// GetDatabaseStatus reports the PostgreSQL major version the pool is connected to and the
// one this release expects.
func GetDatabaseStatus(ctx context.Context, pool *pgxpool.Pool) (*v4.DatabaseStatus, error) {
	var versionNum int

	row := pool.QueryRow(ctx, databaseStatusQuery)
	if err := row.Scan(&versionNum); err != nil {
		return nil, fmt.Errorf("querying database version: %w", err)
	}

	var runningMajor string
	if major := versionNum / 10000; major > 0 {
		runningMajor = strconv.Itoa(major)
	}

	return &v4.DatabaseStatus{
		RunningVersion:  runningMajor,
		ExpectedVersion: strconv.Itoa(expectedPostgresMajor),
	}, nil
}
