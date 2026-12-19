package datastore

import (
	"context"
	"errors"
	"testing"

	storeMocks "github.com/stackrox/rox/central/deployment/datastore/internal/store/mocks"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	workloadHistoryMocks "github.com/stackrox/rox/central/imagev2/workloadhistory/mocks"
	flowMocks "github.com/stackrox/rox/central/networkgraph/flow/datastore/mocks"
	matcherMocks "github.com/stackrox/rox/central/platform/matcher/mocks"
	baselineMocks "github.com/stackrox/rox/central/processbaseline/datastore/mocks"
	"github.com/stackrox/rox/central/ranking"
	riskMocks "github.com/stackrox/rox/central/risk/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/images/utils"
	"github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/process/filter"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

func TestDeploymentDatastoreSuite(t *testing.T) {
	suite.Run(t, new(DeploymentDataStoreTestSuite))
}

type DeploymentDataStoreTestSuite struct {
	suite.Suite

	matcher   *matcherMocks.MockPlatformMatcher
	storage   *storeMocks.MockStore
	riskStore *riskMocks.MockDataStore
	filter    filter.Filter

	ctx context.Context

	mockCtrl *gomock.Controller
}

func (suite *DeploymentDataStoreTestSuite) SetupTest() {
	suite.ctx = sac.WithAllAccess(context.Background())

	mockCtrl := gomock.NewController(suite.T())
	suite.mockCtrl = mockCtrl
	suite.storage = storeMocks.NewMockStore(mockCtrl)
	suite.riskStore = riskMocks.NewMockDataStore(mockCtrl)
	suite.filter = filter.NewFilter(5, 5, []int{5, 4, 3, 2, 1})
	suite.matcher = matcherMocks.NewMockPlatformMatcher(mockCtrl)
}

func (suite *DeploymentDataStoreTestSuite) TearDownTest() {
	suite.mockCtrl.Finish()
}

func (suite *DeploymentDataStoreTestSuite) TestInitializeRanker() {
	clusterRanker := ranking.NewRanker()
	nsRanker := ranking.NewRanker()
	deploymentRanker := ranking.NewRanker()

	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, clusterRanker, nsRanker, deploymentRanker, suite.matcher, nil)

	deployments := []*storage.Deployment{
		{
			Id:          "1",
			RiskScore:   float32(1.0),
			NamespaceId: "ns1",
			ClusterId:   "c1",
		},
		{
			Id:          "2",
			RiskScore:   float32(2.0),
			NamespaceId: "ns1",
			ClusterId:   "c1",
		},
		{
			Id:          "3",
			NamespaceId: "ns2",
			ClusterId:   "c2",
		},
		{
			Id: "4",
		},
		{
			Id: "5",
		},
	}
	suite.storage.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(walkMockFunc(deployments))
	ds.initializeRanker()

	suite.Equal(int64(1), clusterRanker.GetRankForID("c1"))
	suite.Equal(int64(2), clusterRanker.GetRankForID("c2"))

	suite.Equal(int64(1), nsRanker.GetRankForID("ns1"))
	suite.Equal(int64(2), nsRanker.GetRankForID("ns2"))

	suite.Equal(int64(1), deploymentRanker.GetRankForID("2"))
	suite.Equal(int64(2), deploymentRanker.GetRankForID("1"))
	suite.Equal(int64(3), deploymentRanker.GetRankForID("3"))
}

// Regression: a failed flow store lookup must not block the row delete, else
// deployments of an already-deleted cluster could never be pruned.
func (suite *DeploymentDataStoreTestSuite) TestRemoveDeploymentDeletesRowWhenFlowStoreLookupFails() {
	baselines := baselineMocks.NewMockDataStore(suite.mockCtrl)
	flows := flowMocks.NewMockClusterDataStore(suite.mockCtrl)

	ds := newDatastoreImpl(suite.storage, nil, nil, baselines, flows, suite.riskStore, nil, suite.filter,
		ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(), suite.matcher, nil)

	const clusterID = "c1"
	const deploymentID = "d1"

	suite.riskStore.EXPECT().RemoveRisk(gomock.Any(), deploymentID, gomock.Any()).Return(nil)
	baselines.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), deploymentID).Return(nil)
	flows.EXPECT().GetFlowStore(gomock.Any(), clusterID).Return(nil, errors.New("flow store gone"))
	// The deployment row must still be deleted despite the flow-store failure.
	suite.storage.EXPECT().Delete(gomock.Any(), deploymentID).Return(nil)

	err := ds.RemoveDeployment(suite.ctx, clusterID, deploymentID)
	suite.Require().Error(err)
	suite.ErrorContains(err, "flow store gone")
}

// An empty clusterID (e.g. an orphaned deployment whose clusterid column is NULL) has no
// flow partition, so the flow store lookup must be skipped rather than dereferencing a nil
// store, while the row is still deleted.
func (suite *DeploymentDataStoreTestSuite) TestRemoveDeploymentSkipsFlowStoreWhenClusterIDEmpty() {
	baselines := baselineMocks.NewMockDataStore(suite.mockCtrl)
	flows := flowMocks.NewMockClusterDataStore(suite.mockCtrl)

	ds := newDatastoreImpl(suite.storage, nil, nil, baselines, flows, suite.riskStore, nil, suite.filter,
		ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(), suite.matcher, nil)

	const deploymentID = "d1"

	suite.riskStore.EXPECT().RemoveRisk(gomock.Any(), deploymentID, gomock.Any()).Return(nil)
	baselines.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), deploymentID).Return(nil)
	// flows.GetFlowStore must not be called for an empty clusterID; the mock has no
	// expectation set, so any call would fail the test.
	suite.storage.EXPECT().Delete(gomock.Any(), deploymentID).Return(nil)

	suite.Require().NoError(ds.RemoveDeployment(suite.ctx, "", deploymentID))
}

func walkMockFunc(deployments []*storage.Deployment) func(_ context.Context, _ *v1.Query, fn func(group *storage.Deployment) error) error {
	return func(_ context.Context, _ *v1.Query, fn func(deployment *storage.Deployment) error) error {
		for _, g := range deployments {
			if err := fn(g); err != nil {
				return err
			}
		}
		return nil
	}
}

func (suite *DeploymentDataStoreTestSuite) TestMergeCronJobs() {
	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, nil, nil, nil, suite.matcher, nil)

	dep := &storage.Deployment{
		Id:   "id",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{Name: "container-a", Image: &storage.ContainerImage{Id: "abc"}},
			{Name: "container-b", Image: &storage.ContainerImage{Id: ""}},
		},
	}
	expectedDep := dep.CloneVT()

	ds.mergeCronJobs(nil, dep)
	protoassert.Equal(suite.T(), expectedDep, dep)

	returnedDep := dep.CloneVT()
	returnedDep.Containers = returnedDep.GetContainers()[:1]
	returnedDep.Containers[0].Image.Id = "abc"
	ds.mergeCronJobs(returnedDep, dep)
	protoassert.Equal(suite.T(), expectedDep, dep)

	returnedDep = &storage.Deployment{
		Id:   "id",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{Name: "container-a", Image: &storage.ContainerImage{Id: "abc"}},
			{Name: "container-b", Image: &storage.ContainerImage{Id: "xyz", Name: &storage.ImageName{FullName: "fullname"}}},
		},
	}
	ds.mergeCronJobs(returnedDep, dep)
	protoassert.Equal(suite.T(), expectedDep, dep)

	dep.Containers[1].Image.Name = &storage.ImageName{FullName: "fullname"}
	expectedDep.Containers[1].Image.Name = &storage.ImageName{FullName: "fullname"}
	expectedDep.Containers[1].Image.Id = "xyz"
	ds.mergeCronJobs(returnedDep, dep)
	if features.FlattenImageData.Enabled() {
		expectedDep.GetContainers()[1].GetImage().IdV2 = utils.NewImageV2ID(expectedDep.GetContainers()[1].GetImage().GetName(), expectedDep.GetContainers()[1].GetImage().GetId())
	}
	protoassert.Equal(suite.T(), expectedDep, dep)
}

func (suite *DeploymentDataStoreTestSuite) TestUpsert_PlatformComponentAssignment() {
	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, nil, nil, ranking.NewRanker(), suite.matcher, nil)
	ctx := sac.WithAllAccess(context.Background())
	suite.storage.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil, false, nil).AnyTimes()

	// Case: Deployment not matching platform rules
	deployment := &storage.Deployment{
		Id:        "id",
		Namespace: "my-namespace",
	}
	expectedDeployment := &storage.Deployment{
		Id:                "id",
		Namespace:         "my-namespace",
		PlatformComponent: false,
	}

	suite.storage.EXPECT().Upsert(gomock.Any(), expectedDeployment).Return(nil).Times(1)
	suite.matcher.EXPECT().MatchDeployment(deployment).Return(false, nil).Times(1)
	err := ds.UpsertDeployment(ctx, deployment)
	suite.Require().NoError(err)

	// Case: Deployment matching platform rules
	deployment = &storage.Deployment{
		Id:        "id",
		Namespace: "kube-123",
	}
	expectedDeployment = &storage.Deployment{
		Id:                "id",
		Namespace:         "kube-123",
		PlatformComponent: true,
	}

	suite.storage.EXPECT().Upsert(gomock.Any(), expectedDeployment).Return(nil).Times(1)
	suite.matcher.EXPECT().MatchDeployment(deployment).Return(true, nil).Times(1)
	err = ds.UpsertDeployment(ctx, deployment)
	suite.Require().NoError(err)
}

func (suite *DeploymentDataStoreTestSuite) TestUpsertCronJobFlagOffDoesNotPanicWithNilHistoryStore() {
	suite.T().Setenv(features.ImageWorkloadHistory.EnvVar(), "false")

	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter,
		nil, nil, ranking.NewRanker(), suite.matcher, nil)

	oldDep := &storage.Deployment{
		Id:   "cron-1",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{Name: "job", Image: &storage.ContainerImage{Id: "sha256:old", IdV2: "img-old", Name: &storage.ImageName{FullName: "alpine:3.19"}}},
		},
	}
	newDep := &storage.Deployment{
		Id:   "cron-1",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{Name: "job", Image: &storage.ContainerImage{Id: "", IdV2: "", Name: &storage.ImageName{FullName: "alpine:3.20"}}},
		},
	}

	suite.storage.EXPECT().Get(gomock.Any(), "cron-1").Return(oldDep, true, nil)
	suite.matcher.EXPECT().MatchDeployment(newDep).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), newDep).Return(nil)

	suite.Require().NotPanics(func() {
		suite.Require().NoError(ds.UpsertDeployment(suite.ctx, newDep))
	})
}

func (suite *DeploymentDataStoreTestSuite) TestWorkloadHistoryRecordedOnUpdateAndDelete() {
	suite.T().Setenv(features.ImageWorkloadHistory.EnvVar(), "true")
	suite.T().Setenv(features.FlattenImageData.EnvVar(), "true")

	historyMock := workloadHistoryMocks.NewMockDataStore(suite.mockCtrl)
	baselines := baselineMocks.NewMockDataStore(suite.mockCtrl)
	ds := newDatastoreImpl(suite.storage, nil, nil, baselines, nil, suite.riskStore, nil, suite.filter,
		nil, nil, ranking.NewRanker(), suite.matcher, historyMock)

	oldDep := &storage.Deployment{
		Id:          "dep-1",
		Name:        "api-server",
		Type:        kubernetes.Deployment,
		Namespace:   "prod",
		ClusterName: "cluster-a",
		Containers: []*storage.Container{
			{Name: "c1", Image: &storage.ContainerImage{IdV2: "img-v1"}},
			{Name: "c2", Image: &storage.ContainerImage{IdV2: "img-shared"}},
		},
	}
	updatedDep := oldDep.CloneVT()
	updatedDep.Containers = []*storage.Container{
		{Name: "c1", Image: &storage.ContainerImage{IdV2: "img-v2"}},
		{Name: "c2", Image: &storage.ContainerImage{IdV2: "img-shared"}},
	}

	suite.storage.EXPECT().Get(gomock.Any(), "dep-1").Return(oldDep, true, nil)
	suite.matcher.EXPECT().MatchDeployment(updatedDep).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), updatedDep).Return(nil)
	historyMock.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records ...workloadhistory.Record) error {
		suite.Require().Len(records, 1)
		suite.Equal("img-v1", records[0].ImageIDV2)
		suite.Equal("api-server", records[0].WorkloadName)
		suite.Equal("prod", records[0].Namespace)
		suite.Equal("cluster-a", records[0].Cluster)
		return nil
	})
	suite.Require().NoError(ds.UpsertDeployment(suite.ctx, updatedDep))

	suite.riskStore.EXPECT().RemoveRisk(gomock.Any(), "dep-1", gomock.Any()).Return(nil)
	baselines.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), "dep-1").Return(nil)
	suite.storage.EXPECT().Get(gomock.Any(), "dep-1").Return(updatedDep, true, nil)
	suite.storage.EXPECT().Delete(gomock.Any(), "dep-1").Return(nil)
	historyMock.EXPECT().Upsert(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("transient db error"))
	suite.Require().NoError(ds.RemoveDeployment(suite.ctx, "", "dep-1"))
}
