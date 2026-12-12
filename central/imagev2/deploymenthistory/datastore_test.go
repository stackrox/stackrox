//go:build sql_integration

package deploymenthistory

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

func TestDataStoreFeatureFlagDisabled(t *testing.T) {
	t.Setenv(features.ImageDeploymentHistory.EnvVar(), "false")

	ds := New(nil)
	ctx := sac.WithAllAccess(context.Background())

	assert.NoError(t, ds.Insert(ctx, &storage.ImageDeploymentHistory{Id: uuid.NewV4().String()}))

	byImageIDs, err := ds.GetByImageIDs(ctx, []string{"image-1"})
	assert.NoError(t, err)
	assert.Nil(t, byImageIDs)

	history, err := ds.GetByImageID(ctx, "image-1", RetainedEntriesPerImage)
	assert.NoError(t, err)
	assert.Nil(t, history)
}

func TestDataStore(t *testing.T) {
	t.Setenv(features.ImageDeploymentHistory.EnvVar(), "true")

	pool := pgtest.ForT(t)
	ds := GetTestPostgresDataStore(t, pool.DB)
	ctx := sac.WithAllAccess(context.Background())

	now := time.Now()
	entries := []*storage.ImageDeploymentHistory{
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
	assert.Equal(t, "deployment-new", byImageIDs["image-1"][0].GetDeploymentName())
	assert.Equal(t, "deployment-old", byImageIDs["image-1"][1].GetDeploymentName())

	limited, err := ds.GetByImageID(ctx, "image-1", RetainedEntriesPerImage)
	require.NoError(t, err)
	require.Len(t, limited, 1)
	assert.Equal(t, "deployment-new", limited[0].GetDeploymentName())

	all, err := ds.GetByImageID(ctx, "image-1", 0)
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

func newHistoryEntry(imageID, deploymentName string, removedAt time.Time) *storage.ImageDeploymentHistory {
	return &storage.ImageDeploymentHistory{
		Id:             uuid.NewV4().String(),
		ImageIdV2:      imageID,
		DeploymentName: deploymentName,
		RemovedAt:      protocompat.GetProtoTimestampFromSeconds(removedAt.Unix()),
	}
}
