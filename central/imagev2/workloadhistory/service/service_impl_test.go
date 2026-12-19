package service

import (
	"context"
	"testing"
	"time"

	imageV2Mocks "github.com/stackrox/rox/central/imagev2/datastore/mocks"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	historyMocks "github.com/stackrox/rox/central/imagev2/workloadhistory/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func unrestrictedReadCtx() context.Context {
	return sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
			sac.ResourceScopeKeys(resources.Namespace, resources.Cluster, resources.Deployment, resources.Image),
		),
	)
}

func TestListImageWorkloadHistory_InactiveSubqueryAndPagination(t *testing.T) {
	ctrl := gomock.NewController(t)
	imageDS := imageV2Mocks.NewMockDataStore(ctrl)
	historyDS := historyMocks.NewMockDataStore(ctrl)

	now := time.Now().UTC().Truncate(time.Microsecond)
	svc := newWithListFunc(imageDS, historyDS, func(_ context.Context, q *v1.Query) ([]imageRow, error) {
		require.NotNil(t, q.GetPagination())
		assert.Equal(t, maxPageSize, q.GetPagination().GetLimit())
		assert.Equal(t, int32(0), q.GetPagination().GetOffset())

		var foundNotExists bool
		for _, sub := range q.GetConjunction().GetQueries() {
			if bq := sub.GetBooleanQuery(); bq != nil {
				for _, mn := range bq.GetMustNot().GetQueries() {
					if mfs := mn.GetBaseQuery().GetMatchFieldSubQuery(); mfs != nil {
						assert.Equal(t, v1.SearchCategory_DEPLOYMENTS, mfs.GetCategory())
						foundNotExists = true
					}
				}
			}
		}
		assert.True(t, foundNotExists, "expected NOT EXISTS MatchFieldSubQuery for inactive_images_only")

		return []imageRow{
			{ImageID: "img-1", ImageName: "docker.io/library/nginx:1.25", ImageSHA: "sha256:aaa"},
			{ImageID: "img-2", ImageName: "docker.io/library/busybox:1.35", ImageSHA: "sha256:bbb"},
		}, nil
	})

	historyDS.EXPECT().GetByImageIDs(gomock.Any(), []string{"img-1", "img-2"}).Return(map[string]workloadhistory.Record{
		"img-1": {
			ImageIDV2:    "img-1",
			WorkloadName: "newest-dep",
			WorkloadID:   "dep-new",
			WorkloadType: "Deployment",
			Namespace:    "prod",
			Cluster:      "cluster-a",
			RemovedAt:    now,
		},
	}, nil)

	resp, err := svc.ListImageWorkloadHistory(unrestrictedReadCtx(), &v2.ListImageWorkloadHistoryRequest{
		InactiveImagesOnly: true,
		Query: &v2.RawQuery{
			Pagination: &v2.Pagination{Limit: 99999, Offset: -5},
		},
	})
	require.NoError(t, err)
	require.Len(t, resp.GetImages(), 2)
	require.Len(t, resp.GetImages()[0].GetHistory(), 1)
	assert.Equal(t, "newest-dep", resp.GetImages()[0].GetHistory()[0].GetWorkloadName())
	assert.Equal(t, "prod", resp.GetImages()[0].GetHistory()[0].GetNamespace())
	assert.Equal(t, "cluster-a", resp.GetImages()[0].GetHistory()[0].GetCluster())
	assert.Empty(t, resp.GetImages()[1].GetHistory())
}

func TestGetImageWorkloadHistory_ValidationAndNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	imageDS := imageV2Mocks.NewMockDataStore(ctrl)
	historyDS := historyMocks.NewMockDataStore(ctrl)
	svc := newWithListFunc(imageDS, historyDS, nil)

	_, err := svc.GetImageWorkloadHistory(unrestrictedReadCtx(), &v2.GetImageWorkloadHistoryRequest{ImageId: ""})
	require.ErrorIs(t, err, errox.InvalidArgs)

	imageDS.EXPECT().GetImage(gomock.Any(), "missing").Return(nil, false, nil)
	_, err = svc.GetImageWorkloadHistory(unrestrictedReadCtx(), &v2.GetImageWorkloadHistoryRequest{ImageId: "missing"})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func TestAccessControlRequiresUnrestrictedDeploymentAndImage(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc := newWithListFunc(
		imageV2Mocks.NewMockDataStore(ctrl),
		historyMocks.NewMockDataStore(ctrl),
		nil,
	)

	scopedCtx := sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
			sac.ResourceScopeKeys(resources.Deployment),
			sac.ClusterScopeKeys("cluster-1"),
		),
	)

	_, err := svc.ListImageWorkloadHistory(scopedCtx, &v2.ListImageWorkloadHistoryRequest{})
	require.ErrorIs(t, err, sac.ErrResourceAccessDenied)

	_, err = svc.GetImageWorkloadHistory(scopedCtx, &v2.GetImageWorkloadHistoryRequest{ImageId: "img-1"})
	require.ErrorIs(t, err, sac.ErrResourceAccessDenied)
}
