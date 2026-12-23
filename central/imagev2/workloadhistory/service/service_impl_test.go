package service

import (
	"context"
	"testing"
	"time"

	imageDSMocks "github.com/stackrox/rox/central/imagev2/datastore/mocks"
	imageV2Views "github.com/stackrox/rox/central/imagev2/views"
	viewMocks "github.com/stackrox/rox/central/imagev2/views/mocks"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	historyMocks "github.com/stackrox/rox/central/imagev2/workloadhistory/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	grpcTestutils "github.com/stackrox/rox/pkg/grpc/testutils"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestService(t *testing.T) {
	suite.Run(t, new(ServiceTestSuite))
}

type ServiceTestSuite struct {
	suite.Suite

	ctrl *gomock.Controller
}

func (s *ServiceTestSuite) SetupTest() {
	testutils.MustUpdateFeature(s.T(), features.ImageWorkloadHistory, true)
	s.ctrl = gomock.NewController(s.T())
}

func (s *ServiceTestSuite) TearDownTest() {
	s.ctrl.Finish()
}

func (s *ServiceTestSuite) TestAuthz() {
	grpcTestutils.AssertAuthzWorks(s.T(), &serviceImpl{})
}

func (s *ServiceTestSuite) TestListImageWorkloadHistory() {
	mockImageDS := imageDSMocks.NewMockDataStore(s.ctrl)
	mockHistory := historyMocks.NewMockDataStore(s.ctrl)
	mockView := viewMocks.NewMockImageIdentityView(s.ctrl)
	svc := &serviceImpl{imageDS: mockImageDS, imageWorkloadHistory: mockHistory, imageView: mockView}
	ctx := sac.WithAllAccess(s.T().Context())

	rows := []*imageV2Views.ImageIdentityResponse{
		{ImageID: "image-1", ImageName: "repo/one:tag", ImageSHA: "sha256:one"},
		{ImageID: "image-2", ImageName: "repo/two:tag", ImageSHA: "sha256:two"},
	}
	var queries []*v1.Query
	mockView.EXPECT().List(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, q *v1.Query) ([]*imageV2Views.ImageIdentityResponse, error) {
			queries = append(queries, q)
			return rows, nil
		}).Times(2)
	removedAt := timestamppb.Now()
	olderRemovedAt := timestamppb.New(time.Now().Add(-time.Hour))
	historyByImageID := map[string][]*storage.ImageWorkloadHistory{
		"image-1": {
			{
				WorkloadName: "workload-1",
				WorkloadId:   "workload-id-1",
				WorkloadType: "Deployment",
				Namespace:    "namespace",
				Cluster:      "cluster",
				RemovedAt:    removedAt,
			},
			{
				WorkloadName: "workload-older",
				RemovedAt:    olderRemovedAt,
			},
		},
	}

	mockHistory.EXPECT().GetByImageIDs(gomock.Any(), []string{"image-1", "image-2"}).
		Return(historyByImageID, nil).Times(2)

	resp, err := svc.ListImageWorkloadHistory(ctx, &v2.ListImageWorkloadHistoryRequest{})
	require.NoError(s.T(), err)
	expected := &v2.ListImageWorkloadHistoryResponse{
		Images: []*v2.ImageWorkloadHistory{
			{
				Id:     "image-1",
				Digest: "sha256:one",
				Name:   "repo/one:tag",
				History: []*v2.WorkloadHistory{
					{
						WorkloadName: "workload-1",
						WorkloadId:   "workload-id-1",
						WorkloadType: "Deployment",
						Namespace:    "namespace",
						Cluster:      "cluster",
						RemovedAt:    removedAt,
					},
				},
			},
			{
				Id:     "image-2",
				Digest: "sha256:two",
				Name:   "repo/two:tag",
			},
		},
	}
	protoassert.Equal(s.T(), expected, resp)

	expectedQuery1 := &v1.Query{Pagination: &v1.QueryPagination{Limit: defaultPageSize}}
	protoassert.SlicesEqual(s.T(), []*v1.Query{expectedQuery1}, queries)
	assert.Equal(s.T(), defaultPageSize, queries[0].GetPagination().GetLimit())

	// Reset query capture
	queries = nil
	_, err = svc.ListImageWorkloadHistory(ctx, &v2.ListImageWorkloadHistoryRequest{
		Query:              &v2.RawQuery{Pagination: &v2.Pagination{Limit: 6000}},
		InactiveImagesOnly: true,
	})
	require.NoError(s.T(), err)
	require.Len(s.T(), queries, 1)
	assert.Equal(s.T(), maxPageSize, queries[0].GetPagination().GetLimit())
	assert.Contains(s.T(), queries[0].String(), search.DeploymentContainerName.String())
}

func (s *ServiceTestSuite) TestGetImageWorkloadHistory() {
	mockImageDS := imageDSMocks.NewMockDataStore(s.ctrl)
	mockHistory := historyMocks.NewMockDataStore(s.ctrl)
	mockView := viewMocks.NewMockImageIdentityView(s.ctrl)
	svc := &serviceImpl{imageDS: mockImageDS, imageWorkloadHistory: mockHistory, imageView: mockView}
	ctx := sac.WithAllAccess(context.Background())

	image := &storage.ImageV2{
		Id:     "image-1",
		Digest: "sha256:abc",
		Name:   &storage.ImageName{FullName: "repo/one:tag"},
	}
	entries := []*storage.ImageWorkloadHistory{
		{WorkloadName: "newest", RemovedAt: timestamppb.Now()},
		{WorkloadName: "older", RemovedAt: timestamppb.New(time.Now().Add(-time.Hour))},
	}
	mockImageDS.EXPECT().GetImage(gomock.Any(), "image-1").Return(image, true, nil)
	mockHistory.EXPECT().GetByImageID(gomock.Any(), "image-1").Return(entries, nil)

	resp, err := svc.GetImageWorkloadHistory(ctx, &v2.GetImageWorkloadHistoryRequest{ImageId: "image-1"})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), "image-1", resp.GetId())
	assert.Equal(s.T(), "sha256:abc", resp.GetDigest())
	assert.Equal(s.T(), "repo/one:tag", resp.GetName())
	require.Len(s.T(), resp.GetHistory(), workloadhistory.HistoricalWorkloadsPerImage)
	assert.Equal(s.T(), "newest", resp.GetHistory()[0].GetWorkloadName())

	mockImageDS.EXPECT().GetImage(gomock.Any(), "missing").Return(nil, false, nil)
	_, err = svc.GetImageWorkloadHistory(ctx, &v2.GetImageWorkloadHistoryRequest{ImageId: "missing"})
	require.Error(s.T(), err)
	assert.Equal(s.T(), codes.NotFound, status.Code(err))
}

func (s *ServiceTestSuite) TestRequireUnrestrictedDeploymentAndImageAccess() {
	cases := map[string]struct {
		ctx     context.Context
		allowed bool
	}{
		"all access": {
			ctx:     sac.WithAllAccess(context.Background()),
			allowed: true,
		},
		"no access": {
			ctx:     sac.WithNoAccess(context.Background()),
			allowed: false,
		},
		"cluster-scoped access": {
			ctx: sac.WithGlobalAccessScopeChecker(context.Background(),
				sac.AllowFixedScopes(
					sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
					sac.ResourceScopeKeys(resources.Namespace, resources.Cluster, resources.Deployment, resources.Image),
					sac.ClusterScopeKeys("cluster-1"),
				)),
			allowed: false,
		},
		"namespace-scoped access": {
			ctx: sac.WithGlobalAccessScopeChecker(context.Background(),
				sac.AllowFixedScopes(
					sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
					sac.ResourceScopeKeys(resources.Namespace, resources.Cluster, resources.Deployment, resources.Image),
					sac.ClusterScopeKeys("cluster-1"),
					sac.NamespaceScopeKeys("namespace-1"),
				)),
			allowed: false,
		},
	}

	for name, tc := range cases {
		s.Run(name, func() {
			err := requireUnrestrictedDeploymentAndImageAccess(tc.ctx)
			if tc.allowed {
				require.NoError(s.T(), err)
			} else {
				require.ErrorIs(s.T(), err, sac.ErrResourceAccessDenied)
			}
		})
	}
}
