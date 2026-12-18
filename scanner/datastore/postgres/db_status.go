package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/pkg/utils"
)

// expectedPostgresMajor is the PostgreSQL major version this release expects
// scanner-v4-db to serve. It must match the base image of Dockerfiles,
// which TestExpectedPostgresMajor enforces.
const expectedPostgresMajor = 16

// server_version_num packs the version as major*10000 + minor, e.g. 150017 for 15.17.
const databaseStatusQuery = `SELECT current_setting('server_version_num')::int`

// GetDatabaseStatus reports the PostgreSQL version the pool is connected to and the major
// this release expects.
func GetDatabaseStatus(ctx context.Context, pool *pgxpool.Pool) (*v4.DatabaseStatus, error) {
	var versionNum int

	row := pool.QueryRow(ctx, databaseStatusQuery)
	if err := row.Scan(&versionNum); err != nil {
		return nil, fmt.Errorf("querying database version: %w", err)
	}

	runningMajor := versionNum / 10000

	// Serving a major this release has no binaries for means expectedPostgresMajor was
	// not raised along with the base image. No upgrade can lead out of it, so break
	// development builds and leave release builds to report it as invalid.
	if runningMajor > expectedPostgresMajor {
		utils.Should(fmt.Errorf("scanner-v4-db serves PostgreSQL %d, ahead of the expected %d", runningMajor, expectedPostgresMajor))
	}

	return &v4.DatabaseStatus{
		RunningVersion:  fmt.Sprintf("%d.%d", runningMajor, versionNum%10000),
		ExpectedVersion: fmt.Sprintf("%d", expectedPostgresMajor),
	}, nil
}
