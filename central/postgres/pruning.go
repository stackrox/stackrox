package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgutils"
	"github.com/stackrox/rox/pkg/postgres/schema"
)

const (
	pruneClusterHealthStatusesStmt = `DELETE FROM cluster_health_statuses child WHERE NOT EXISTS
		(SELECT 1 FROM clusters parent WHERE
		child.Id = parent.Id)`

	getAllOrphanedAlerts = `SELECT id FROM alerts WHERE lifecyclestage = 0 and state = 0 and time < now() at time zone 'utc' - INTERVAL '%d MINUTES' and NOT EXISTS
		(SELECT 1 FROM deployments WHERE alerts.deployment_id = deployments.Id)`

	getAllOrphanedPods = `SELECT id FROM pods WHERE NOT EXISTS
		(SELECT 1 FROM clusters WHERE pods.clusterid = clusters.Id)`

	getAllOrphanedNodes = `SELECT id FROM nodes WHERE NOT EXISTS
		(SELECT 1 FROM clusters WHERE nodes.clusterid = clusters.Id)`

	getAllOrphanedDeployments = `SELECT id, clusterid FROM deployments WHERE NOT EXISTS
		(SELECT 1 FROM clusters WHERE deployments.clusterid = clusters.Id)`

	getOrphanedProcessesByDeployment = `SELECT id FROM process_indicators pi WHERE NOT EXISTS
		(SELECT 1 FROM deployments WHERE pi.deploymentid = deployments.Id) AND
		(signal_time < now() AT time zone 'utc' - INTERVAL '%d MINUTES' OR signal_time IS NULL)`

	getOrphanedProcessesByPod = `SELECT id FROM process_indicators pi WHERE NOT EXISTS
		(SELECT 1 FROM pods WHERE pi.poduid = pods.Id) AND
		(signal_time < now() AT time zone 'utc' - INTERVAL '%d MINUTES' OR signal_time IS NULL)`

	// (snapshots.reportstatus_runstate = 2 OR snapshots.reportstatus_runstate = 3 OR snapshots.reportstatus_runstate = 4)
	// ...gives us the report jobs that are in final state.
	//
	// (SELECT MAX(latest.reportstatus_completedat) FROM ` + schema.ReportSnapshotsTableName + ` latest
	// WHERE latest.reportstatus_completedat IS NOT NULL
	// AND snapshots.reportconfigurationid = latest.reportconfigurationid
	// AND latest.reportstatus_runstate = 3
	// GROUP BY latest.reportstatus_reportnotificationmethod, latest.reportstatus_reportrequesttype)
	//	...gives us the last successful report job for each config, for each notificated method, and each request type.
	//
	// (SELECT 1 FROM ` + schema.BlobsTableName + ` blobs
	//	WHERE blobs.name not ilike '%/snapshots.reportid')
	// ...tells us if the report still exists in the blob store.
	//
	// (reportstatus_completedat < now() AT time zone 'utc' - INTERVAL '%d MINUTES')
	// ...gives us the reports that are outside the retention window.
	pruneOldReportHistory = `DELETE FROM ` + schema.ReportSnapshotsTableName + ` WHERE reportid IN
		(
			SELECT snapshots.reportid FROM ` + schema.ReportSnapshotsTableName + ` snapshots
			WHERE (snapshots.reportstatus_runstate = 2 OR snapshots.reportstatus_runstate = 3 OR snapshots.reportstatus_runstate = 4)
			AND snapshots.reportstatus_completedat NOT IN
			(
				SELECT MAX(latest.reportstatus_completedat) FROM ` + schema.ReportSnapshotsTableName + ` latest
				WHERE latest.reportstatus_completedat IS NOT NULL
				AND snapshots.reportconfigurationid = latest.reportconfigurationid
				AND latest.reportstatus_runstate = 3
				GROUP BY latest.reportstatus_reportnotificationmethod, latest.reportstatus_reportrequesttype
			)
			AND NOT EXISTS
			(
				SELECT 1 FROM ` + schema.BlobsTableName + ` blobs
				WHERE blobs.name ilike CONCAT('%%/',snapshots.reportid)
			)
			AND (snapshots.reportstatus_completedat < now() AT time zone 'utc' - INTERVAL '%d MINUTES')
		)`

	// (snapshots.reportstatus_runstate = 2 OR snapshots.reportstatus_runstate = 3 OR snapshots.reportstatus_runstate = 4 OR snapshots.reportstatus_runstate = 5 OR snapshots.reportstatus_runstate = 6 OR snapshots.reportstatus_runstate = 7)
	// ...gives us the report jobs that are in final state.
	//
	// (SELECT MAX(latest.reportstatus_completedat) FROM ` + schema.ReportSnapshotsTableName + ` latest
	// WHERE latest.reportstatus_completedat IS NOT NULL
	// AND snapshots.reportconfigurationid = latest.reportconfigurationid
	// AND latest.reportstatus_runstate = 3
	// GROUP BY latest.reportstatus_reportnotificationmethod, latest.reportstatus_reportrequesttype)
	//	...gives us the last successful report job for each config, for each notificated method, and each request type.
	//
	// (SELECT 1 FROM ` + schema.BlobsTableName + ` blobs
	//	WHERE blobs.name not ilike '%/snapshots.reportid')
	// ...tells us if the report still exists in the blob store.
	//
	// (reportstatus_completedat < now() AT time zone 'utc' - INTERVAL '%d MINUTES')
	// ...gives us the reports that are outside the retention window.
	pruneOldComplianceReportHistory = `DELETE FROM ` + schema.ComplianceOperatorReportSnapshotV2TableName + ` WHERE reportid IN
		(
			SELECT snapshots.reportid FROM ` + schema.ComplianceOperatorReportSnapshotV2TableName + ` snapshots
			WHERE (snapshots.reportstatus_runstate IN (2, 3, 4, 5, 6, 7))
			AND snapshots.reportstatus_completedat NOT IN
			(
				SELECT MAX(latest.reportstatus_completedat) FROM ` + schema.ComplianceOperatorReportSnapshotV2TableName + ` latest
				WHERE latest.reportstatus_completedat IS NOT NULL
				AND snapshots.scanconfigurationid = latest.scanconfigurationid
				AND latest.reportstatus_runstate = 3
				GROUP BY latest.reportstatus_reportnotificationmethod, latest.reportstatus_reportrequesttype
			)
			AND NOT EXISTS
			(
				SELECT 1 FROM ` + schema.BlobsTableName + ` blobs
				WHERE blobs.name ilike CONCAT('%%/',snapshots.reportid)
			)
			AND (snapshots.reportstatus_completedat < now() AT time zone 'utc' - INTERVAL '%d MINUTES')
		)`

	// Delete the log imbues with old timestamp
	pruneLogImbues = `DELETE FROM log_imbues WHERE timestamp < now() at time zone 'utc' - INTERVAL '%d MINUTES'`

	pruneAdministrationEvents = `DELETE FROM %s WHERE lastoccurredat < now() at time zone 'utc' - INTERVAL '%d MINUTES'`

	pruneDiscoveredClusters = `DELETE FROM %s WHERE lastupdatedat < now() at time zone 'utc' - INTERVAL '%d MINUTES'`

	pruneInvalidAPITokens = `DELETE FROM %s WHERE
		(
			revoked = TRUE OR
			expiration < now() at time zone 'utc' - INTERVAL '%d MINUTES'
		)` // #nosec G101

	inactiveImageIdentifiersQuery = `SELECT img.id, img.digest, img.name_fullname
		FROM images_v2 img
		WHERE img.lastupdated < now() AT TIME ZONE 'utc' - INTERVAL '%d DAYS'
		AND NOT EXISTS (
			SELECT 1 FROM deployments_containers dc
			WHERE dc.image_idv2 = img.id
		)`

	// Keep only the newest K entries per image.
	//
	// The inner (SELECT DISTINCT imageidv2 ...) is the list of images. CROSS JOIN LATERAL runs
	// the subquery on its right once per image and lets it see that image's ID, so for each
	// image it returns that image's newest K entry IDs (newest first, LIMIT $1). The outer
	// NOT EXISTS then deletes every history row whose ID is not among those kept IDs.
	pruneImageDeploymentHistory = `DELETE FROM ` + schema.ImageDeploymentHistoriesTableName + ` h
		WHERE NOT EXISTS (
			SELECT 1
			FROM (SELECT DISTINCT imageidv2 FROM ` + schema.ImageDeploymentHistoriesTableName + `) images
			CROSS JOIN LATERAL (
				SELECT newest.id
				FROM ` + schema.ImageDeploymentHistoriesTableName + ` newest
				WHERE newest.imageidv2 = images.imageidv2
				ORDER BY newest.removedat DESC, newest.id DESC
				LIMIT $1
			) kept
			WHERE kept.id = h.id
		)`

	pruneOrphanedImageDeploymentHistory = `DELETE FROM ` + schema.ImageDeploymentHistoriesTableName + ` h
		WHERE NOT EXISTS (SELECT 1 FROM ` + schema.ImagesV2TableName + ` i WHERE i.id = h.imageidv2)`
)

var (
	orphanedQueryTimeout = env.PruneOrphanedQueryTimeout.DurationSetting()

	pruningTimeout = env.PostgresDefaultPruningStatementTimeout.DurationSetting()

	log = logging.LoggerForModule()
)

// PruneClusterHealthStatuses - prunes cluster health statuses.
// TODO (ROX-12711):  This will no longer be necessary when the foreign keys are added back
func PruneClusterHealthStatuses(ctx context.Context, pool postgres.DB) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	if _, err := pool.Exec(pruneCtx, pruneClusterHealthStatusesStmt); err != nil {
		log.Errorf("failed to prune cluster health statuses: %v", err)
	}
}

func getOrphanedIDs(ctx context.Context, pool postgres.DB, query string) ([]string, error) {
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get orphaned alerts")
	}
	return pgutils.ScanStrings(rows)
}

// GetOrphanedAlertIDs returns the alert IDs for alerts that are orphaned, so they can be resolved.
func GetOrphanedAlertIDs(ctx context.Context, pool postgres.DB, orphanWindow time.Duration) ([]string, error) {
	return pgutils.Retry2(ctx, func() ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		query := fmt.Sprintf(getAllOrphanedAlerts, int(orphanWindow.Minutes()))
		return getOrphanedIDs(ctx, pool, query)
	})
}

// GetOrphanedPodIDs returns the pod IDs for pods that are orphaned, so they can be removed.
func GetOrphanedPodIDs(ctx context.Context, pool postgres.DB) ([]string, error) {
	return pgutils.Retry2(ctx, func() ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		return getOrphanedIDs(ctx, pool, getAllOrphanedPods)
	})
}

// GetOrphanedNodeIDs returns the node ids that have a cluster that has been removed.
func GetOrphanedNodeIDs(ctx context.Context, pool postgres.DB) ([]string, error) {
	return pgutils.Retry2(ctx, func() ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		return getOrphanedIDs(ctx, pool, getAllOrphanedNodes)
	})
}

// OrphanedDeployment holds a deployment id with its clusterid
type OrphanedDeployment struct {
	ID        string
	ClusterID string
}

// GetOrphanedDeploymentIDs returns the deployments that have a cluster that has been removed.
func GetOrphanedDeploymentIDs(ctx context.Context, pool postgres.DB) ([]OrphanedDeployment, error) {
	return pgutils.Retry2(ctx, func() ([]OrphanedDeployment, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		rows, err := pool.Query(ctx, getAllOrphanedDeployments)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get orphaned deployments")
		}
		return pgx.CollectRows(rows, func(r pgx.CollectableRow) (OrphanedDeployment, error) {
			var d OrphanedDeployment
			// clusterid is nullable; scan into a pointer so a NULL does not abort the pruning cycle.
			var clusterID *string
			if err := r.Scan(&d.ID, &clusterID); err != nil {
				return OrphanedDeployment{}, errors.Wrap(err, "scanning orphaned deployment")
			}
			if clusterID != nil {
				d.ClusterID = *clusterID
			}
			return d, nil
		})
	})
}

// GetOrphanedProcessIDsByDeployment returns the process ids that have a deployment that has been removed.
func GetOrphanedProcessIDsByDeployment(ctx context.Context, pool postgres.DB, orphanWindow time.Duration) ([]string, error) {
	return pgutils.Retry2(ctx, func() ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		query := fmt.Sprintf(getOrphanedProcessesByDeployment, int(orphanWindow.Minutes()))
		return getOrphanedIDs(ctx, pool, query)
	})
}

// GetOrphanedProcessIDsByPod returns the process ids that have a pod that has been removed.
func GetOrphanedProcessIDsByPod(ctx context.Context, pool postgres.DB, orphanWindow time.Duration) ([]string, error) {
	return pgutils.Retry2(ctx, func() ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		query := fmt.Sprintf(getOrphanedProcessesByPod, int(orphanWindow.Minutes()))
		return getOrphanedIDs(ctx, pool, query)
	})
}

// PruneReportHistory prunes report history as per specified retentionDuration and a few static criteria.
func PruneReportHistory(ctx context.Context, pool postgres.DB, retentionDuration time.Duration) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	query := fmt.Sprintf(pruneOldReportHistory, int(retentionDuration.Minutes()))
	if _, err := pool.Exec(pruneCtx, query); err != nil {
		log.Errorf("failed to prune report history: %v", err)
	}
}

// PruneComplianceReportHistory prunes compliance report history as per specified retentionDuration and a few static criteria.
func PruneComplianceReportHistory(ctx context.Context, pool postgres.DB, retentionDuration time.Duration) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	query := fmt.Sprintf(pruneOldComplianceReportHistory, int(retentionDuration.Minutes()))
	if _, err := pool.Exec(pruneCtx, query); err != nil {
		log.Errorf("failed to prune compliance report history: %v", err)
	}
}

// PruneLogImbues prunes old log imbues.
func PruneLogImbues(ctx context.Context, pool postgres.DB, orphanWindow time.Duration) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	query := fmt.Sprintf(pruneLogImbues, int(orphanWindow.Minutes()))
	if _, err := pool.Exec(pruneCtx, query); err != nil {
		log.Errorf("failed to prune log imbues: %v", err)
	}
}

// PruneAdministrationEvents prunes administration events that have occurred before the specified retention duration.
func PruneAdministrationEvents(ctx context.Context, pool postgres.DB, retentionDuration time.Duration) {
	query := fmt.Sprintf(pruneAdministrationEvents, schema.AdministrationEventsTableName,
		int(retentionDuration.Minutes()))
	if _, err := pool.Exec(ctx, query); err != nil {
		log.Errorf("failed to prune administration events: %v", err)
	}
}

// PruneDiscoveredClusters prunes discovered clusters that haven't been updated since the retention duration.
func PruneDiscoveredClusters(ctx context.Context, pool postgres.DB, retentionDuration time.Duration) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	query := fmt.Sprintf(pruneDiscoveredClusters, schema.DiscoveredClustersTableName,
		int(retentionDuration.Minutes()))
	if _, err := pool.Exec(pruneCtx, query); err != nil {
		log.Errorf("failed to prune discovered clusters: %v", err)
	}
}

// PruneImageDeploymentHistory keeps only the newest keepPerImage entries per image.
func PruneImageDeploymentHistory(ctx context.Context, pool postgres.DB, keepPerImage int) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	if _, err := pool.Exec(pruneCtx, pruneImageDeploymentHistory, keepPerImage); err != nil {
		log.Errorf("failed to prune image deployment history: %v", err)
	}
}

// PruneOrphanedImageDeploymentHistory removes history entries whose image no longer exists.
func PruneOrphanedImageDeploymentHistory(ctx context.Context, pool postgres.DB) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	if _, err := pool.Exec(pruneCtx, pruneOrphanedImageDeploymentHistory); err != nil {
		log.Errorf("failed to prune orphaned image deployment history: %v", err)
	}
}

// PruneInvalidAPITokens prunes expired or revoked API tokens.
func PruneInvalidAPITokens(ctx context.Context, pool postgres.DB, retentionDuration time.Duration) {
	pruneCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, pruningTimeout)
	defer cancel()

	query := fmt.Sprintf(pruneInvalidAPITokens,
		schema.APITokensTableName,
		int(retentionDuration.Minutes()),
	)
	if _, err := pool.Exec(pruneCtx, query); err != nil {
		log.Errorf("failed to prune invalid api tokens: %v", err)
	}
}

// ImageIdentifier holds the id, digest, and full name of an image.
type ImageIdentifier struct {
	ID       string
	Digest   string
	FullName string
}

// GetInactiveImageIdentifiers returns images that are older than retentionDays and have no
// deployment container referencing them.
func GetInactiveImageIdentifiers(ctx context.Context, pool postgres.DB, retentionDays int) ([]*ImageIdentifier, error) {
	return pgutils.Retry2(ctx, func() ([]*ImageIdentifier, error) {
		ctx, cancel := context.WithTimeout(ctx, orphanedQueryTimeout)
		defer cancel()

		query := fmt.Sprintf(inactiveImageIdentifiersQuery, retentionDays)
		rows, err := pool.Query(ctx, query)
		if err != nil {
			return nil, errors.Wrap(err, "failed to get inactive image identifiers")
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*ImageIdentifier, error) {
			var img ImageIdentifier
			if err := row.Scan(&img.ID, &img.Digest, &img.FullName); err != nil {
				return nil, errors.Wrap(err, "scanning image identifier")
			}
			return &img, nil
		})
	})
}
