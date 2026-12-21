package workloadhistory

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/uuid"
)

const (
	upsertLastWorkloadSQL = `
		INSERT INTO ` + schema.ImageLastWorkloadsTableName + `
			(image_id_v2, workload_name, workload_id, workload_type, namespace, cluster, removed_at)
		SELECT
			t.image_id_v2, t.workload_name, NULLIF(t.workload_id, '')::uuid, t.workload_type, t.namespace, t.cluster, t.removed_at
		FROM UNNEST($1::varchar[], $2::varchar[], $3::varchar[], $4::varchar[], $5::varchar[], $6::varchar[], $7::timestamp[])
			AS t(image_id_v2, workload_name, workload_id, workload_type, namespace, cluster, removed_at)
		ON CONFLICT (image_id_v2) DO UPDATE SET
			workload_name = EXCLUDED.workload_name,
			workload_id   = EXCLUDED.workload_id,
			workload_type = EXCLUDED.workload_type,
			namespace     = EXCLUDED.namespace,
			cluster       = EXCLUDED.cluster,
			removed_at    = EXCLUDED.removed_at
		WHERE EXCLUDED.removed_at >= ` + schema.ImageLastWorkloadsTableName + `.removed_at`

	selectByImageIDsSQL = `
		SELECT image_id_v2, workload_name, workload_id, workload_type, namespace, cluster, removed_at
		FROM ` + schema.ImageLastWorkloadsTableName + `
		WHERE image_id_v2 = ANY($1)`

	selectByImageIDSQL = `
		SELECT image_id_v2, workload_name, workload_id, workload_type, namespace, cluster, removed_at
		FROM ` + schema.ImageLastWorkloadsTableName + `
		WHERE image_id_v2 = $1`
)

type datastoreImpl struct {
	db postgres.DB
}

func (ds *datastoreImpl) Upsert(ctx context.Context, records ...Record) error {
	if len(records) == 0 {
		return nil
	}
	// Deduplicate by ImageIDV2 within the batch so Postgres ON CONFLICT never hits the same key twice in one command.
	deduped := make(map[string]Record, len(records))
	for _, r := range records {
		if r.ImageIDV2 == "" {
			continue
		}
		if prev, ok := deduped[r.ImageIDV2]; !ok || !r.RemovedAt.Before(prev.RemovedAt) {
			deduped[r.ImageIDV2] = r
		}
	}
	if len(deduped) == 0 {
		return nil
	}

	n := len(deduped)
	imageIDs := make([]string, 0, n)
	names := make([]string, 0, n)
	workloadIDs := make([]string, 0, n)
	types := make([]string, 0, n)
	namespaces := make([]string, 0, n)
	clusters := make([]string, 0, n)
	removedAts := make([]time.Time, 0, n)

	// Sort by primary key so concurrent multi-image upserts lock rows in deterministic order (avoids PG 40P01 deadlocks).
	for _, imageID := range slices.Sorted(maps.Keys(deduped)) {
		r := deduped[imageID]
		workloadID := ""
		if r.WorkloadID != "" {
			if _, err := uuid.FromString(r.WorkloadID); err == nil {
				workloadID = r.WorkloadID
			}
		}
		imageIDs = append(imageIDs, r.ImageIDV2)
		names = append(names, r.WorkloadName)
		workloadIDs = append(workloadIDs, workloadID)
		types = append(types, r.WorkloadType)
		namespaces = append(namespaces, r.Namespace)
		clusters = append(clusters, r.Cluster)
		removedAts = append(removedAts, r.RemovedAt.UTC())
	}

	_, err := ds.db.Exec(ctx, upsertLastWorkloadSQL, imageIDs, names, workloadIDs, types, namespaces, clusters, removedAts)
	return err
}

func (ds *datastoreImpl) GetByImageIDs(ctx context.Context, imageIDs []string) (map[string]Record, error) {
	if len(imageIDs) == 0 {
		return nil, nil
	}
	rows, err := ds.db.Query(ctx, selectByImageIDsSQL, imageIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]Record, len(imageIDs))
	for rows.Next() {
		var r Record
		var workloadID sql.NullString
		if err := rows.Scan(&r.ImageIDV2, &r.WorkloadName, &workloadID, &r.WorkloadType, &r.Namespace, &r.Cluster, &r.RemovedAt); err != nil {
			return nil, err
		}
		r.WorkloadID = workloadID.String
		out[r.ImageIDV2] = r
	}
	return out, rows.Err()
}

func (ds *datastoreImpl) GetByImageID(ctx context.Context, imageID string) (Record, bool, error) {
	if imageID == "" {
		return Record{}, false, nil
	}
	var r Record
	var workloadID sql.NullString
	err := ds.db.QueryRow(ctx, selectByImageIDSQL, imageID).Scan(
		&r.ImageIDV2, &r.WorkloadName, &workloadID, &r.WorkloadType, &r.Namespace, &r.Cluster, &r.RemovedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	r.WorkloadID = workloadID.String
	return r, true, nil
}
