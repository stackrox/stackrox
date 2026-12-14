//go:build sql_integration

package datastore

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackrox/rox/central/imagev2/deploymenthistory"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageDeploymentHistoryWrites(t *testing.T) {
	t.Setenv(features.ImageDeploymentHistory.EnvVar(), "true")

	pool := pgtest.ForT(t)
	ds, err := GetTestPostgresDataStore(t, pool.DB)
	require.NoError(t, err)
	historyDS := deploymenthistory.GetTestPostgresDataStore(t, pool.DB)
	ctx := sac.WithAllAccess(context.Background())

	// Two containers with the same image produce one history entry.
	dep := newTestDeployment(uuid.NewV4().String(), "image-a", "image-a")
	require.NoError(t, ds.UpsertDeployment(ctx, dep))
	history, err := historyDS.GetByImageID(ctx, "image-a")
	require.NoError(t, err)
	assert.Empty(t, history, "an upsert of a new deployment records no history")

	// Swapping the image records the removed image with the old deployment's metadata.
	updated := dep.CloneVT()
	updated.Containers = []*storage.Container{{
		Name:  "container",
		Image: &storage.ContainerImage{IdV2: "image-b"},
	}}
	require.NoError(t, ds.UpsertDeployment(ctx, updated))
	history, err = historyDS.GetByImageID(ctx, "image-a")
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, dep.GetName(), history[0].GetDeploymentName())
	assert.Equal(t, dep.GetId(), history[0].GetDeploymentId())
	assert.Equal(t, dep.GetNamespaceId(), history[0].GetNamespaceId())
	assert.Equal(t, dep.GetClusterId(), history[0].GetClusterId())

	// A no-op update records nothing new.
	require.NoError(t, ds.UpsertDeployment(ctx, updated.CloneVT()))
	history, err = historyDS.GetByImageID(ctx, "image-a")
	require.NoError(t, err)
	assert.Len(t, history, 1)

	// Deleting the deployment records each of its distinct images.
	require.NoError(t, ds.RemoveDeployment(ctx, dep.GetClusterId(), dep.GetId()))
	history, err = historyDS.GetByImageID(ctx, "image-b")
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, dep.GetId(), history[0].GetDeploymentId())

	// Removing a deployment that does not exist records nothing.
	require.NoError(t, ds.RemoveDeployment(ctx, "", uuid.NewV4().String()))
}

func TestImageDeploymentHistoryWritesDisabled(t *testing.T) {
	t.Setenv(features.ImageDeploymentHistory.EnvVar(), "false")

	pool := pgtest.ForT(t)
	ds, err := GetTestPostgresDataStore(t, pool.DB)
	require.NoError(t, err)
	historyDS := deploymenthistory.GetTestPostgresDataStore(t, pool.DB)
	ctx := sac.WithAllAccess(context.Background())

	dep := newTestDeployment(uuid.NewV4().String(), "image-a")
	require.NoError(t, ds.UpsertDeployment(ctx, dep))

	updated := dep.CloneVT()
	updated.Containers = []*storage.Container{{
		Name:  "container",
		Image: &storage.ContainerImage{IdV2: "image-b"},
	}}
	require.NoError(t, ds.UpsertDeployment(ctx, updated))
	require.NoError(t, ds.RemoveDeployment(ctx, dep.GetClusterId(), dep.GetId()))

	history, err := historyDS.GetByImageID(ctx, "image-a")
	require.NoError(t, err)
	assert.Empty(t, history)
}

func newTestDeployment(id string, imageIDs ...string) *storage.Deployment {
	deployment := &storage.Deployment{
		Id:          id,
		Name:        fmt.Sprintf("deployment-%s", id),
		Type:        kubernetes.Deployment,
		Namespace:   "namespace",
		NamespaceId: uuid.NewV4().String(),
		ClusterName: "cluster",
		ClusterId:   uuid.NewV4().String(),
	}
	for i, imageID := range imageIDs {
		deployment.Containers = append(deployment.Containers, &storage.Container{
			Name:  fmt.Sprintf("container-%d", i),
			Image: &storage.ContainerImage{IdV2: imageID},
		})
	}
	return deployment
}
