//go:build sql_integration

package service

import (
	"context"
	"testing"
	"time"

	deploymentDS "github.com/stackrox/rox/central/deployment/datastore"
	"github.com/stackrox/rox/central/image/datastore/keyfence"
	imageV2PG "github.com/stackrox/rox/central/imagev2/datastore/store/postgres"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	centralPostgres "github.com/stackrox/rox/central/postgres"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListImageWorkloadHistory_PostgresInactiveFilterAndOrphanPrune(t *testing.T) {
	testDB := pgtest.ForT(t)
	ctx := unrestrictedReadCtx()

	imgStore := imageV2PG.New(testDB.DB, false, keyfence.ImageKeyFenceSingleton())
	depStore, err := deploymentDS.GetTestPostgresDataStore(t, testDB.DB)
	require.NoError(t, err)
	historyDS := workloadhistory.New(testDB.DB)
	svc := New(nil, historyDS, testDB.DB)

	activeID := uuid.NewV4().String()
	inactiveID := uuid.NewV4().String()
	neverDeployedID := uuid.NewV4().String()
	orphanID := uuid.NewV4().String()
	depID := uuid.NewV4().String()

	for _, img := range []*storage.ImageV2{
		{Id: activeID, Digest: "sha256:active", Name: &storage.ImageName{FullName: "docker.io/library/alpine:3.20"}},
		{Id: inactiveID, Digest: "sha256:inactive", Name: &storage.ImageName{FullName: "docker.io/library/alpine:3.19"}},
		{Id: neverDeployedID, Digest: "sha256:never", Name: &storage.ImageName{FullName: "docker.io/library/busybox:1.35"}},
	} {
		require.NoError(t, imgStore.Upsert(ctx, img))
	}

	require.NoError(t, depStore.UpsertDeployment(sac.WithAllAccess(context.Background()), &storage.Deployment{
		Id:          depID,
		Name:        "api-rollout",
		Type:        "Deployment",
		Namespace:   "prod",
		ClusterId:   uuid.NewV4().String(),
		ClusterName: "cluster-a",
		Containers: []*storage.Container{
			{Name: "app", Image: &storage.ContainerImage{IdV2: activeID}},
		},
	}))

	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, historyDS.Upsert(ctx,
		workloadhistory.Record{
			ImageIDV2:    inactiveID,
			WorkloadName: "api-rollout",
			WorkloadID:   depID,
			WorkloadType: "Deployment",
			Namespace:    "prod",
			Cluster:      "cluster-a",
			RemovedAt:    now,
		},
		workloadhistory.Record{
			ImageIDV2:    orphanID,
			WorkloadName: "ghost",
			WorkloadType: "Deployment",
			Namespace:    "old",
			Cluster:      "cluster-a",
			RemovedAt:    now,
		},
	))

	// inactive_images_only=true uses NOT EXISTS MatchFieldSubQuery: excludes activeID, returns inactiveID + neverDeployedID.
	resp, err := svc.ListImageWorkloadHistory(ctx, &v2.ListImageWorkloadHistoryRequest{
		InactiveImagesOnly: true,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetImages(), 2)

	byID := make(map[string]*v2.ImageWorkloadHistory, len(resp.GetImages()))
	for _, img := range resp.GetImages() {
		byID[img.GetId()] = img
	}
	assert.NotContains(t, byID, activeID)
	require.Contains(t, byID, inactiveID)
	require.Len(t, byID[inactiveID].GetHistory(), 1)
	assert.Equal(t, "api-rollout", byID[inactiveID].GetHistory()[0].GetWorkloadName())
	assert.Equal(t, "prod", byID[inactiveID].GetHistory()[0].GetNamespace())
	require.Contains(t, byID, neverDeployedID)
	assert.Empty(t, byID[neverDeployedID].GetHistory())

	// RawQuery filter narrows to a single inactive image.
	filtered, err := svc.ListImageWorkloadHistory(ctx, &v2.ListImageWorkloadHistoryRequest{
		InactiveImagesOnly: true,
		Query:              &v2.RawQuery{Query: "Image:docker.io/library/alpine:3.19"},
	})
	require.NoError(t, err)
	require.Len(t, filtered.GetImages(), 1)
	assert.Equal(t, inactiveID, filtered.GetImages()[0].GetId())

	// Orphan pruning deletes orphanID while keeping inactiveID.
	centralPostgres.PruneOrphanedImageWorkloadHistory(ctx, testDB.DB)
	_, orphanFound, err := historyDS.GetByImageID(ctx, orphanID)
	require.NoError(t, err)
	assert.False(t, orphanFound)
	_, keptFound, err := historyDS.GetByImageID(ctx, inactiveID)
	require.NoError(t, err)
	assert.True(t, keptFound)
}
