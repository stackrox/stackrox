//go:build sql_integration

package views_test

import (
	"context"
	"testing"
	"time"

	deploymentDS "github.com/stackrox/rox/central/deployment/datastore"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	imageV2Views "github.com/stackrox/rox/central/imagev2/views"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestImageIdentityView(t *testing.T) {
	suite.Run(t, new(ImageIdentityViewTestSuite))
}

type ImageIdentityViewTestSuite struct {
	suite.Suite
}

func (s *ImageIdentityViewTestSuite) SetupSuite() {
	testutils.MustUpdateFeature(s.T(), features.ImageWorkloadHistory, true)
}

func (s *ImageIdentityViewTestSuite) TestList() {
	pool := pgtest.ForT(s.T())
	ctx := sac.WithAllAccess(context.Background())
	now := time.Now()

	imageStore := imageV2DS.GetTestPostgresDataStore(s.T(), pool.DB)
	require.NoError(s.T(), imageStore.UpsertImage(ctx, &storage.ImageV2{
		Id:          "image-active",
		Digest:      "sha256:active",
		Name:        &storage.ImageName{FullName: "repo/active:tag"},
		LastUpdated: timestamppb.New(now.Add(-time.Hour)),
	}))
	require.NoError(s.T(), imageStore.UpsertImage(ctx, &storage.ImageV2{
		Id:          "image-inactive",
		Digest:      "sha256:inactive",
		Name:        &storage.ImageName{FullName: "repo/inactive:tag"},
		LastUpdated: timestamppb.New(now),
	}))

	depStore, err := deploymentDS.GetTestPostgresDataStore(s.T(), pool.DB)
	require.NoError(s.T(), err)
	require.NoError(s.T(), depStore.UpsertDeployment(ctx, &storage.Deployment{
		Id:          uuid.NewV4().String(),
		Name:        "deployment-1",
		Type:        kubernetes.Deployment,
		Namespace:   "namespace",
		NamespaceId: uuid.NewV4().String(),
		ClusterName: "cluster",
		ClusterId:   uuid.NewV4().String(),
		Containers: []*storage.Container{{
			Name:  "container",
			Image: &storage.ContainerImage{IdV2: "image-active"},
		}},
	}))

	view := imageV2Views.NewImageIdentityView(pool.DB)

	// Newest image first.
	rows, err := view.List(ctx, &v1.Query{Pagination: &v1.QueryPagination{Limit: 100}})
	require.NoError(s.T(), err)
	require.Len(s.T(), rows, 2)
	assert.Equal(s.T(), "image-inactive", rows[0].ImageID)
	assert.Equal(s.T(), "repo/inactive:tag", rows[0].ImageName)
	assert.Equal(s.T(), "sha256:inactive", rows[0].ImageSHA)
	assert.Equal(s.T(), "image-active", rows[1].ImageID)

	// Only the image without a deployment container remains.
	inactive := search.NewQueryBuilder().AddNullField(search.DeploymentContainerName).ProtoQuery()
	query := search.ConjunctionQuery(&v1.Query{}, inactive)
	query.Pagination = &v1.QueryPagination{Limit: 100}
	rows, err = view.List(ctx, query)
	require.NoError(s.T(), err)
	require.Len(s.T(), rows, 1)
	assert.Equal(s.T(), "image-inactive", rows[0].ImageID)
}
