//go:build sql_integration

package datastore

import (
	"testing"
	"time"

	postgresStore "github.com/stackrox/rox/central/imagev2/workloadhistory/internal/store/postgres"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSingletonFeatureFlagDisabled(t *testing.T) {
	t.Setenv(features.ImageWorkloadHistory.EnvVar(), "false")
	assert.Nil(t, Singleton())
}

func TestSingletonFeatureFlagEnabled(t *testing.T) {
	t.Setenv(features.ImageWorkloadHistory.EnvVar(), "true")
	assert.NotNil(t, Singleton())
}

func TestDataStore(t *testing.T) {
	pool := pgtest.ForT(t)
	ds := GetTestPostgresDataStore(t, pool.DB)
	ctx := sac.WithAllAccess(t.Context())

	now := time.Now()
	image1DeploymentOld := newHistoryEntry("image-1", "deployment-old", now.Add(-time.Hour))
	image1DeploymentNew := newHistoryEntry("image-1", "deployment-new", now)
	image2DeploymentOther := newHistoryEntry("image-2", "deployment-other", now.Add(-2*time.Hour))
	entries := []*storage.ImageWorkloadHistory{
		image1DeploymentOld,
		image1DeploymentNew,
		image2DeploymentOther,
	}
	require.NoError(t, ds.Upsert(ctx, entries...))

	noInputResponse, err := ds.GetByImageIDs(ctx, []string{})
	assert.NoError(t, err)
	assert.Nil(t, noInputResponse)

	byImageIDs, err := ds.GetByImageIDs(ctx, []string{"image-1", "image-2", "image-missing"})
	require.NoError(t, err)
	assert.Len(t, byImageIDs, 2)
	// Results are sorted from most recently unlinked to least recently unlinked
	protoassert.SlicesEqual(
		t,
		[]*storage.ImageWorkloadHistory{image1DeploymentNew, image1DeploymentOld},
		byImageIDs["image-1"],
	)
	protoassert.SlicesEqual(
		t,
		[]*storage.ImageWorkloadHistory{image2DeploymentOther},
		byImageIDs["image-2"],
	)
	assert.Empty(t, byImageIDs["image-missing"])

	history, err := ds.GetByImageID(ctx, "image-1")
	require.NoError(t, err)
	// Results are sorted from most recently unlinked to least recently unlinked
	protoassert.SlicesEqual(
		t,
		[]*storage.ImageWorkloadHistory{image1DeploymentNew, image1DeploymentOld},
		history,
	)
}

func TestDataStoreUpsertWithEmptyInput(t *testing.T) {
	pool := pgtest.ForT(t)
	store := postgresStore.New(pool.DB)
	ds := New(store)
	ctx := sac.WithAllAccess(t.Context())

	walkAll := func() []*storage.ImageWorkloadHistory {
		var entries []*storage.ImageWorkloadHistory
		require.NoError(t, store.Walk(ctx, func(entry *storage.ImageWorkloadHistory) error {
			entries = append(entries, entry)
			return nil
		}))
		return entries
	}

	assert.Empty(t, walkAll())

	require.NoError(t, ds.Upsert(ctx))

	assert.Empty(t, walkAll())
}

func newHistoryEntry(imageID, workloadName string, removedAt time.Time) *storage.ImageWorkloadHistory {
	return &storage.ImageWorkloadHistory{
		Id:           uuid.NewV4().String(),
		ImageIdV2:    imageID,
		WorkloadName: workloadName,
		RemovedAt:    protocompat.GetProtoTimestampFromSeconds(removedAt.Unix()),
	}
}
