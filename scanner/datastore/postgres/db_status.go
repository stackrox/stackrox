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

	// server_version_num packs the version as major*10000 + minor, so integer division
	// by 10000 is the major. Anything below 10000 is an answer this does not understand,
	// and the zero it yields is how an undetermined version is reported.
	runningMajor := int32(versionNum / 10000)

	// Serving a major this release has no binaries for means expectedPostgresMajor was
	// not raised along with the base image. No upgrade can lead out of it, so break
	// development builds and leave release builds to report it as invalid.
	if runningMajor > expectedPostgresMajor {
		utils.Should(fmt.Errorf("scanner-v4-db serves PostgreSQL %d, ahead of the expected %d", runningMajor, expectedPostgresMajor))
	}

	return &v4.DatabaseStatus{
		RunningVersion:  runningMajor,
		ExpectedVersion: expectedPostgresMajor,
	}, nil
}
