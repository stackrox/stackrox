//go:build sql_integration

package workloadhistory

import (
	"context"
	"testing"
	"time"

	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkloadHistoryDataStore_Postgres(t *testing.T) {
	testDB := pgtest.ForT(t)
	ds := New(testDB.DB)
	ctx := context.Background()

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	t0 := t1.Add(-time.Minute)
	depID1 := uuid.NewV4().String()
	depID2 := uuid.NewV4().String()

	// 1. Batch upsert with same-batch duplicate image_id_v2 and invalid/empty WorkloadID.
	require.NoError(t, ds.Upsert(ctx,
		Record{ImageIDV2: "img-1", WorkloadName: "older-in-batch", WorkloadID: depID1, WorkloadType: "Deployment", Namespace: "ns-a", Cluster: "c1", RemovedAt: t0},
		Record{ImageIDV2: "img-1", WorkloadName: "newer-in-batch", WorkloadID: depID1, WorkloadType: "Deployment", Namespace: "ns-a", Cluster: "c1", RemovedAt: t1},
		Record{ImageIDV2: "img-2", WorkloadName: "bad-uuid-dep", WorkloadID: "not-a-uuid", WorkloadType: "Job", Namespace: "ns-b", Cluster: "c2", RemovedAt: t1},
	))

	rec1, found, err := ds.GetByImageID(ctx, "img-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "newer-in-batch", rec1.WorkloadName)
	assert.Equal(t, depID1, rec1.WorkloadID)
	assert.Equal(t, t1, rec1.RemovedAt.UTC())

	rec2, found, err := ds.GetByImageID(ctx, "img-2")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "bad-uuid-dep", rec2.WorkloadName)
	assert.Empty(t, rec2.WorkloadID, "invalid UUID should be stored as NULL rather than aborting batch")

	// 2. Older removed_at must NOT overwrite newer record.
	require.NoError(t, ds.Upsert(ctx,
		Record{ImageIDV2: "img-1", WorkloadName: "stale-dep", WorkloadID: depID2, WorkloadType: "Deployment", Namespace: "ns-old", Cluster: "c1", RemovedAt: t0},
	))
	rec1, found, err = ds.GetByImageID(ctx, "img-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "newer-in-batch", rec1.WorkloadName)

	// 3. Newer removed_at overwrites in-place (ON CONFLICT DO UPDATE).
	require.NoError(t, ds.Upsert(ctx,
		Record{ImageIDV2: "img-1", WorkloadName: "latest-dep", WorkloadID: depID2, WorkloadType: "Deployment", Namespace: "ns-new", Cluster: "c2", RemovedAt: t2},
	))
	byIDs, err := ds.GetByImageIDs(ctx, []string{"img-1", "img-2", "missing"})
	require.NoError(t, err)
	require.Len(t, byIDs, 2)
	assert.Equal(t, "latest-dep", byIDs["img-1"].WorkloadName)
	assert.Equal(t, "ns-new", byIDs["img-1"].Namespace)
	assert.Equal(t, depID2, byIDs["img-1"].WorkloadID)

	// 4. Concurrent multi-image upserts in opposite input orders must not deadlock (40P01).
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for g := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ts := t2.Add(time.Duration(idx+1) * time.Second)
			recs := []Record{
				{ImageIDV2: "img-a", WorkloadName: "dep-a", WorkloadType: "Deployment", Namespace: "ns", Cluster: "c1", RemovedAt: ts},
				{ImageIDV2: "img-b", WorkloadName: "dep-b", WorkloadType: "Deployment", Namespace: "ns", Cluster: "c1", RemovedAt: ts},
				{ImageIDV2: "img-c", WorkloadName: "dep-c", WorkloadType: "Deployment", Namespace: "ns", Cluster: "c1", RemovedAt: ts},
			}
			if idx%2 == 1 {
				recs[0], recs[2] = recs[2], recs[0]
			}
			if err := ds.Upsert(ctx, recs...); err != nil {
				errs <- err
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}
