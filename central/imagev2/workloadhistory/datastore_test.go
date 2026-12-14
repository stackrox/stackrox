//go:build sql_integration

package workloadhistory

import (
	"context"
	"testing"
	"time"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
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

func TestDataStore(t *testing.T) {
	pool := pgtest.ForT(t)
	ds := GetTestPostgresDataStore(t, pool.DB)
	ctx := sac.WithAllAccess(context.Background())

	now := time.Now()
	entries := []*storage.ImageWorkloadHistory{
		newHistoryEntry("image-1", "deployment-old", now.Add(-time.Hour)),
		newHistoryEntry("image-1", "deployment-new", now),
		newHistoryEntry("image-2", "deployment-other", now.Add(-2*time.Hour)),
	}
	require.NoError(t, ds.Insert(ctx, entries...))

	byImageIDs, err := ds.GetByImageIDs(ctx, []string{"image-1", "image-2", "image-missing"})
	require.NoError(t, err)
	require.Len(t, byImageIDs["image-1"], 2)
	require.Len(t, byImageIDs["image-2"], 1)
	assert.Empty(t, byImageIDs["image-missing"])
	assert.Equal(t, "deployment-new", byImageIDs["image-1"][0].GetWorkloadName())
	assert.Equal(t, "deployment-old", byImageIDs["image-1"][1].GetWorkloadName())

	history, err := ds.GetByImageID(ctx, "image-1")
	require.NoError(t, err)
	require.Len(t, history, 2)
	assert.Equal(t, "deployment-new", history[0].GetWorkloadName())
	assert.Equal(t, "deployment-old", history[1].GetWorkloadName())
}

func newHistoryEntry(imageID, workloadName string, removedAt time.Time) *storage.ImageWorkloadHistory {
	return &storage.ImageWorkloadHistory{
		Id:           uuid.NewV4().String(),
		ImageIdV2:    imageID,
		WorkloadName: workloadName,
		RemovedAt:    protocompat.GetProtoTimestampFromSeconds(removedAt.Unix()),
	}
}
