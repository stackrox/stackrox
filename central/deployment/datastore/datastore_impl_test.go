package datastore

import (
	"context"
	"errors"
	"testing"

	storeMocks "github.com/stackrox/rox/central/deployment/datastore/internal/store/mocks"
	historyMocks "github.com/stackrox/rox/central/imagev2/workloadhistory/datastore/mocks"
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

	// No stored deployment to merge from
	dep := &storage.Deployment{
		Id:   "id",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{
				Name: "container-a",
				Image: &storage.ContainerImage{
					Id: "abc",
				},
			},
			{
				Name:  "container-b",
				Image: &storage.ContainerImage{},
			},
		},
	}
	expectedDep := dep.CloneVT()
	ds.mergeCronJobs(nil, dep)
	protoassert.Equal(suite.T(), expectedDep, dep)

	// Old deployment has fewer containers (e.g., no init containers yet), but matching containers still merge
	returnedDep := dep.CloneVT()
	returnedDep.Containers = returnedDep.GetContainers()[:1]
	returnedDep.Containers[0].Image.Id = "abc"

	ds.mergeCronJobs(returnedDep, dep)
	// container-b still has no ID since it wasn't in the old deployment
	protoassert.Equal(suite.T(), expectedDep, dep)

	// Old container has matching name but different image full name, so no merge
	returnedDep = &storage.Deployment{
		Id:   "id",
		Type: kubernetes.CronJob,
		Containers: []*storage.Container{
			{
				Name: "container-a",
				Image: &storage.ContainerImage{
					Id: "abc",
				},
			},
			{
				Name: "container-b",
				Image: &storage.ContainerImage{
					Id: "xyz",
					Name: &storage.ImageName{
						FullName: "fullname",
					},
				},
			},
		},
	}
	ds.mergeCronJobs(returnedDep, dep)
	protoassert.Equal(suite.T(), expectedDep, dep)

	// Fill in missing last container value since image names match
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

func (suite *DeploymentDataStoreTestSuite) TestUpsertDeployment_ImageWorkloadHistory() {
	suite.T().Setenv(features.ImageWorkloadHistory.EnvVar(), "true")
	history := historyMocks.NewMockDataStore(suite.mockCtrl)
	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, nil, nil, ranking.NewRanker(), suite.matcher, history)

	// History insert failure does not fail the deployment update (handled as best effort).
	oldDeployment := &storage.Deployment{
		Id:         "d1",
		Containers: []*storage.Container{{Image: &storage.ContainerImage{IdV2: "image-a"}}},
	}
	deployment := oldDeployment.CloneVT()
	deployment.Containers = []*storage.Container{{Image: &storage.ContainerImage{IdV2: "image-b"}}}

	suite.storage.EXPECT().Get(gomock.Any(), "d1").Return(oldDeployment, true, nil)
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	history.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(errors.New("history unavailable"))

	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))

	// Error on old deployment read does not trigger history insertion (handled as best effort).
	deployment = &storage.Deployment{Id: "d2", Type: kubernetes.Deployment}
	suite.storage.EXPECT().Get(gomock.Any(), "d2").Return(nil, false, errors.New("read failed"))
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)

	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
}

func (suite *DeploymentDataStoreTestSuite) TestRemoveDeployment_ImageWorkloadHistory() {
	suite.T().Setenv(features.ImageWorkloadHistory.EnvVar(), "true")
	history := historyMocks.NewMockDataStore(suite.mockCtrl)
	baselines := baselineMocks.NewMockDataStore(suite.mockCtrl)
	ds := newDatastoreImpl(suite.storage, nil, nil, baselines, nil, suite.riskStore, nil, suite.filter, nil, nil, ranking.NewRanker(), suite.matcher, history)

	// History insert failure does not fail the deployment removal (handled as best effort).
	const deploymentID = "d1"
	oldDeployment := &storage.Deployment{
		Id:         deploymentID,
		Containers: []*storage.Container{{Image: &storage.ContainerImage{IdV2: "image-a"}}},
	}

	suite.riskStore.EXPECT().RemoveRisk(gomock.Any(), deploymentID, gomock.Any()).Return(nil)
	baselines.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), deploymentID).Return(nil)
	suite.storage.EXPECT().Get(gomock.Any(), deploymentID).Return(oldDeployment, true, nil)
	suite.storage.EXPECT().Delete(gomock.Any(), deploymentID).Return(nil)
	history.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(errors.New("history unavailable"))

	suite.NoError(ds.RemoveDeployment(suite.ctx, "", deploymentID))

	// Old deployment lookup failure does not trigger history capture (handled as best effort).
	const readFailureDeploymentID = "d2"
	suite.riskStore.EXPECT().RemoveRisk(gomock.Any(), readFailureDeploymentID, gomock.Any()).Return(nil)
	baselines.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), readFailureDeploymentID).Return(nil)
	suite.storage.EXPECT().Get(gomock.Any(), readFailureDeploymentID).Return(nil, false, errors.New("read failed"))
	suite.storage.EXPECT().Delete(gomock.Any(), readFailureDeploymentID).Return(nil)

	suite.NoError(ds.RemoveDeployment(suite.ctx, "", readFailureDeploymentID))
}

func (suite *DeploymentDataStoreTestSuite) TestUpsertDeployment_CronJobImageMerge() {
	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, nil, nil, ranking.NewRanker(), suite.matcher, nil)

	// Non-CronJob: no read and no merge.
	deployment := &storage.Deployment{Id: "d1", Type: kubernetes.Deployment, Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{}}}}
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
	suite.Empty(deployment.GetContainers()[0].GetImage().GetId())

	// CronJob with all images specified by digest: no read and no merge.
	deployment = &storage.Deployment{Id: "d2", Type: kubernetes.CronJob, Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{Id: "abc"}}}}
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
	suite.Equal("abc", deployment.GetContainers()[0].GetImage().GetId())

	// CronJob with a missing digest: the stored deployment is read and the image merged.
	deployment = &storage.Deployment{Id: "d3", Type: kubernetes.CronJob, Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{}}}}
	oldDeployment := &storage.Deployment{Id: "d3", Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{Id: "abc"}}}}
	suite.storage.EXPECT().Get(gomock.Any(), "d3").Return(oldDeployment, true, nil)
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
	suite.Equal("abc", deployment.GetContainers()[0].GetImage().GetId())

	// CronJob with a missing digest and no stored deployment: nothing to merge.
	deployment = &storage.Deployment{Id: "d4", Type: kubernetes.CronJob, Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{}}}}
	suite.storage.EXPECT().Get(gomock.Any(), "d4").Return(nil, false, nil)
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
	suite.Empty(deployment.GetContainers()[0].GetImage().GetId())

	// CronJob with a missing digest and a failed read: the upsert fails.
	deployment = &storage.Deployment{Id: "d5", Type: kubernetes.CronJob, Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{}}}}
	suite.storage.EXPECT().Get(gomock.Any(), "d5").Return(nil, false, errors.New("read failed"))
	suite.Error(ds.UpsertDeployment(suite.ctx, deployment))
}

func (suite *DeploymentDataStoreTestSuite) TestUpsertDeployment_CronJobMergeDoesNotWriteHistoryWhenDisabled() {
	suite.T().Setenv(features.ImageWorkloadHistory.EnvVar(), "false")
	ds := newDatastoreImpl(suite.storage, nil, nil, nil, nil, suite.riskStore, nil, suite.filter, nil, nil, ranking.NewRanker(), suite.matcher, nil)

	oldDeployment := &storage.Deployment{
		Id:         "d1",
		Type:       kubernetes.CronJob,
		Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{IdV2: "image-a"}}},
	}
	deployment := &storage.Deployment{
		Id:         "d1",
		Type:       kubernetes.CronJob,
		Containers: []*storage.Container{{Name: "c", Image: &storage.ContainerImage{}}},
	}

	suite.storage.EXPECT().Get(gomock.Any(), "d1").Return(oldDeployment, true, nil)
	suite.matcher.EXPECT().MatchDeployment(gomock.Any()).Return(false, nil)
	suite.storage.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)

	// The CronJob merge reads the stored deployment, so exists is true even though the
	// feature is off; the nil history datastore must not be dereferenced.
	suite.NoError(ds.UpsertDeployment(suite.ctx, deployment))
}
