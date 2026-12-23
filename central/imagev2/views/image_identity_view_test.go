//go:build sql_integration

package views_test

import (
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
	ctx := sac.WithAllAccess(s.T().Context())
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
	expectedIdentities := []*imageV2Views.ImageIdentityResponse{
		{
			ImageID: "image-inactive",
			ImageName: "repo/inactive:tag",
			ImageSHA: "sha256:inactive",
		},
		{
			ImageID: "image-active",
			ImageName: "repo/active:tag",
			ImageSHA: "sha256:active",
		},
	}
	assert.Equal(s.T(), expectedIdentities, rows)

	// Only the image without a deployment container remains.
	inactive := search.NewQueryBuilder().AddNullField(search.DeploymentContainerName).ProtoQuery()
	query := search.ConjunctionQuery(&v1.Query{}, inactive)
	query.Pagination = &v1.QueryPagination{Limit: 100}
	rows, err = view.List(ctx, query)
	require.NoError(s.T(), err)
	expectedInactiveIdentities := []*imageV2Views.ImageIdentityResponse{
		{
			ImageID: "image-inactive",
			ImageName: "repo/inactive:tag",
			ImageSHA: "sha256:inactive",
		},
	}
	assert.Equal(s.T(), expectedInactiveIdentities, rows)
}
