package gatherers

import (
	"context"

	"github.com/stackrox/rox/central/globaldb"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgadmin"
	"github.com/stackrox/rox/pkg/postgres/pgconfig"
	"github.com/stackrox/rox/pkg/telemetry/data"
)

type postgresGatherer struct {
	db          postgres.DB
	adminConfig *postgres.Config
}

func newPostgresGatherer(db postgres.DB, adminConfig *postgres.Config) *postgresGatherer {
	return &postgresGatherer{
		db:          db,
		adminConfig: adminConfig,
	}
}

// Gather returns telemetry information about the Postgres database used by this central
func (d *postgresGatherer) Gather(ctx context.Context) *data.DatabaseStats {
	errorList := errorhelpers.NewErrorList("postgres telemetry gather")
	dbStats := globaldb.CollectPostgresStats(ctx, d.db)
	dbStats.Type = "postgres"

	dbDetails, sizeErr := globaldb.CollectPostgresDatabaseSizes(ctx, d.db, d.adminConfig)
	dbStats.DatabaseDetails = dbDetails
	errorList.AddError(sizeErr)

	// Check Postgres remaining capacity
	if !env.ManagedCentral.BooleanSetting() && !pgconfig.IsExternalDatabase() && sizeErr == nil {
		var totalSize int64
		for _, dbDetail := range dbStats.DatabaseDetails {
			totalSize += dbDetail.DatabaseSize
		}
		dbStats.UsedBytes = totalSize

		availableDBBytes, err := pgadmin.GetRemainingCapacityWithDB(ctx, d.db, totalSize)
		errorList.AddError(err)
		dbStats.AvailableBytes = availableDBBytes
	}

	if !errorList.Empty() {
		dbStats.Errors = errorList.ErrorStrings()
	}

	return dbStats
}
