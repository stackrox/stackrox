//go:build sql_integration

package pruning

import (
	"context"
	"slices"
	"testing"
	"time"

	alertDatastore "github.com/stackrox/rox/central/alert/datastore"
	alertDatastoreMocks "github.com/stackrox/rox/central/alert/datastore/mocks"
	clusterDatastore "github.com/stackrox/rox/central/cluster/datastore"
	clusterPostgres "github.com/stackrox/rox/central/cluster/store/cluster/postgres"
	clusterHealthPostgres "github.com/stackrox/rox/central/cluster/store/clusterhealth/postgres"
	clusterInitStoreMocks "github.com/stackrox/rox/central/clusterinit/store/mocks"
	compliancePrunerMocks "github.com/stackrox/rox/central/complianceoperator/v2/pruner/mocks"
	configDatastore "github.com/stackrox/rox/central/config/datastore"
	configDatastoreMocks "github.com/stackrox/rox/central/config/datastore/mocks"
	clusterCVEDS "github.com/stackrox/rox/central/cve/cluster/datastore/mocks"
	nodeCVEDS "github.com/stackrox/rox/central/cve/node/datastore"
	deploymentDatastore "github.com/stackrox/rox/central/deployment/datastore"
	imageDatastore "github.com/stackrox/rox/central/image/datastore"
	imageDatastoreMocks "github.com/stackrox/rox/central/image/datastore/mocks"
	imagePostgresV2 "github.com/stackrox/rox/central/image/datastore/store/v2/postgres"
	imageIntegrationDatastoreMocks "github.com/stackrox/rox/central/imageintegration/datastore/mocks"
	imageV2Datastore "github.com/stackrox/rox/central/imagev2/datastore"
	imageV2DatastoreMocks "github.com/stackrox/rox/central/imagev2/datastore/mocks"
	imageV2Postgres "github.com/stackrox/rox/central/imagev2/datastore/store/postgres"
	workloadHistoryDS "github.com/stackrox/rox/central/imagev2/workloadhistory/datastore"
	logimbueDataStore "github.com/stackrox/rox/central/logimbue/store"
	namespaceMocks "github.com/stackrox/rox/central/namespace/datastore/mocks"
	networkBaselineMocks "github.com/stackrox/rox/central/networkbaseline/manager/mocks"
	netEntityMocks "github.com/stackrox/rox/central/networkgraph/entity/datastore/mocks"
	networkFlowDatastoreMocks "github.com/stackrox/rox/central/networkgraph/flow/datastore/mocks"
	testNodeDatastore "github.com/stackrox/rox/central/node/datastore"
	nodeDatastoreMocks "github.com/stackrox/rox/central/node/datastore/mocks"
	nodePostgres "github.com/stackrox/rox/central/node/datastore/store/postgres"
	platformmatcher "github.com/stackrox/rox/central/platform/matcher"
	podDatastore "github.com/stackrox/rox/central/pod/datastore"
	podMocks "github.com/stackrox/rox/central/pod/datastore/mocks"
	processBaselineDatastoreMocks "github.com/stackrox/rox/central/processbaseline/datastore/mocks"
	processIndicatorDatastore "github.com/stackrox/rox/central/processindicator/datastore"
	processIndicatorDatastoreMocks "github.com/stackrox/rox/central/processindicator/datastore/mocks"
	plopDatastore "github.com/stackrox/rox/central/processlisteningonport/datastore"
	plopDatastoreMocks "github.com/stackrox/rox/central/processlisteningonport/datastore/mocks"
	plopStore "github.com/stackrox/rox/central/processlisteningonport/store/postgres"
	"github.com/stackrox/rox/central/ranking"
	k8sRoleDataStore "github.com/stackrox/rox/central/rbac/k8srole/datastore"
	roleMocks "github.com/stackrox/rox/central/rbac/k8srole/datastore/mocks"
	k8sRoleBindingDataStore "github.com/stackrox/rox/central/rbac/k8srolebinding/datastore"
	roleBindingMocks "github.com/stackrox/rox/central/rbac/k8srolebinding/datastore/mocks"
	riskDatastore "github.com/stackrox/rox/central/risk/datastore"
	riskDatastoreMocks "github.com/stackrox/rox/central/risk/datastore/mocks"
	roleDataStore "github.com/stackrox/rox/central/role/datastore"
	secretMocks "github.com/stackrox/rox/central/secret/datastore/mocks"
	connectionMocks "github.com/stackrox/rox/central/sensor/service/connection/mocks"
	serviceAccountDataStore "github.com/stackrox/rox/central/serviceaccount/datastore"
	serviceAccountMocks "github.com/stackrox/rox/central/serviceaccount/datastore/mocks"
	watchedImageDatastore "github.com/stackrox/rox/central/watchedimage/datastore"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/alert/convert"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/fixtures/fixtureconsts"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/images/types"
	"github.com/stackrox/rox/pkg/images/utils"
	notifierMocks "github.com/stackrox/rox/pkg/notifier/mocks"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	filterMocks "github.com/stackrox/rox/pkg/process/filter/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/protoconv"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/uuid"
	versionUtils "github.com/stackrox/rox/pkg/version/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	testRetentionAttemptedDeploy  = 15
	testRetentionAttemptedRuntime = 15
	testRetentionResolvedDeploy   = 7
	testRetentionAllRuntime       = 6
	testRetentionDeletedRuntime   = 3
)

var (
	testConfig = &storage.Config{
		PrivateConfig: &storage.PrivateConfig{
			AlertRetention: &storage.PrivateConfig_AlertConfig{
				AlertConfig: &storage.AlertRetentionConfig{
					AllRuntimeRetentionDurationDays:       testRetentionAllRuntime,
					DeletedRuntimeRetentionDurationDays:   testRetentionDeletedRuntime,
					ResolvedDeployRetentionDurationDays:   testRetentionResolvedDeploy,
					AttemptedRuntimeRetentionDurationDays: testRetentionAttemptedRuntime,
					AttemptedDeployRetentionDurationDays:  testRetentionAttemptedDeploy,
				},
			},
			ImageRetentionDurationDays: configDatastore.DefaultImageRetention,
			ReportRetentionConfig:      &storage.ReportRetentionConfig{},
		},
	}
)

type PruningTestSuite struct {
	suite.Suite

	ctx  context.Context
	pool postgres.DB
}

func (s *PruningTestSuite) SetupSuite() {
	s.ctx = sac.WithAllAccess(context.Background())
	testingDB := pgtest.ForT(s.T())
	s.pool = testingDB.DB
}

func (s *PruningTestSuite) TearDownSuite() {
	s.pool.Close()
}

func TestPruning(t *testing.T) {
	suite.Run(t, new(PruningTestSuite))
}

func newAlertInstance(id string, daysOld int, stage storage.LifecycleStage, state storage.ViolationState) *storage.Alert {
	return newAlertInstanceWithDeployment(id, daysOld, stage, state, nil)
}
func newAlertInstanceWithDeployment(id string, daysOld int, stage storage.LifecycleStage, state storage.ViolationState, deployment *storage.Deployment) *storage.Alert {
	var alertDeployment *storage.Alert_Deployment_
	if deployment != nil {
		alertDeployment = convert.ToAlertDeployment(deployment)
	} else {
		alertDeployment = &storage.Alert_Deployment_{
			Deployment: &storage.Alert_Deployment{
				Id:       fixtureconsts.Deployment6,
				Inactive: true,
			},
		}
	}
	return &storage.Alert{
		Id: id,

		LifecycleStage: stage,
		State:          state,
		Entity:         alertDeployment,
		Time:           protoconv.ConvertTimeToTimestamp(time.Now().Add(-24 * time.Duration(daysOld) * time.Hour)),
	}
}

func newImageInstance(id string, daysOld int) *storage.Image {
	return &storage.Image{
		Id:          id,
		LastUpdated: protoconv.ConvertTimeToTimestamp(time.Now().Add(-24 * time.Duration(daysOld) * time.Hour)),
		Name: &storage.ImageName{
			FullName: "ghcr.io/stackrox/rox:latest@sha256:" + id,
		},
	}
}

func newDeployment(imageIDs ...string) *storage.Deployment {
	containers := make([]*storage.Container, 0, len(imageIDs))
	for _, id := range imageIDs {
		digest := types.NewDigest(id).Digest()
		containers = append(containers, &storage.Container{
			Image: &storage.ContainerImage{
				Id:   digest,
				IdV2: uuid.NewV5FromNonUUIDs("ghcr.io/stackrox/rox:latest@"+digest, digest).String(),
			},
		})
	}
	return &storage.Deployment{
		Id:         fixtureconsts.Deployment1,
		Containers: containers,
	}
}

func newPod(live bool, imageIDs ...string) *storage.Pod {
	instanceLists := make([]*storage.Pod_ContainerInstanceList, len(imageIDs))
	instances := make([]*storage.ContainerInstance, len(imageIDs))
	for i, id := range imageIDs {
		if live {
			instances[i] = &storage.ContainerInstance{
				ImageDigest: types.NewDigest(id).Digest(),
			}
			// Populate terminated instances to ensure the indexing isn't overwritten.
			instanceLists[i] = &storage.Pod_ContainerInstanceList{
				Instances: []*storage.ContainerInstance{
					{
						ImageDigest: types.NewDigest("nonexistentid").Digest(),
					},
				},
			}
		} else {
			instanceLists[i] = &storage.Pod_ContainerInstanceList{
				Instances: []*storage.ContainerInstance{
					{
						ImageDigest: types.NewDigest(id).Digest(),
					},
				},
			}
		}
	}

	if live {
		return &storage.Pod{
			Id:                  fixtureconsts.PodUID1,
			DeploymentId:        fixtureconsts.Deployment1,
			LiveInstances:       instances,
			TerminatedInstances: instanceLists,
		}
	}

	return &storage.Pod{
		Id:                  fixtureconsts.PodUID2,
		DeploymentId:        fixtureconsts.Deployment1,
		TerminatedInstances: instanceLists,
	}
}

func (s *PruningTestSuite) generateImageDataStructures(ctx context.Context) (alertDatastore.DataStore, configDatastore.DataStore, imageDatastore.DataStore, imageV2Datastore.DataStore, deploymentDatastore.DataStore, podDatastore.DataStore) {
	// Setup the mocks
	ctrl := gomock.NewController(s.T())
	mockRiskDatastore := riskDatastoreMocks.NewMockDataStore(ctrl)
	mockRiskDatastore.EXPECT().RemoveRisk(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	mockProcessDataStore := processIndicatorDatastoreMocks.NewMockDataStore(ctrl)
	mockProcessDataStore.EXPECT().RemoveProcessIndicatorsByPod(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	mockPlopDataStore := plopDatastoreMocks.NewMockDataStore(ctrl)
	mockPlopDataStore.EXPECT().RemovePlopsByPod(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	mockBaselineDataStore := processBaselineDatastoreMocks.NewMockDataStore(ctrl)

	mockConfigDatastore := configDatastoreMocks.NewMockDataStore(ctrl)
	mockConfigDatastore.EXPECT().GetPrivateConfig(ctx).Return(testConfig.GetPrivateConfig(), nil)

	mockAlertDatastore := alertDatastoreMocks.NewMockDataStore(ctrl)

	mockFilter := filterMocks.NewMockFilter(ctrl)
	mockFilter.EXPECT().UpdateByPod(gomock.Any()).AnyTimes()
	mockFilter.EXPECT().DeleteByPod(gomock.Any()).AnyTimes()

	deployments, err := deploymentDatastore.New(s.pool, nil, nil, mockBaselineDataStore, nil, mockRiskDatastore, nil, mockFilter, ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(), platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(ctrl))
	require.NoError(s.T(), err)

	var images imageDatastore.DataStore
	var imagesV2 imageV2Datastore.DataStore
	if features.FlattenImageData.Enabled() {
		imagesV2 = imageV2Datastore.NewWithPostgres(
			imageV2Postgres.New(s.pool, true, concurrency.NewKeyFence()),
			mockRiskDatastore,
			ranking.ImageRanker(),
			ranking.ComponentRanker(),
		)
	} else {
		images = imageDatastore.NewWithPostgres(
			imagePostgresV2.New(s.pool, true, concurrency.NewKeyFence()),
			mockRiskDatastore,
			ranking.ImageRanker(),
			ranking.ComponentRanker(),
		)
	}

	pods := podDatastore.NewPostgresDB(s.pool, mockProcessDataStore, mockPlopDataStore, mockFilter)

	return mockAlertDatastore, mockConfigDatastore, images, imagesV2, deployments, pods
}

func (s *PruningTestSuite) generatePodDataStructures() podDatastore.DataStore {
	// Setup the mocks
	ctrl := gomock.NewController(s.T())
	mockProcessDataStore := processIndicatorDatastoreMocks.NewMockDataStore(ctrl)
	mockProcessDataStore.EXPECT().RemoveProcessIndicatorsByPod(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	mockPlopDataStore := plopDatastoreMocks.NewMockDataStore(ctrl)
	mockPlopDataStore.EXPECT().RemovePlopsByPod(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	mockFilter := filterMocks.NewMockFilter(ctrl)
	mockFilter.EXPECT().UpdateByPod(gomock.Any()).AnyTimes()
	mockFilter.EXPECT().DeleteByPod(gomock.Any()).AnyTimes()

	pods := podDatastore.NewPostgresDB(s.pool, mockProcessDataStore, mockPlopDataStore, mockFilter)

	return pods
}

func (s *PruningTestSuite) generateNodeDataStructures() testNodeDatastore.DataStore {
	ctrl := gomock.NewController(s.T())
	mockRiskDatastore := riskDatastoreMocks.NewMockDataStore(ctrl)
	mockRiskDatastore.EXPECT().RemoveRisk(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	nodeStore := nodePostgres.New(s.pool, false, concurrency.NewKeyFence())
	nodes := testNodeDatastore.NewWithPostgres(
		nodeStore,
		mockRiskDatastore,
		ranking.NewRanker(),
		ranking.NewRanker())

	return nodes
}

func (s *PruningTestSuite) generateAlertDataStructures(ctx context.Context) (alertDatastore.DataStore, configDatastore.DataStore, imageDatastore.DataStore, imageV2Datastore.DataStore, deploymentDatastore.DataStore) {
	// Initialize real datastore
	var (
		alerts alertDatastore.DataStore
		err    error
	)

	alerts = alertDatastore.GetTestPostgresDataStore(s.T(), s.pool)

	ctrl := gomock.NewController(s.T())

	mockBaselineDataStore := processBaselineDatastoreMocks.NewMockDataStore(ctrl)

	mockImageDatastore := imageDatastoreMocks.NewMockDataStore(ctrl)
	mockImageV2Datastore := imageV2DatastoreMocks.NewMockDataStore(ctrl)
	mockConfigDatastore := configDatastoreMocks.NewMockDataStore(ctrl)
	mockConfigDatastore.EXPECT().GetPrivateConfig(ctx).Return(testConfig.GetPrivateConfig(), nil)

	mockRiskDatastore := riskDatastoreMocks.NewMockDataStore(ctrl)

	deployments, err := deploymentDatastore.New(s.pool, nil, nil, mockBaselineDataStore, nil, mockRiskDatastore, nil, nil, ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(), platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(ctrl))
	require.NoError(s.T(), err)
	return alerts, mockConfigDatastore, mockImageDatastore, mockImageV2Datastore, deployments
}

func (s *PruningTestSuite) generateClusterDataStructures() (configDatastore.DataStore, deploymentDatastore.DataStore, clusterDatastore.DataStore) {
	// Setup mocks
	mockCtrl := gomock.NewController(s.T())
	mockBaselineDataStore := processBaselineDatastoreMocks.NewMockDataStore(mockCtrl)
	mockRiskDatastore := riskDatastoreMocks.NewMockDataStore(mockCtrl)
	alertDataStore := alertDatastoreMocks.NewMockDataStore(mockCtrl)
	namespaceDataStore := namespaceMocks.NewMockDataStore(mockCtrl)
	nodeDataStore := nodeDatastoreMocks.NewMockDataStore(mockCtrl)
	podDataStore := podMocks.NewMockDataStore(mockCtrl)
	imageIntegrationDataStore := imageIntegrationDatastoreMocks.NewMockDataStore(mockCtrl)
	secretDataStore := secretMocks.NewMockDataStore(mockCtrl)
	flowsDataStore := networkFlowDatastoreMocks.NewMockClusterDataStore(mockCtrl)
	netEntityDataStore := netEntityMocks.NewMockEntityDataStore(mockCtrl)
	serviceAccountMockDataStore := serviceAccountMocks.NewMockDataStore(mockCtrl)
	roleDataStore := roleMocks.NewMockDataStore(mockCtrl)
	roleBindingDataStore := roleBindingMocks.NewMockDataStore(mockCtrl)
	connMgr := connectionMocks.NewMockManager(mockCtrl)
	notifierMock := notifierMocks.NewMockProcessor(mockCtrl)
	networkBaselineMgr := networkBaselineMocks.NewMockManager(mockCtrl)
	compliancePruner := compliancePrunerMocks.NewMockPruner(mockCtrl)
	mockFilter := filterMocks.NewMockFilter(mockCtrl)
	clusterFlows := networkFlowDatastoreMocks.NewMockClusterDataStore(mockCtrl)
	flows := networkFlowDatastoreMocks.NewMockFlowDataStore(mockCtrl)
	clusterCVEs := clusterCVEDS.NewMockDataStore(mockCtrl)
	clusterInitStore := clusterInitStoreMocks.NewMockStore(mockCtrl)

	// A bunch of these get called when a cluster is deleted
	flowsDataStore.EXPECT().CreateFlowStore(gomock.Any(), gomock.Any()).AnyTimes().Return(networkFlowDatastoreMocks.NewMockFlowDataStore(mockCtrl), nil)
	flowsDataStore.EXPECT().RemoveFlowStore(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	connMgr.EXPECT().CloseConnection(gomock.Any()).AnyTimes().Return()
	namespaceDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return([]search.Result{}, nil)
	podDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	imageIntegrationDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	alertDataStore.EXPECT().SearchRawAlerts(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).AnyTimes().Return()
	podDataStore.EXPECT().RemovePod(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	imageIntegrationDataStore.EXPECT().RemoveImageIntegration(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	secretDataStore.EXPECT().SearchListSecrets(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	nodeDataStore.EXPECT().DeleteAllNodesForCluster(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	serviceAccountMockDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	roleDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	roleBindingDataStore.EXPECT().Search(gomock.Any(), gomock.Any()).AnyTimes().Return(nil, nil)
	netEntityDataStore.EXPECT().DeleteExternalNetworkEntitiesForCluster(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	networkBaselineMgr.EXPECT().ProcessPostClusterDelete(gomock.Any()).AnyTimes().Return(nil)
	secretDataStore.EXPECT().RemoveSecret(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	serviceAccountMockDataStore.EXPECT().RemoveServiceAccount(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	roleDataStore.EXPECT().RemoveRole(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	roleBindingDataStore.EXPECT().RemoveRoleBinding(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	mockRiskDatastore.EXPECT().RemoveRisk(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	mockBaselineDataStore.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	clusterFlows.EXPECT().GetFlowStore(gomock.Any(), gomock.Any()).AnyTimes().Return(flows, nil)
	flows.EXPECT().RemoveFlowsForDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	mockFilter.EXPECT().Delete(gomock.Any()).AnyTimes()
	clusterCVEs.EXPECT().DeleteClusterCVEsInternal(gomock.Any(), gomock.Any()).AnyTimes()
	if features.ComplianceEnhancements.Enabled() {
		compliancePruner.EXPECT().RemoveComplianceResourcesByCluster(gomock.Any(), gomock.Any()).AnyTimes()
	}

	mockConfigDatastore := configDatastoreMocks.NewMockDataStore(mockCtrl)

	deployments, err := deploymentDatastore.New(s.pool, nil, nil, mockBaselineDataStore, clusterFlows, mockRiskDatastore, nil, mockFilter, ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(), platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(mockCtrl))
	require.NoError(s.T(), err)

	clusterDataStore, err := clusterDatastore.New(
		clusterPostgres.New(s.pool),
		clusterHealthPostgres.New(s.pool),
		clusterCVEs,
		alertDataStore,
		imageIntegrationDataStore,
		namespaceDataStore,
		deployments,
		nodeDataStore,
		podDataStore,
		secretDataStore,
		flowsDataStore,
		netEntityDataStore,
		serviceAccountMockDataStore,
		roleDataStore,
		roleBindingDataStore,
		connMgr,
		notifierMock,
		ranking.NewRanker(),
		networkBaselineMgr,
		compliancePruner,
		clusterInitStore,
		nil,
		nil)
	require.NoError(s.T(), err)

	return mockConfigDatastore, deployments, clusterDataStore
}

func (s *PruningTestSuite) TestImagePruning() {
	var cases = []struct {
		name        string
		images      []*storage.Image
		deployment  *storage.Deployment
		pod         *storage.Pod
		expectedIDs []string
	}{
		{
			name: "No pruning",
			images: []*storage.Image{
				newImageInstance("id1", 1),
				newImageInstance("id2", 1),
			},
			expectedIDs: []string{"id1", "id2"},
		},
		{
			name: "one old and one new - no deployments nor pods",
			images: []*storage.Image{
				newImageInstance("id1", 1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			expectedIDs: []string{"id1"},
		},
		{
			name: "one old and one new - 1 deployment with new",
			images: []*storage.Image{
				newImageInstance("id1", 1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			deployment:  newDeployment("id1"),
			expectedIDs: []string{"id1"},
		},
		{
			name: "one old and one new - 1 pod with new",
			images: []*storage.Image{
				newImageInstance("id1", 1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			pod:         newPod(true, "id1"),
			expectedIDs: []string{"id1"},
		},
		{
			name: "one old and one new - 1 pod with old",
			images: []*storage.Image{
				newImageInstance("id1", 1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			pod:         newPod(true, "id2"),
			expectedIDs: []string{"id1", "id2"},
		},
		{
			name: "two old - 1 deployment with old",
			images: []*storage.Image{
				newImageInstance("id1", configDatastore.DefaultImageRetention+1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			deployment:  newDeployment("id2"),
			expectedIDs: []string{"id2"},
		},
		{
			name: "two old - 1 deployment and pod with old",
			images: []*storage.Image{
				newImageInstance("id1", configDatastore.DefaultImageRetention+1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			deployment:  newDeployment("id2"),
			pod:         newPod(true, "id2"),
			expectedIDs: []string{"id2"},
		},
		{
			name: "two old - 1 pod with old",
			images: []*storage.Image{
				newImageInstance("id1", configDatastore.DefaultImageRetention+1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			pod:         newPod(true, "id2"),
			expectedIDs: []string{"id2"},
		},
		{
			name: "two old - 1 pod with old",
			images: []*storage.Image{
				newImageInstance("id1", configDatastore.DefaultImageRetention+1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			pod:         newPod(true, "id2"),
			expectedIDs: []string{"id2"},
		},
		{
			name: "two old - 1 deployment and pod with old, but have references to old",
			images: []*storage.Image{
				newImageInstance("id1", configDatastore.DefaultImageRetention+1),
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			deployment: &storage.Deployment{
				Id: fixtureconsts.Deployment1,
				Containers: []*storage.Container{
					{
						Image: &storage.ContainerImage{
							Id:   "sha256:id1",
							IdV2: uuid.NewV5FromNonUUIDs("ghcr.io/stackrox/rox:latest@sha256:id1", "sha256:id1").String(),
						},
					},
				},
			},
			pod:         newPod(true, "id2"),
			expectedIDs: []string{"id1", "id2"},
		},
		{
			name: "one new - 1 pod with new, but terminated",
			images: []*storage.Image{
				newImageInstance("id1", 1),
			},
			pod:         newPod(false, "id1"),
			expectedIDs: []string{"id1"},
		},
		{
			name: "one old - 1 pod with old, but terminated",
			images: []*storage.Image{
				newImageInstance("id2", configDatastore.DefaultImageRetention+1),
			},
			pod:         newPod(false, "id2"),
			expectedIDs: []string{},
		},
	}

	scc := sac.TestScopeCheckerCoreFromAccessResourceMap(s.T(),
		[]permissions.ResourceWithAccess{
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Administration),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Alert),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Deployment),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Image),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.DeploymentExtension),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Alert),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Deployment),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Image),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.DeploymentExtension),
		})

	ctx := sac.WithGlobalAccessScopeChecker(context.Background(), scc)

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			// Get all of the image constructs because I update the time within the store
			// So to test need to update them separately
			alerts, config, images, imagesV2, deployments, pods := s.generateImageDataStructures(ctx)
			nodes := s.generateNodeDataStructures()

			gc := newGarbageCollector(alerts, nodes, images, imagesV2, nil, deployments, pods,
				nil, nil, nil, config, nil,
				nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil).(*garbageCollectorImpl)
			gc.postgres = s.pool

			// Add images, deployments, and pods into the datastores
			if c.deployment != nil {
				require.NoError(t, deployments.UpsertDeployment(ctx, c.deployment))
			}
			if c.pod != nil {
				if c.deployment != nil {
					c.pod.DeploymentId = c.deployment.GetId()
				}
				require.NoError(t, pods.UpsertPod(ctx, c.pod))
			}
			for _, image := range c.images {
				if features.FlattenImageData.Enabled() {
					image.Id = types.NewDigest(image.GetId()).Digest()
					imageV2 := utils.ConvertToV2(image)
					require.NoError(t, imagesV2.UpsertImage(ctx, imageV2))
				} else {
					image.Id = types.NewDigest(image.GetId()).Digest()
					require.NoError(t, images.UpsertImage(ctx, image))
				}
			}

			privateConfig, err := config.GetPrivateConfig(ctx)
			require.NoError(t, err, "failed to get config")
			gc.collectImages(privateConfig)

			if features.FlattenImageData.Enabled() {
				remainingImages, err := imagesV2.SearchRawImages(ctx, search.EmptyQuery())
				require.NoError(t, err)

				ids := make([]string, 0, len(remainingImages))
				for _, i := range remainingImages {
					ids = append(ids, i.GetDigest())
				}
				for i, eid := range c.expectedIDs {
					c.expectedIDs[i] = types.NewDigest(eid).Digest()
				}

				assert.ElementsMatch(t, c.expectedIDs, ids)

				cleanUpIDs := make([]string, 0, len(remainingImages))
				for _, image := range remainingImages {
					cleanUpIDs = append(cleanUpIDs, image.GetId())
				}
				require.NoError(t, imagesV2.DeleteImages(ctx, cleanUpIDs...))

				if c.pod != nil {
					require.NoError(t, pods.RemovePod(ctx, c.pod.GetId()))
				}
			} else {
				remainingImages, err := images.SearchListImages(ctx, search.EmptyQuery())
				require.NoError(t, err)

				ids := make([]string, 0, len(remainingImages))
				for _, i := range remainingImages {
					ids = append(ids, i.GetId())
				}
				for i, eid := range c.expectedIDs {
					c.expectedIDs[i] = types.NewDigest(eid).Digest()
				}

				assert.ElementsMatch(t, c.expectedIDs, ids)

				var cleanUpIDs []string
				for _, image := range c.images {
					cleanUpIDs = append(cleanUpIDs, image.GetId())
				}
				require.NoError(t, images.DeleteImages(ctx, cleanUpIDs...))

				if c.pod != nil {
					require.NoError(t, pods.RemovePod(ctx, c.pod.GetId()))
				}
			}
		})
	}
}

func (s *PruningTestSuite) TestImagePruningSameDigestDifferentName() {
	if !features.FlattenImageData.Enabled() {
		s.T().Skip("only applicable when FlattenImageData is enabled")
	}

	ctx := sac.WithAllAccess(context.Background())

	digest := types.NewDigest("shareddigest").Digest()
	differentDigest := types.NewDigest("newdigest").Digest()

	nameA := &storage.ImageName{FullName: "ghcr.io/stackrox/imageA:latest@" + digest}
	nameB := &storage.ImageName{FullName: "ghcr.io/stackrox/imageB:latest@" + digest}
	oldTimestamp := protoconv.ConvertTimeToTimestamp(
		time.Now().Add(-24 * time.Duration(configDatastore.DefaultImageRetention+1) * time.Hour),
	)

	imageA := &storage.ImageV2{
		Id:          utils.NewImageV2ID(nameA, digest),
		Digest:      digest,
		Name:        nameA,
		LastUpdated: oldTimestamp,
	}
	imageB := &storage.ImageV2{
		Id:          utils.NewImageV2ID(nameB, digest),
		Digest:      digest,
		Name:        nameB,
		LastUpdated: oldTimestamp,
	}

	type testCase struct {
		name             string
		images           []*storage.ImageV2
		deployments      []*storage.Deployment
		pods             []*storage.Pod
		expectedImageIDs []string
	}

	cases := []testCase{
		{
			name:   "active pod from different deployment with same digest - should prune unreferenced image",
			images: []*storage.ImageV2{imageA, imageB},
			deployments: []*storage.Deployment{
				{
					Id: fixtureconsts.Deployment1,
					Containers: []*storage.Container{
						{
							Image: &storage.ContainerImage{
								Id:   digest,
								IdV2: imageB.GetId(),
								Name: nameB,
							},
						},
					},
				},
			},
			pods: []*storage.Pod{
				{
					Id:           fixtureconsts.PodUID1,
					DeploymentId: fixtureconsts.Deployment1,
					LiveInstances: []*storage.ContainerInstance{
						{ImageDigest: digest},
					},
				},
			},
			expectedImageIDs: []string{imageB.GetId()},
		},
		{
			name:   "stuck pod - deployment no longer references digest - should not prune",
			images: []*storage.ImageV2{imageA},
			deployments: []*storage.Deployment{
				{
					Id: fixtureconsts.Deployment1,
					Containers: []*storage.Container{
						{
							Image: &storage.ContainerImage{
								Id:   differentDigest,
								IdV2: uuid.NewV5FromNonUUIDs("ghcr.io/stackrox/imageA:v2@"+differentDigest, differentDigest).String(),
								Name: &storage.ImageName{FullName: "ghcr.io/stackrox/imageA:v2@" + differentDigest},
							},
						},
					},
				},
			},
			pods: []*storage.Pod{
				{
					Id:           fixtureconsts.PodUID1,
					DeploymentId: fixtureconsts.Deployment1,
					LiveInstances: []*storage.ContainerInstance{
						{ImageDigest: digest},
					},
				},
			},
			expectedImageIDs: []string{imageA.GetId()},
		},
		{
			name:   "stuck pod in one deployment, different deployment has same digest - should not prune",
			images: []*storage.ImageV2{imageA, imageB},
			deployments: []*storage.Deployment{
				{
					Id: fixtureconsts.Deployment1,
					Containers: []*storage.Container{
						{
							Image: &storage.ContainerImage{
								Id:   differentDigest,
								IdV2: uuid.NewV5FromNonUUIDs("ghcr.io/stackrox/imageA:v2@"+differentDigest, differentDigest).String(),
								Name: &storage.ImageName{FullName: "ghcr.io/stackrox/imageA:v2@" + differentDigest},
							},
						},
					},
				},
				{
					Id: fixtureconsts.Deployment2,
					Containers: []*storage.Container{
						{
							Image: &storage.ContainerImage{
								Id:   digest,
								IdV2: imageB.GetId(),
								Name: nameB,
							},
						},
					},
				},
			},
			pods: []*storage.Pod{
				{
					Id:           fixtureconsts.PodUID1,
					DeploymentId: fixtureconsts.Deployment1,
					LiveInstances: []*storage.ContainerInstance{
						{ImageDigest: digest},
					},
				},
			},
			expectedImageIDs: []string{imageA.GetId(), imageB.GetId()},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			defer func() {
				_, _ = s.pool.Exec(ctx, "TRUNCATE images_v2, deployments, pods CASCADE")
			}()

			_, config, _, imagesV2, deployments, pods := s.generateImageDataStructures(ctx)
			gc := newGarbageCollector(nil, nil, nil, imagesV2, nil, deployments, pods,
				nil, nil, nil, config, nil,
				nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil).(*garbageCollectorImpl)
			gc.postgres = s.pool

			for _, dep := range c.deployments {
				require.NoError(t, deployments.UpsertDeployment(ctx, dep))
			}
			for _, pod := range c.pods {
				require.NoError(t, pods.UpsertPod(ctx, pod))
			}
			for _, img := range c.images {
				require.NoError(t, imagesV2.UpsertImage(ctx, img))
			}

			privateConfig, err := config.GetPrivateConfig(ctx)
			require.NoError(t, err)
			gc.collectImages(privateConfig)

			remainingImages, err := imagesV2.SearchRawImages(ctx, search.EmptyQuery())
			require.NoError(t, err)

			remainingIDs := make([]string, 0, len(remainingImages))
			for _, img := range remainingImages {
				remainingIDs = append(remainingIDs, img.GetId())
			}
			assert.ElementsMatch(t, c.expectedImageIDs, remainingIDs)
		})
	}
}

func (s *PruningTestSuite) TestClusterPruning() {
	s.T().Setenv(defaults.ImageFlavorEnvName, defaults.ImageFlavorNameRHACSRelease)

	versionUtils.SetExampleVersion(s.T())

	var cases = []struct {
		name          string
		recentlyRun   bool
		config        *storage.PrivateConfig
		clusters      []*storage.Cluster
		expectedNames []string
	}{
		{
			name:   "No pruning if config is set to 0 retention days",
			config: getCluserRetentionConfig(0, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
				"UNHEALTHY cluster last contacted more than retention days ago",
			},
		},
		{
			name:        "No pruning if it hasn't been 24hrs since last run",
			recentlyRun: true,
			config:      getCluserRetentionConfig(60, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
				"UNHEALTHY cluster last contacted more than retention days ago",
			},
		},
		{
			name:   "No pruning if config recently updated",
			config: getCluserRetentionConfig(60, 90, 23),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
				"UNHEALTHY cluster last contacted more than retention days ago",
			},
		},
		{
			name:   "No pruning if config was created less than retention days ago",
			config: getCluserRetentionConfig(10, 5, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster with last contact time before config creation time",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
				"UNHEALTHY cluster with last contact time before config creation time",
			},
		},
		{
			name:   "No pruning if only one cluster",
			config: getCluserRetentionConfig(60, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"UNHEALTHY cluster last contacted more than retention days ago",
			},
		},
		{
			name:   "No pruning if all clusters are unhealthy",
			config: getCluserRetentionConfig(60, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
				{
					Name:         "Another UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"UNHEALTHY cluster last contacted more than retention days ago",
				"Another UNHEALTHY cluster last contacted more than retention days ago",
			},
		},
		{
			name:   "Prune unhealthy cluster",
			config: getCluserRetentionConfig(6, 9, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
			},
		},
		{
			name:   "1 healthy cluster, 3 unhealthy clusters (1 excluded, 1 unhealthy recently, 1 past retention)",
			config: getCluserRetentionConfig(60, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster matching a label to ignore the cluster",
					Labels:       map[string]string{"k2": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
				{
					Name:         "UNHEALTHY cluster with fewer than retentionDays since last contact",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(10),
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
				"UNHEALTHY cluster matching a label to ignore the cluster",
				"UNHEALTHY cluster with fewer than retentionDays since last contact",
			},
		},
		{
			name:   "Multiple unhealthy clusters",
			config: getCluserRetentionConfig(60, 90, 72),
			clusters: []*storage.Cluster{
				{
					Name:         "HEALTHY cluster",
					HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
				},
				{
					Name:         "UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(80),
				},
				{
					Name:         "Another UNHEALTHY cluster last contacted more than retention days ago",
					Labels:       map[string]string{"k1": "v2"},
					HealthStatus: unhealthyClusterStatus(100),
				},
			},
			expectedNames: []string{
				"HEALTHY cluster",
			},
		},
	}
	ctx := sac.WithAllAccess(context.Background())

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			_, deploymentsDS, clusterDS := s.generateClusterDataStructures()

			for _, cluster := range c.clusters {
				clusterID, err := clusterDS.AddCluster(ctx, cluster)
				require.NoError(t, err)
				require.NoError(t, clusterDS.UpdateClusterHealth(ctx, clusterID, cluster.GetHealthStatus()))
			}

			if c.recentlyRun {
				lastClusterPruneTime = time.Now()
			} else {
				lastClusterPruneTime = time.Now().Add(-24 * time.Hour)
			}

			gc := newGarbageCollector(nil, nil, nil, nil, clusterDS, deploymentsDS, nil,
				nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil).(*garbageCollectorImpl)
			gc.collectClusters(c.config)

			// Now get all clusters and compare the names to ensure only the expected ones exist
			finalClusters, err := clusterDS.GetClusters(ctx)
			require.NoError(t, err)
			require.Len(t, finalClusters, len(c.expectedNames), "Did not find expected number of clusters after gc")

			for _, cluster := range finalClusters {
				require.NotEqual(t, -1, slices.Index(c.expectedNames, cluster.GetName()), "cluster %s should have been deleted", cluster.GetName())
				// Remove the cluster to be ready for next test
				require.NoError(t, clusterDS.RemoveCluster(s.ctx, cluster.GetId(), nil))
			}
		})
	}
}

func (s *PruningTestSuite) TestClusterPruningCentralCheck() {
	s.T().Setenv(defaults.ImageFlavorEnvName, defaults.ImageFlavorNameRHACSRelease)

	versionUtils.SetExampleVersion(s.T())

	var cases = []struct {
		name                string
		deploys             []*storage.Deployment
		shouldDeleteCluster bool
	}{
		{
			name:                "Don't prune if cluster has central",
			deploys:             []*storage.Deployment{customDeployment("central", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"})},
			shouldDeleteCluster: false,
		},
		{
			name:                "Don't prune if cluster has central in different namespace",
			deploys:             []*storage.Deployment{customDeployment("central", "myownnamespace", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"})},
			shouldDeleteCluster: false,
		},
		{
			name:                "Don't prune if cluster has central with extra labels",
			deploys:             []*storage.Deployment{customDeployment("central", "stackrox", map[string]string{"app": "central", "helm.sh/chart": "stackrox-central-services-70.0.0"}, map[string]string{"owner": "stackrox"})},
			shouldDeleteCluster: false,
		},
		{
			name:                "Don't prune if cluster has central with extra annotations",
			deploys:             []*storage.Deployment{customDeployment("central", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox", "meta.helm.sh/release-name": "stackrox-central-services"})},
			shouldDeleteCluster: false,
		},
		{
			name:                "Prune if cluster has non-central deployment based on name",
			deploys:             []*storage.Deployment{customDeployment("centrally", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"})},
			shouldDeleteCluster: true,
		},
		{
			name:                "Prune if cluster has non-central deployment based on label",
			deploys:             []*storage.Deployment{customDeployment("central", "stackrox", map[string]string{"app": "centrally"}, map[string]string{"owner": "stackrox"})},
			shouldDeleteCluster: true,
		},
		{
			name:                "Prune if cluster has non-central deployment based on annotation",
			deploys:             []*storage.Deployment{customDeployment("central", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackroxy"})},
			shouldDeleteCluster: true,
		},
		{
			name: "Don't prune if cluster has multiple centrals",
			deploys: []*storage.Deployment{
				customDeployment("central", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"}),
				customDeployment("central", "stackrox2", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"}),
			},
			shouldDeleteCluster: false,
		},
		{
			name: "Don't prune if cluster has multiple deploys with one being central",
			deploys: []*storage.Deployment{
				customDeployment("central", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"}),
				customDeployment("centrally", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"}),
			},
			shouldDeleteCluster: false,
		},
		{
			name: "Prune if cluster has multiple deploys with none being central",
			deploys: []*storage.Deployment{
				customDeployment("central", "stackrox", map[string]string{"app": "centrally"}, map[string]string{"owner": "stackrox"}),
				customDeployment("centrally", "stackrox", map[string]string{"app": "central"}, map[string]string{"owner": "stackrox"}),
			},
			shouldDeleteCluster: true,
		},
	}
	ctx := sac.WithAllAccess(context.Background())

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			_, deploymentsDS, clusterDS := s.generateClusterDataStructures()

			// Add the unhealthy cluster that is under test
			cluster := &storage.Cluster{
				Name:         "Unhealthy cluster",
				HealthStatus: unhealthyClusterStatus(80),
			}
			clusterID, err := clusterDS.AddCluster(ctx, cluster)
			require.NoError(t, err)
			require.NoError(t, clusterDS.UpdateClusterHealth(ctx, clusterID, cluster.GetHealthStatus()))

			// Add the deployments whose params are being changed for this test
			for _, d := range c.deploys {
				d.ClusterId = cluster.GetId()
				d.ClusterName = cluster.GetName()
				require.NoError(t, deploymentsDS.UpsertDeployment(ctx, d))
			}

			// Add another random deployment in just for variety
			randDeploy := fixtures.GetDeployment()
			randDeploy.ClusterId = cluster.GetId()
			require.NoError(t, deploymentsDS.UpsertDeployment(ctx, randDeploy))

			// Add in a healthy cluster because GC won't run unless there are two cluster
			_, err = clusterDS.AddCluster(ctx, &storage.Cluster{
				Name:         "HEALTHY cluster",
				HealthStatus: &storage.ClusterHealthStatus{SensorHealthStatus: storage.ClusterHealthStatus_HEALTHY},
			})
			require.NoError(t, err)

			// Run GC
			lastClusterPruneTime = time.Now().Add(-24 * time.Hour)

			gc := newGarbageCollector(nil, nil, nil, nil, clusterDS, deploymentsDS, nil,
				nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil).(*garbageCollectorImpl)
			gc.collectClusters(getCluserRetentionConfig(60, 90, 72))

			// Now get all clusters and compare the names to ensure only the expected ones exist
			finalClusters, err := clusterDS.GetClusters(ctx)
			require.NoError(t, err)

			expectedClusters := map[string]bool{
				cluster.GetName(): !c.shouldDeleteCluster,
				"HEALTHY cluster": true,
			}

			for _, cluster := range finalClusters {
				require.True(t, expectedClusters[cluster.GetName()], "cluster %s should have been deleted", cluster.GetName())
				// Remove the cluster to be ready for next test
				require.NoError(t, clusterDS.RemoveCluster(s.ctx, cluster.GetId(), nil))
			}
		})
	}
}

func unhealthyClusterStatus(daysSinceLastContact int) *storage.ClusterHealthStatus {
	return &storage.ClusterHealthStatus{
		SensorHealthStatus: storage.ClusterHealthStatus_UNHEALTHY,
		LastContact:        daysAgo(daysSinceLastContact),
	}
}

func getCluserRetentionConfig(retentionDays int, createdBeforeDays int, lastUpdatedBeforeHours int) *storage.PrivateConfig {
	lastUpdateTime := hoursAgo(lastUpdatedBeforeHours)
	creationTime := daysAgo(createdBeforeDays)
	return &storage.PrivateConfig{
		DecommissionedClusterRetention: &storage.DecommissionedClusterRetentionConfig{
			RetentionDurationDays: int32(retentionDays),
			IgnoreClusterLabels: map[string]string{
				"k1": "v1",
				"k2": "v2",
				"k3": "v3",
			},
			LastUpdated: lastUpdateTime,
			CreatedAt:   creationTime,
		}}
}

func customDeployment(name string, namespace string, labels map[string]string, annotations map[string]string) *storage.Deployment {
	deploy := fixtures.LightweightDeployment()
	deploy.Id = uuid.NewV4().String()
	deploy.Name = name
	deploy.Namespace = namespace
	deploy.Labels = labels
	deploy.Annotations = annotations
	return deploy
}

func (s *PruningTestSuite) TestAlertPruning() {
	existsDeployment := &storage.Deployment{
		Id:        fixtureconsts.Deployment1,
		Name:      "test deployment",
		Namespace: "ns",
		ClusterId: fixtureconsts.Cluster1,
	}

	var cases = []struct {
		name                 string
		alerts               []*storage.Alert
		expectedIDsRemaining []string
		deployments          []*storage.Deployment
	}{
		{
			name: "No pruning",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, 1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ACTIVE),
				newAlertInstance(fixtureconsts.Alert2, 1, storage.LifecycleStage_RUNTIME, storage.ViolationState_RESOLVED),
				newAlertInstance(fixtureconsts.Alert3, 1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ATTEMPTED),
				newAlertInstance(fixtureconsts.Alert4, 1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert1, fixtureconsts.Alert2, fixtureconsts.Alert3, fixtureconsts.Alert4},
		},
		{
			name: "One old alert, and one new alert",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, 1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ACTIVE),
				newAlertInstance(fixtureconsts.Alert2, testRetentionAllRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_RESOLVED),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert1},
		},
		{
			name: "One old runtime alert, and one old deploy time unresolved alert",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, testRetentionAllRuntime+1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newAlertInstance(fixtureconsts.Alert2, testRetentionAllRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_RESOLVED),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert1},
		},
		{
			name: "one old deploy time alert resolved",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, testRetentionResolvedDeploy+1, storage.LifecycleStage_DEPLOY, storage.ViolationState_RESOLVED),
			},
			expectedIDsRemaining: []string{},
		},
		{
			name: "two old-ish runtime alerts, one with no deployment",
			alerts: []*storage.Alert{
				newAlertInstanceWithDeployment(fixtureconsts.Alert1, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_RESOLVED, nil),
				newAlertInstanceWithDeployment(fixtureconsts.Alert2, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_RESOLVED, existsDeployment),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert2},
			deployments: []*storage.Deployment{
				existsDeployment,
			},
		},
		{
			name: "expired runtime alert with no deployment",
			alerts: []*storage.Alert{
				newAlertInstanceWithDeployment(fixtureconsts.Alert1, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ACTIVE, nil),
			},
			expectedIDsRemaining: []string{},
		},
		{
			name: "One old attempted deploy alert, and one new attempted deploy alert",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, 1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ATTEMPTED),
				newAlertInstance(fixtureconsts.Alert2, testRetentionAttemptedDeploy+1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ATTEMPTED),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert1},
		},
		{
			name: "Attempted runtime retention > deleted runtime retention",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert1, 1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED),
				newAlertInstance(fixtureconsts.Alert2, testRetentionDeletedRuntime-1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED),
				newAlertInstance(fixtureconsts.Alert3, testRetentionAttemptedRuntime-1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert1, fixtureconsts.Alert2},
		},
		{
			name: "Attempted runtime alert with no deployment",
			alerts: []*storage.Alert{
				newAlertInstance(fixtureconsts.Alert2, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED),
			},
			expectedIDsRemaining: []string{},
		},
		{
			name: "Attempted runtime alerts, one with no deployment",
			alerts: []*storage.Alert{
				newAlertInstanceWithDeployment(fixtureconsts.Alert1, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED, nil),
				newAlertInstanceWithDeployment(fixtureconsts.Alert2, testRetentionDeletedRuntime+1, storage.LifecycleStage_RUNTIME, storage.ViolationState_ATTEMPTED, existsDeployment),
			},
			expectedIDsRemaining: []string{fixtureconsts.Alert2},
			deployments: []*storage.Deployment{
				existsDeployment,
			},
		},
	}
	scc := sac.TestScopeCheckerCoreFromAccessResourceMap(s.T(),
		[]permissions.ResourceWithAccess{
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Administration),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Alert),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Deployment),
			resourceWithAccess(storage.Access_READ_ACCESS, resources.Image),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Alert),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Deployment),
			resourceWithAccess(storage.Access_READ_WRITE_ACCESS, resources.Image),
		})

	ctx := sac.WithGlobalAccessScopeChecker(context.Background(), scc)

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			// Get all of the image constructs because I update the time within the store
			// So to test need to update them separately
			alerts, config, images, imagesV2, deployments := s.generateAlertDataStructures(ctx)
			nodes := s.generateNodeDataStructures()

			gc := newGarbageCollector(alerts, nodes, images, imagesV2, nil, deployments, nil,
				nil, nil, nil, config, nil,
				nil, nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil).(*garbageCollectorImpl)

			// Add alerts into the datastores
			for _, alert := range c.alerts {
				require.NoError(t, alerts.UpsertAlert(ctx, alert))
			}
			for _, deployment := range c.deployments {
				require.NoError(t, deployments.UpsertDeployment(ctx, deployment))
			}
			all, err := alerts.Search(ctx, getAllAlerts(), false)
			if err != nil {
				t.Error(err)
			}
			log.Infof("All query returns %d objects: %v", len(all), search.ResultsToIDs(all))

			privateConfig, err := config.GetPrivateConfig(ctx)
			require.NoError(t, err, "failed to get config")

			// Garbage collect all of the alerts
			gc.collectAlerts(privateConfig)

			// Grab the actual remaining alerts and make sure they match the alerts expected to be remaining
			remainingAlerts, err := alerts.SearchListAlerts(ctx, getAllAlerts(), false)
			require.NoError(t, err)

			log.Infof("Remaining alerts: %v", remainingAlerts)
			ids := make([]string, 0, len(remainingAlerts))
			for _, i := range remainingAlerts {
				ids = append(ids, i.GetId())
			}

			assert.ElementsMatch(t, c.expectedIDsRemaining, ids)

			// Clear out the remaining alerts for the next run
			err = alerts.DeleteAlerts(s.ctx, ids...)
			require.NoError(t, err)
		})
	}
}

func daysAgo(days int) *timestamppb.Timestamp {
	t := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	return protocompat.ConvertTimeToTimestampOrNil(&t)
}

func hoursAgo(hours int) *timestamppb.Timestamp {
	t := time.Now().Add(-time.Duration(hours) * time.Hour)
	return protocompat.ConvertTimeToTimestampOrNil(&t)
}

func newListAlertWithDeployment(id string, age time.Duration, deploymentID string, stage storage.LifecycleStage, state storage.ViolationState) *storage.ListAlert {
	alertTime := time.Now().Add(-age)
	return &storage.ListAlert{
		Id: id,
		Entity: &storage.ListAlert_Deployment{
			Deployment: &storage.ListAlertDeployment{Id: deploymentID},
		},
		State:          state,
		LifecycleStage: stage,
		Time:           protoconv.ConvertTimeToTimestamp(alertTime),
	}
}

func newIndicatorWithDeployment(id string, age time.Duration, deploymentID string) *storage.ProcessIndicator {
	signalTime := time.Now().Add(-age)
	return &storage.ProcessIndicator{
		Id:            id,
		DeploymentId:  deploymentID,
		ContainerName: "",
		PodId:         "",
		Signal: &storage.ProcessSignal{
			Time: protoconv.ConvertTimeToTimestamp(signalTime),
		},
	}
}

func newIndicatorWithDeploymentAndPod(id string, age time.Duration, deploymentID, podUID string) *storage.ProcessIndicator {
	indicator := newIndicatorWithDeployment(id, age, deploymentID)
	indicator.PodUid = podUID
	return indicator
}

func (s *PruningTestSuite) TestRemoveOrphanedProcesses() {
	cases := []struct {
		name              string
		initialProcesses  []*storage.ProcessIndicator
		deployments       set.FrozenStringSet
		pods              set.FrozenStringSet
		expectedDeletions []string
	}{
		{
			name: "no deployments nor pods - remove all old indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment2, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(),
			pods:              set.NewFrozenStringSet(),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1, fixtureconsts.ProcessIndicatorID2, fixtureconsts.ProcessIndicatorID3},
		},
		{
			name: "no deployments nor pods - remove no new orphaned indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 20*time.Minute, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment2, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 20*time.Minute, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(),
			pods:              set.NewFrozenStringSet(),
			expectedDeletions: []string{},
		},
		{
			name: "all pods separate deployments - remove no indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment2, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1, fixtureconsts.Deployment2, fixtureconsts.Deployment3),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1, fixtureconsts.PodUID2, fixtureconsts.PodUID3),
			expectedDeletions: []string{},
		},
		{
			name: "all pods same deployment - remove no indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1, fixtureconsts.PodUID2, fixtureconsts.PodUID3),
			expectedDeletions: []string{},
		},
		{
			name: "some pods separate deployments - remove some indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment2, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment3, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment3),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID3),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1},
		},
		{
			name: "some pods same deployment - remove some indicators",
			initialProcesses: []*storage.ProcessIndicator{
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID1, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID1),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID2, 20*time.Minute, fixtureconsts.Deployment1, fixtureconsts.PodUID2),
				newIndicatorWithDeploymentAndPod(fixtureconsts.ProcessIndicatorID3, 1*time.Hour, fixtureconsts.Deployment1, fixtureconsts.PodUID3),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID3),
			expectedDeletions: []string{fixtureconsts.ProcessIndicatorID1},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			db := pgtest.ForT(t)
			processes := processIndicatorDatastoreMocks.NewMockDataStore(ctrl)
			plopDS := plopDatastore.GetTestPostgresDataStore(t, db)
			gci := &garbageCollectorImpl{
				processes: processes,
				plops:     plopDS,
				postgres:  db.DB,
			}

			// Populate some actual data so the query returns what needs deleted
			deploymentDS, err := deploymentDatastore.GetTestPostgresDataStore(t, db.DB)
			s.Nil(err)
			for deploymentID := range c.deployments.All() {
				s.NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: deploymentID, ClusterId: fixtureconsts.Cluster1}))
			}

			podDS := podDatastore.GetTestPostgresDataStore(t, db.DB)
			for podID := range c.pods.All() {
				err := podDS.UpsertPod(s.ctx, &storage.Pod{Id: podID, ClusterId: fixtureconsts.Cluster1})
				s.Nil(err)
			}

			actualProcessDatastore := processIndicatorDatastore.GetTestPostgresDataStore(t, db.DB)
			s.NoError(actualProcessDatastore.AddProcessIndicators(s.ctx, c.initialProcesses...))

			processes.EXPECT().PruneProcessIndicators(gomock.Any(), c.expectedDeletions, gomock.Any()).AnyTimes()
			gci.removeOrphanedProcesses()
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedPLOPs() {
	plopID1 := uuid.NewV4().String()

	now := time.Now()
	aSecondAgo := now.Add(-1 * time.Second)
	anHourAgo := now.Add(-1 * time.Hour)

	cases := []struct {
		name              string
		initialPlops      []*storage.ProcessListeningOnPortStorage
		deployments       set.FrozenStringSet
		pods              set.FrozenStringSet
		expectedDeletions []string
	}{
		{
			name: "Plop is active but does not have a matching deployment so it should be removed",
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				{
					Id:                 plopID1,
					Port:               1234,
					Protocol:           storage.L4Protocol_L4_PROTOCOL_TCP,
					CloseTimestamp:     nil,
					ProcessIndicatorId: fixtureconsts.ProcessIndicatorID1,
					Closed:             false,
					Process: &storage.ProcessIndicatorUniqueKey{
						PodId:               fixtureconsts.PodUID1,
						ContainerName:       "test_container1",
						ProcessName:         "test_process1",
						ProcessArgs:         "test_arguments1",
						ProcessExecFilePath: "test_path1",
					},
					DeploymentId: fixtureconsts.Deployment1,
					PodUid:       fixtureconsts.PodUID1,
				},
			},
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1),
			expectedDeletions: []string{plopID1},
		},
		{
			name: "Plop is closed but not expired so it is not removed",
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				{
					Id:                 plopID1,
					Port:               1234,
					Protocol:           storage.L4Protocol_L4_PROTOCOL_TCP,
					CloseTimestamp:     protoconv.ConvertTimeToTimestampOrNil(aSecondAgo),
					ProcessIndicatorId: fixtureconsts.ProcessIndicatorID1,
					Closed:             true,
					Process: &storage.ProcessIndicatorUniqueKey{
						PodId:               fixtureconsts.PodUID1,
						ContainerName:       "test_container1",
						ProcessName:         "test_process1",
						ProcessArgs:         "test_arguments1",
						ProcessExecFilePath: "test_path1",
					},
					DeploymentId: fixtureconsts.Deployment1,
					PodUid:       fixtureconsts.PodUID1,
				},
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1),
			expectedDeletions: []string{},
		},
		{
			name: "Plop is expired so it should be removed",
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				{
					Id:                 plopID1,
					Port:               1234,
					Protocol:           storage.L4Protocol_L4_PROTOCOL_TCP,
					CloseTimestamp:     protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					ProcessIndicatorId: fixtureconsts.ProcessIndicatorID1,
					Closed:             true,
					Process: &storage.ProcessIndicatorUniqueKey{
						PodId:               fixtureconsts.PodUID1,
						ContainerName:       "test_container1",
						ProcessName:         "test_process1",
						ProcessArgs:         "test_arguments1",
						ProcessExecFilePath: "test_path1",
					},
					DeploymentId: fixtureconsts.Deployment1,
					PodUid:       fixtureconsts.PodUID1,
				},
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1),
			expectedDeletions: []string{plopID1},
		},
		{
			name: "Plop is active but it has a PodUid that does not match any pod so it is removed",
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				{
					Id:                 plopID1,
					Port:               1234,
					Protocol:           storage.L4Protocol_L4_PROTOCOL_TCP,
					CloseTimestamp:     nil,
					ProcessIndicatorId: fixtureconsts.ProcessIndicatorID1,
					Closed:             false,
					Process: &storage.ProcessIndicatorUniqueKey{
						PodId:               fixtureconsts.PodUID1,
						ContainerName:       "test_container1",
						ProcessName:         "test_process1",
						ProcessArgs:         "test_arguments1",
						ProcessExecFilePath: "test_path1",
					},
					DeploymentId: fixtureconsts.Deployment1,
					PodUid:       fixtureconsts.PodUID1,
				},
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			expectedDeletions: []string{plopID1},
		},
		{
			name: "Plop is active and matches a deployment and pod so it is not deleted",
			initialPlops: []*storage.ProcessListeningOnPortStorage{
				{
					Id:                 plopID1,
					Port:               1234,
					Protocol:           storage.L4Protocol_L4_PROTOCOL_TCP,
					CloseTimestamp:     nil,
					ProcessIndicatorId: fixtureconsts.ProcessIndicatorID1,
					Closed:             false,
					Process: &storage.ProcessIndicatorUniqueKey{
						PodId:               fixtureconsts.PodUID1,
						ContainerName:       "test_container1",
						ProcessName:         "test_process1",
						ProcessArgs:         "test_arguments1",
						ProcessExecFilePath: "test_path1",
					},
					DeploymentId: fixtureconsts.Deployment1,
					PodUid:       fixtureconsts.PodUID1,
				},
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1),
			pods:              set.NewFrozenStringSet(fixtureconsts.PodUID1),
			expectedDeletions: []string{},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			db := pgtest.ForT(t)
			plopDBstore := plopStore.NewFullStore(db)
			plopDS := plopDatastore.GetTestPostgresDataStore(t, db)
			gci := &garbageCollectorImpl{
				postgres: db,
				plops:    plopDS,
			}

			// Populate some actual data so the query returns what needs deleted
			deploymentDS, err := deploymentDatastore.GetTestPostgresDataStore(t, db.DB)
			s.Nil(err)
			for deploymentID := range c.deployments.All() {
				s.NoError(deploymentDS.UpsertDeployment(s.ctx, &storage.Deployment{Id: deploymentID, ClusterId: fixtureconsts.Cluster1}))
			}

			podDS := podDatastore.GetTestPostgresDataStore(t, db.DB)
			for podID := range c.pods.All() {
				err := podDS.UpsertPod(s.ctx, &storage.Pod{Id: podID, ClusterId: fixtureconsts.Cluster1})
				s.Nil(err)
			}

			err = plopDBstore.UpsertMany(pruningCtx, c.initialPlops)
			s.Require().NoError(err)

			// Make sure it is there
			plopIDs, err := plopDBstore.GetIDs(pruningCtx)
			s.Require().NoError(err)
			s.Require().Contains(plopIDs, c.initialPlops[0].GetId())

			gci.removeOrphanedPLOPs()

			// Fetch the IDs again after the prune
			plopIDs, err = plopDBstore.GetIDs(pruningCtx)
			s.Require().NoError(err)
			if len(c.expectedDeletions) == 0 {
				s.Require().Contains(plopIDs, c.initialPlops[0].GetId())
			} else {
				s.Require().NotContains(plopIDs, c.initialPlops[0].GetId())
			}
		})
	}
}

func (s *PruningTestSuite) TestMarkOrphanedAlerts() {
	cases := []struct {
		name              string
		initialAlerts     []*storage.ListAlert
		deployments       set.FrozenStringSet
		expectedDeletions []string
	}{
		{
			name: "no deployments - remove all old alerts",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 1*time.Hour, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 1*time.Hour, fixtureconsts.Deployment2, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
			},
			deployments:       set.NewFrozenStringSet(),
			expectedDeletions: []string{fixtureconsts.Alert1, fixtureconsts.Alert2},
		},
		{
			name: "no deployments - remove no new orphaned alerts",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 20*time.Minute, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 20*time.Minute, fixtureconsts.Deployment2, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert3, 20*time.Minute, fixtureconsts.Deployment3, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
			},
			deployments:       set.NewFrozenStringSet(),
			expectedDeletions: []string{},
		},
		{
			name: "all deployments - remove no alerts",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 1*time.Hour, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 1*time.Hour, fixtureconsts.Deployment2, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert3, 1*time.Hour, fixtureconsts.Deployment3, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment1, fixtureconsts.Deployment2, fixtureconsts.Deployment3),
			expectedDeletions: []string{},
		},
		{
			name: "some deployments - remove some alerts",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 1*time.Hour, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 20*time.Minute, fixtureconsts.Deployment2, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert3, 1*time.Hour, fixtureconsts.Deployment3, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment3),
			expectedDeletions: []string{fixtureconsts.Alert1},
		},
		{
			name: "some deployments - remove some alerts due to stages",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 1*time.Hour, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 1*time.Hour, fixtureconsts.Deployment2, storage.LifecycleStage_BUILD, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert3, 1*time.Hour, fixtureconsts.Deployment3, storage.LifecycleStage_RUNTIME, storage.ViolationState_ACTIVE),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment3),
			expectedDeletions: []string{fixtureconsts.Alert1},
		},
		{
			name: "some deployments - remove some alerts due to state",
			initialAlerts: []*storage.ListAlert{
				newListAlertWithDeployment(fixtureconsts.Alert1, 1*time.Hour, fixtureconsts.Deployment1, storage.LifecycleStage_DEPLOY, storage.ViolationState_ACTIVE),
				newListAlertWithDeployment(fixtureconsts.Alert2, 1*time.Hour, fixtureconsts.Deployment2, storage.LifecycleStage_DEPLOY, storage.ViolationState_RESOLVED),
			},
			deployments:       set.NewFrozenStringSet(fixtureconsts.Deployment3),
			expectedDeletions: []string{fixtureconsts.Alert1},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			alerts := alertDatastoreMocks.NewMockDataStore(ctrl)
			db := pgtest.ForT(t)
			gci := &garbageCollectorImpl{
				postgres: db.DB,
				alerts:   alerts,
			}

			actualAlertsDS := alertDatastore.GetTestPostgresDataStore(t, db.DB)

			deploymentDS, err := deploymentDatastore.GetTestPostgresDataStore(t, db.DB)
			assert.NoError(t, err)

			for depID := range c.deployments.All() {
				assert.NoError(t, deploymentDS.UpsertDeployment(pruningCtx, &storage.Deployment{Id: depID}))
			}
			for _, la := range c.initialAlerts {
				assert.NoError(t, actualAlertsDS.UpsertAlert(pruningCtx, &storage.Alert{
					Id:             la.GetId(),
					LifecycleStage: la.GetLifecycleStage(),
					Entity: &storage.Alert_Deployment_{
						Deployment: &storage.Alert_Deployment{
							Id: la.GetDeployment().GetId(),
						},
					},
					Time:  la.GetTime(),
					State: la.GetState(),
				}))
			}
			alerts.EXPECT().MarkAlertsResolvedBatch(pruningCtx, c.expectedDeletions)
			gci.markOrphanedAlertsAsResolved()
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedNetworkFlows() {
	now := time.Now()
	twentyMinutesAgo := now.Add(-20 * time.Minute)
	anHourAgo := now.Add(-1 * time.Hour)
	cases := []struct {
		name             string
		flows            []*storage.NetworkFlow
		deployments      set.FrozenStringSet
		expectedDeletion bool
	}{
		{
			name: "no deployments - remove all flows",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment1,
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment2,
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(),
			expectedDeletion: true,
		},
		{
			name: "no deployments - but no flows with deployments",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_INTERNET,
							Id:   "i1",
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_INTERNET,
							Id:   "i2",
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(),
			expectedDeletion: false,
		},
		{
			name: "no deployments - but flows too recent",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(twentyMinutesAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment1,
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment2,
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(),
			expectedDeletion: false,
		},
		{
			name: "some deployments with matching flows",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment1,
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment2,
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(fixtureconsts.Deployment1, fixtureconsts.Deployment2),
			expectedDeletion: false,
		},
		{
			name: "some deployments with matching src",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment1,
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment2,
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(fixtureconsts.Deployment1),
			expectedDeletion: true,
		},
		{
			name: "some deployments with matching dst",
			flows: []*storage.NetworkFlow{
				{
					LastSeenTimestamp: protoconv.ConvertTimeToTimestampOrNil(anHourAgo),
					Props: &storage.NetworkFlowProperties{
						SrcEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment1,
						},
						DstEntity: &storage.NetworkEntityInfo{
							Type: storage.NetworkEntityInfo_DEPLOYMENT,
							Id:   fixtureconsts.Deployment2,
						},
					},
				},
			},
			deployments:      set.NewFrozenStringSet(fixtureconsts.Deployment2),
			expectedDeletion: true,
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			clusterFlows := networkFlowDatastoreMocks.NewMockClusterDataStore(ctrl)
			flows := networkFlowDatastoreMocks.NewMockFlowDataStore(ctrl)

			clusterFlows.EXPECT().GetFlowStore(pruningCtx, fixtureconsts.Cluster1).Return(flows, nil)

			flows.EXPECT().RemoveStaleFlows(pruningCtx).Return(nil)
			flows.EXPECT().RemoveOrphanedFlows(pruningCtx, gomock.Any()).Return(nil)

			gci := &garbageCollectorImpl{
				networkflows: clusterFlows,
			}
			gci.removeOrphanedNetworkFlows(set.NewFrozenStringSet(fixtureconsts.Cluster1))
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedImageRisks() {
	id1, _ := riskDatastore.GetID("img1", storage.RiskSubjectType_IMAGE)
	id2, _ := riskDatastore.GetID("img2", storage.RiskSubjectType_IMAGE)
	id3, _ := riskDatastore.GetID("img3", storage.RiskSubjectType_IMAGE)
	id4, _ := riskDatastore.GetID("img4", storage.RiskSubjectType_IMAGE)

	cases := []struct {
		name              string
		risks             []search.Result
		images            []search.Result
		expectedDeletions []string
	}{
		{
			name: "no images - remove all risk",
			risks: []search.Result{
				{ID: id1},
				{ID: id2},
			},
			images:            []search.Result{},
			expectedDeletions: []string{"img1", "img2"},
		},
		{
			name: "all images - remove no orphaned risk",
			risks: []search.Result{
				{ID: id1},
				{ID: id2},
				{ID: id3},
			},
			images: []search.Result{
				{ID: "img1"},
				{ID: "img2"},
				{ID: "img3"},
			},
			expectedDeletions: []string{},
		},
		{
			name: "some images - remove some risk",
			risks: []search.Result{
				{ID: id1},
				{ID: id2},
				{ID: id3},
				{ID: id4},
			},
			images: []search.Result{
				{ID: "img1"},
			},
			expectedDeletions: []string{"img2", "img3", "img4"},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			images := imageDatastoreMocks.NewMockDataStore(ctrl)
			imagesV2 := imageV2DatastoreMocks.NewMockDataStore(ctrl)
			risks := riskDatastoreMocks.NewMockDataStore(ctrl)
			gci := &garbageCollectorImpl{
				images:   images,
				imagesV2: imagesV2,
				risks:    risks,
			}

			risks.EXPECT().Search(gomock.Any(), gomock.Any()).Return(c.risks, nil)
			if features.FlattenImageData.Enabled() {
				imagesV2.EXPECT().Search(gomock.Any(), gomock.Any()).Return(c.images, nil)
			} else {
				images.EXPECT().Search(gomock.Any(), gomock.Any()).Return(c.images, nil)
			}
			for _, id := range c.expectedDeletions {
				risks.EXPECT().RemoveRisk(gomock.Any(), id, storage.RiskSubjectType_IMAGE).Return(nil)
			}

			gci.removeOrphanedImageRisks()
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedNodeRisks() {
	nodeID1, _ := riskDatastore.GetID("node1", storage.RiskSubjectType_NODE)
	nodeID2, _ := riskDatastore.GetID("node2", storage.RiskSubjectType_NODE)
	nodeID3, _ := riskDatastore.GetID("node3", storage.RiskSubjectType_NODE)
	nodeID4, _ := riskDatastore.GetID("node4", storage.RiskSubjectType_NODE)

	cases := []struct {
		name              string
		risks             []search.Result
		nodes             []search.Result
		expectedDeletions []string
	}{
		{
			name: "no nodes - remove all risk",
			risks: []search.Result{
				{ID: nodeID1},
				{ID: nodeID2},
			},
			nodes:             []search.Result{},
			expectedDeletions: []string{"node1", "node2"},
		},
		{
			name: "all nodes - remove no orphaned risk",
			risks: []search.Result{
				{ID: nodeID1},
				{ID: nodeID2},
				{ID: nodeID3},
			},
			nodes: []search.Result{
				{ID: "node1"},
				{ID: "node2"},
				{ID: "node3"},
			},
			expectedDeletions: []string{},
		},
		{
			name: "some nodes - remove some risk",
			risks: []search.Result{
				{ID: nodeID1},
				{ID: nodeID2},
				{ID: nodeID3},
				{ID: nodeID4},
			},
			nodes: []search.Result{
				{ID: "node1"},
			},
			expectedDeletions: []string{"node2", "node3", "node4"},
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			nodes := nodeDatastoreMocks.NewMockDataStore(ctrl)
			risks := riskDatastoreMocks.NewMockDataStore(ctrl)
			gci := &garbageCollectorImpl{
				nodes: nodes,
				risks: risks,
			}

			risks.EXPECT().Search(gomock.Any(), gomock.Any()).Return(c.risks, nil)
			nodes.EXPECT().Search(gomock.Any(), gomock.Any()).Return(c.nodes, nil)
			for _, id := range c.expectedDeletions {
				risks.EXPECT().RemoveRisk(gomock.Any(), id, storage.RiskSubjectType_NODE).Return(nil)
			}

			gci.removeOrphanedNodeRisks()
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedRBACObjects() {
	clusters := []string{uuid.NewV4().String(), uuid.NewV4().String(), uuid.NewV4().String()}
	cases := []struct {
		name                  string
		validClusters         []string
		serviceAccts          []*storage.ServiceAccount
		roles                 []*storage.K8SRole
		bindings              []*storage.K8SRoleBinding
		expectedSADeletions   set.FrozenStringSet
		expectedRoleDeletions set.FrozenStringSet
		expectedRBDeletions   set.FrozenStringSet
	}{
		{
			name:          "remove SAs that belong to deleted clusters",
			validClusters: clusters,
			serviceAccts: []*storage.ServiceAccount{
				{Id: fixtureconsts.ServiceAccount1, ClusterId: clusters[0]},
				{Id: fixtureconsts.ServiceAccount2, ClusterId: fixtureconsts.ClusterFake1},
				{Id: fixtureconsts.ServiceAccount3, ClusterId: clusters[1]},
				{Id: fixtureconsts.ServiceAccount4, ClusterId: fixtureconsts.ClusterFake2},
			},
			expectedSADeletions: set.NewFrozenStringSet(fixtureconsts.ServiceAccount2, fixtureconsts.ServiceAccount4),
		},
		{
			name:          "Removing when there is only one valid cluster",
			validClusters: clusters[:1],
			serviceAccts: []*storage.ServiceAccount{
				{Id: fixtureconsts.ServiceAccount1, ClusterId: clusters[0]},
				{Id: fixtureconsts.ServiceAccount2, ClusterId: fixtureconsts.ClusterFake1},
				{Id: fixtureconsts.ServiceAccount3, ClusterId: clusters[0]},
				{Id: fixtureconsts.ServiceAccount4, ClusterId: fixtureconsts.ClusterFake2},
			},
			expectedSADeletions: set.NewFrozenStringSet(fixtureconsts.ServiceAccount2, fixtureconsts.ServiceAccount4),
		},
		{
			name:          "Removing when there are no valid clusters",
			validClusters: []string{},
			serviceAccts: []*storage.ServiceAccount{
				{Id: fixtureconsts.ServiceAccount1, ClusterId: clusters[0]},
				{Id: fixtureconsts.ServiceAccount2, ClusterId: fixtureconsts.ClusterFake1},
				{Id: fixtureconsts.ServiceAccount3, ClusterId: clusters[0]},
				{Id: fixtureconsts.ServiceAccount4, ClusterId: fixtureconsts.ClusterFake2},
			},
			expectedSADeletions: set.NewFrozenStringSet(fixtureconsts.ServiceAccount1, fixtureconsts.ServiceAccount2, fixtureconsts.ServiceAccount3, fixtureconsts.ServiceAccount4),
		},
		{
			name:          "remove K8SRole that belong to deleted clusters",
			validClusters: clusters,
			roles: []*storage.K8SRole{
				{Id: fixtureconsts.Role1, ClusterId: clusters[0]},
				{Id: fixtureconsts.Role2, ClusterId: fixtureconsts.ClusterFake1},
				{Id: fixtureconsts.Role3, ClusterId: clusters[1]},
				{Id: fixtureconsts.Role4, ClusterId: fixtureconsts.ClusterFake2},
			},
			expectedRoleDeletions: set.NewFrozenStringSet(fixtureconsts.Role2, fixtureconsts.Role4),
		},
		{
			name:          "remove K8SRoleBinding that belong to deleted clusters",
			validClusters: clusters,
			bindings: []*storage.K8SRoleBinding{
				{Id: fixtureconsts.RoleBinding1, ClusterId: clusters[0]},
				{Id: fixtureconsts.RoleBinding2, ClusterId: fixtureconsts.ClusterFake1},
				{Id: fixtureconsts.RoleBinding3, ClusterId: clusters[1]},
				{Id: fixtureconsts.RoleBinding4, ClusterId: fixtureconsts.ClusterFake2},
			},
			expectedRBDeletions: set.NewFrozenStringSet(fixtureconsts.RoleBinding2, fixtureconsts.RoleBinding4),
		},
		{
			name:                  "Don't remove anything if all belong to valid cluster",
			validClusters:         clusters,
			serviceAccts:          []*storage.ServiceAccount{{Id: fixtureconsts.ServiceAccount1, ClusterId: clusters[0]}},
			roles:                 []*storage.K8SRole{{Id: fixtureconsts.Role1, ClusterId: clusters[0]}},
			bindings:              []*storage.K8SRoleBinding{{Id: fixtureconsts.RoleBinding1, ClusterId: clusters[0]}},
			expectedSADeletions:   set.NewFrozenStringSet(),
			expectedRoleDeletions: set.NewFrozenStringSet(),
			expectedRBDeletions:   set.NewFrozenStringSet(),
		},
		{
			name:                  "Remove all if they belong to a deleted cluster",
			validClusters:         clusters,
			serviceAccts:          []*storage.ServiceAccount{{Id: fixtureconsts.ServiceAccount1, ClusterId: fixtureconsts.ClusterFake1}},
			roles:                 []*storage.K8SRole{{Id: fixtureconsts.Role1, ClusterId: fixtureconsts.ClusterFake1}},
			bindings:              []*storage.K8SRoleBinding{{Id: fixtureconsts.RoleBinding1, ClusterId: fixtureconsts.ClusterFake1}},
			expectedSADeletions:   set.NewFrozenStringSet(fixtureconsts.ServiceAccount1),
			expectedRoleDeletions: set.NewFrozenStringSet(fixtureconsts.Role1),
			expectedRBDeletions:   set.NewFrozenStringSet(fixtureconsts.RoleBinding1),
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			serviceAccounts := serviceAccountDataStore.GetTestPostgresDataStore(t, s.pool)
			k8sRoles := k8sRoleDataStore.GetTestPostgresDataStore(t, s.pool)
			k8sRoleBindings := k8sRoleBindingDataStore.GetTestPostgresDataStore(t, s.pool)

			for _, sa := range c.serviceAccts {
				assert.NoError(t, serviceAccounts.UpsertServiceAccount(pruningCtx, sa))
			}

			for _, r := range c.roles {
				assert.NoError(t, k8sRoles.UpsertRole(pruningCtx, r))
			}

			for _, b := range c.bindings {
				assert.NoError(t, k8sRoleBindings.UpsertRoleBinding(pruningCtx, b))
			}

			gc := &garbageCollectorImpl{
				serviceAccts:    serviceAccounts,
				k8sRoles:        k8sRoles,
				k8sRoleBindings: k8sRoleBindings,
			}

			q := clusterIDsToNegationQuery(set.NewFrozenStringSet(c.validClusters...))
			gc.removeOrphanedServiceAccounts(q)
			gc.removeOrphanedK8SRoles(q)
			gc.removeOrphanedK8SRoleBindings(q)

			for _, sa := range c.serviceAccts {
				_, ok, err := serviceAccounts.GetServiceAccount(pruningCtx, sa.GetId())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedSADeletions.Contains(sa.GetId()), ok) // should _not_ be found if it was expected to be deleted
			}

			for _, r := range c.roles {
				_, ok, err := k8sRoles.GetRole(pruningCtx, r.GetId())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedRoleDeletions.Contains(r.GetId()), ok) // should _not_ be found if it was expected to be deleted
			}

			for _, rb := range c.bindings {
				_, ok, err := k8sRoleBindings.GetRoleBinding(pruningCtx, rb.GetId())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedRBDeletions.Contains(rb.GetId()), ok) // should _not_ be found if it was expected to be deleted
			}
		})
	}
}

func (s *PruningTestSuite) TestRemoveLogImbues() {
	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	sixDaysAgo := now.Add(-24 * 6 * time.Hour)
	sevenDaysAgo := now.Add(-24 * 7 * time.Hour)
	eightDaysAgo := now.Add(-24 * 8 * time.Hour)
	cases := []struct {
		name                 string
		logImbues            []*storage.LogImbue
		recentlyRun          bool
		expectedLogDeletions set.FrozenStringSet
	}{
		{
			name:        "remove Log Imbues that are old",
			recentlyRun: false,
			logImbues: []*storage.LogImbue{
				{Id: "log-1", Timestamp: protoconv.ConvertTimeToTimestampOrNil(now)},
				{Id: "log-2", Timestamp: protoconv.ConvertTimeToTimestampOrNil(yesterday)},
				{Id: "log-3", Timestamp: protoconv.ConvertTimeToTimestampOrNil(sixDaysAgo)},
				{Id: "log-4", Timestamp: protoconv.ConvertTimeToTimestampOrNil(sevenDaysAgo)},
				{Id: "log-5", Timestamp: protoconv.ConvertTimeToTimestampOrNil(eightDaysAgo)},
			},
			expectedLogDeletions: set.NewFrozenStringSet("log-4", "log-5"),
		},
		{
			name:        "recently run, nothing pruned",
			recentlyRun: true,
			logImbues: []*storage.LogImbue{
				{Id: "log-1", Timestamp: protoconv.ConvertTimeToTimestampOrNil(now)},
				{Id: "log-2", Timestamp: protoconv.ConvertTimeToTimestampOrNil(yesterday)},
				{Id: "log-3", Timestamp: protoconv.ConvertTimeToTimestampOrNil(sixDaysAgo)},
				{Id: "log-4", Timestamp: protoconv.ConvertTimeToTimestampOrNil(sevenDaysAgo)},
				{Id: "log-5", Timestamp: protoconv.ConvertTimeToTimestampOrNil(eightDaysAgo)},
			},
			expectedLogDeletions: set.NewFrozenStringSet(),
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			logImbueStore := logimbueDataStore.GetTestPostgresDataStore(t, s.pool)

			for _, li := range c.logImbues {
				assert.NoError(t, logImbueStore.Upsert(pruningCtx, li))
			}

			gc := &garbageCollectorImpl{
				logimbueStore: logImbueStore,
				postgres:      s.pool,
			}

			if c.recentlyRun {
				lastLogImbuePruneTime = time.Now()
			} else {
				lastLogImbuePruneTime = time.Now().Add(-24 * time.Hour)
			}

			gc.pruneLogImbues()

			err := logImbueStore.Walk(pruningCtx, func(li *storage.LogImbue) error {
				assert.False(t, c.expectedLogDeletions.Contains(li.GetId()))
				return nil
			})
			assert.NoError(t, err)
		})
	}
}

func (s *PruningTestSuite) TestRemoveOrphanedPods() {
	_, _, clusterDS := s.generateClusterDataStructures()

	clusterID1, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanPodCluster1", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	clusterID2, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanPodCluster2", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	pods := s.generatePodDataStructures()

	// Add some pods to Cluster 1
	cluster1PodCount := 20
	cluster2PodCount := 15

	s.addSomePods(pods, clusterID1, cluster1PodCount)
	s.addSomePods(pods, clusterID2, cluster2PodCount)

	gci := &garbageCollectorImpl{
		pods:     pods,
		postgres: s.pool,
	}

	podCount, err := pods.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	// Shouldn't remove any
	gci.removeOrphanedPods()
	updatedCount, err := pods.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(updatedCount, podCount)

	// Now delete cluster 2
	err = clusterDS.RemoveCluster(s.ctx, clusterID2, nil)
	s.Nil(err)

	gci.removeOrphanedPods()
	updatedCount, err = pods.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(updatedCount, podCount-cluster2PodCount)
}

func (s *PruningTestSuite) TestRemoveOrphanedDeployments() {
	ctrl := gomock.NewController(s.T())

	mockRisk := riskDatastoreMocks.NewMockDataStore(ctrl)
	mockRisk.EXPECT().RemoveRisk(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	mockBaseline := processBaselineDatastoreMocks.NewMockDataStore(ctrl)
	mockBaseline.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	mockFilter := filterMocks.NewMockFilter(ctrl)
	mockFilter.EXPECT().Delete(gomock.Any()).AnyTimes()

	flowStore := networkFlowDatastoreMocks.NewMockFlowDataStore(ctrl)
	flowStore.EXPECT().RemoveFlowsForDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	flows := networkFlowDatastoreMocks.NewMockClusterDataStore(ctrl)
	flows.EXPECT().GetFlowStore(gomock.Any(), gomock.Any()).AnyTimes().Return(flowStore, nil)

	deployments, err := deploymentDatastore.New(s.pool, nil, nil, mockBaseline, flows, mockRisk, nil, mockFilter,
		ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(),
		platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(ctrl))
	s.Require().NoError(err)

	_, _, clusterDS := s.generateClusterDataStructures()
	liveClusterID, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanDeploymentCluster", MainImage: "docker.io/stackrox/rox:latest"})
	s.Require().NoError(err)

	// Deployment on a live (healthy) cluster - must survive the sweep.
	liveDeployment := newDeployment("id1")
	liveDeployment.Id = fixtureconsts.Deployment2
	liveDeployment.ClusterId = liveClusterID
	s.Require().NoError(deployments.UpsertDeployment(s.ctx, liveDeployment))

	// Clusters still in the DB but unhealthy/disconnected must keep their deployments -
	// the sweep keys on the cluster row existing, not on health.
	unhealthyClusters := []struct {
		name         string
		deploymentID string
		status       storage.ClusterHealthStatus_HealthStatusLabel
	}{
		{"testUnhealthyDeploymentCluster", fixtureconsts.Deployment3, storage.ClusterHealthStatus_UNHEALTHY},
		{"testDisconnectedDeploymentCluster", fixtureconsts.Deployment4, storage.ClusterHealthStatus_UNAVAILABLE},
	}
	var unhealthyDeployments []*storage.Deployment
	for _, c := range unhealthyClusters {
		clusterID, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: c.name, MainImage: "docker.io/stackrox/rox:latest"})
		s.Require().NoError(err)
		s.Require().NoError(clusterDS.UpdateClusterHealth(s.ctx, clusterID,
			&storage.ClusterHealthStatus{SensorHealthStatus: c.status}))

		dep := newDeployment("img")
		dep.Id = c.deploymentID
		dep.ClusterId = clusterID
		s.Require().NoError(deployments.UpsertDeployment(s.ctx, dep))
		unhealthyDeployments = append(unhealthyDeployments, dep)
	}

	// Deployment whose clusterid has no cluster row - orphaned.
	orphanedDeployment := newDeployment("id2")
	orphanedDeployment.ClusterId = fixtureconsts.Cluster1
	s.Require().NoError(deployments.UpsertDeployment(s.ctx, orphanedDeployment))

	gci := &garbageCollectorImpl{
		deployments: deployments,
		postgres:    s.pool,
	}

	gci.removeOrphanedDeployments()

	_, exists, err := deployments.GetDeployment(s.ctx, orphanedDeployment.GetId())
	s.Require().NoError(err)
	s.False(exists, "orphaned deployment should be pruned")

	_, exists, err = deployments.GetDeployment(s.ctx, liveDeployment.GetId())
	s.Require().NoError(err)
	s.True(exists, "deployment of a live cluster must not be pruned")

	for _, dep := range unhealthyDeployments {
		_, exists, err = deployments.GetDeployment(s.ctx, dep.GetId())
		s.Require().NoError(err)
		s.True(exists, "deployment of a cluster still in the DB must not be pruned")
	}

	// Cascaded deletion of deployments_containers rows is what makes the referenced
	// image prunable - assert none remain.
	var containerCount int
	err = s.pool.QueryRow(s.ctx, "SELECT count(*) FROM deployments_containers WHERE deployments_id = $1", orphanedDeployment.GetId()).Scan(&containerCount)
	s.Require().NoError(err)
	s.Zero(containerCount)
}

func (s *PruningTestSuite) TestRemoveOrphanedNodes() {
	_, _, clusterDS := s.generateClusterDataStructures()

	clusterID1, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanNodeCluster1", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	clusterID2, err := clusterDS.AddCluster(s.ctx, &storage.Cluster{Name: "testOrphanNodeCluster2", MainImage: "docker.io/stackrox/rox:latest"})
	s.Nil(err)

	nodeDS := s.generateNodeDataStructures()

	// Add some nodes to Cluster 1
	cluster1NodeCount := 20
	cluster2NodeCount := 15

	s.addNodes(nodeDS, clusterID1, cluster1NodeCount)
	s.addNodes(nodeDS, clusterID2, cluster2NodeCount)

	gci := &garbageCollectorImpl{
		nodes:    nodeDS,
		postgres: s.pool,
	}

	nodeCount, err := nodeDS.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	// Shouldn't remove any
	gci.removeOrphanedNodes()
	updatedCount, err := nodeDS.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(updatedCount, nodeCount)

	// Now delete cluster 2
	err = clusterDS.RemoveCluster(s.ctx, clusterID2, nil)
	s.Nil(err)

	gci.removeOrphanedNodes()
	updatedCount, err = nodeDS.Count(s.ctx, search.EmptyQuery())
	s.Nil(err)
	s.Equal(updatedCount, nodeCount-cluster2NodeCount)
}

func (s *PruningTestSuite) TestPruneOrphanedNodeCVEs() {
	s.T().Setenv(env.OrphanedCVEsKeepAlive.EnvVar(), "true")
	if !env.OrphanedCVEsKeepAlive.BooleanSetting() {
		s.T().Skip("Skip tests when ROX_ORPHANED_CVES_KEEP_ALIVE disabled")
		s.T().SkipNow()
	}
	s.T().Setenv(env.OrphanedCVEsRetentionDurationDays.EnvVar(), "2")

	nodeCVEDatastore, err := nodeCVEDS.GetTestPostgresDataStore(s.T(), s.pool)
	s.Require().NoError(err)

	cases := []struct {
		desc                string
		nodeCVEs            []*storage.NodeCVE
		remainingNodeCVEIDs []string
	}{
		{
			desc: "No orphaned node CVEs to prune",
			nodeCVEs: []*storage.NodeCVE{
				{Id: "CVE-1#os1", Orphaned: false},
				{Id: "CVE-2#os1", Orphaned: true, OrphanedTime: daysAgo(1)},
				{Id: "CVE-1#os2", Orphaned: true, OrphanedTime: hoursAgo(5)},
			},
			remainingNodeCVEIDs: []string{"CVE-1#os1", "CVE-2#os1", "CVE-1#os2"},
		},
		{
			desc: "Successful pruning",
			nodeCVEs: []*storage.NodeCVE{
				{Id: "CVE-1#os1", Orphaned: false},
				{Id: "CVE-2#os1", Orphaned: true, OrphanedTime: daysAgo(1)},
				{Id: "CVE-1#os2", Orphaned: true, OrphanedTime: daysAgo(3)},
				{Id: "CVE-2#os2", Orphaned: true, OrphanedTime: daysAgo(5)},
				{Id: "CVE-3#os1", Orphaned: true, OrphanedTime: hoursAgo(12)},
			},
			remainingNodeCVEIDs: []string{"CVE-1#os1", "CVE-2#os1", "CVE-3#os1"},
		},
	}

	for _, tc := range cases {
		s.T().Run(tc.desc, func(t *testing.T) {
			assert.NoError(t, nodeCVEDatastore.UpsertMany(s.ctx, tc.nodeCVEs))
			defer func() {
				_, err := s.pool.Exec(s.ctx, "TRUNCATE node_cves CASCADE")
				assert.NoError(t, err)
			}()

			gc := &garbageCollectorImpl{
				nodeCVEStore: nodeCVEDatastore,
			}
			gc.pruneOrphanedNodeCVEs()

			results, err := nodeCVEDatastore.Search(s.ctx, search.EmptyQuery())
			assert.NoError(t, err)
			ids := make([]string, 0, len(results))
			for _, res := range results {
				ids = append(ids, res.ID)
			}

			assert.ElementsMatch(t, tc.remainingNodeCVEIDs, ids)
		})
	}
}

func (s *PruningTestSuite) TestRemoveExpiredDynamicRBACObjects() {
	EnableDynamicRBACPruning()

	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)
	tomorrow := now.Add(24 * time.Hour)
	twoDaysAgo := now.Add(-48 * time.Hour)

	// Create classic (non-expiring) access scope and permission set for roles to reference.
	classicPS := &storage.PermissionSet{
		Id:               uuid.NewV4().String(),
		Name:             "classic-ps",
		ResourceToAccess: map[string]storage.Access{"Cluster": storage.Access_READ_ACCESS},
		Traits:           nil,
	}
	classicAS := &storage.SimpleAccessScope{
		Id:     uuid.NewV4().String(),
		Name:   "classic-as",
		Rules:  &storage.SimpleAccessScope_Rules{},
		Traits: nil,
	}

	// Pre-generate UUIDs for test cases where we need to reference them in expected deletions.
	ps1ID := uuid.NewV4().String()
	ps2ID := uuid.NewV4().String()
	ps3ID := uuid.NewV4().String()
	as1ID := uuid.NewV4().String()
	as2ID := uuid.NewV4().String()
	as3ID := uuid.NewV4().String()
	psExpiredID := uuid.NewV4().String()
	psNoExpiryID := uuid.NewV4().String()
	asExpiredID := uuid.NewV4().String()
	asActiveID := uuid.NewV4().String()

	cases := []struct {
		name                  string
		roles                 []*storage.Role
		permissionSets        []*storage.PermissionSet
		accessScopes          []*storage.SimpleAccessScope
		expectedRoleDeletions set.FrozenStringSet
		expectedPSDeletions   set.FrozenStringSet
		expectedASDeletions   set.FrozenStringSet
	}{
		{
			name: "remove expired roles only",
			roles: []*storage.Role{
				{
					Name:            "role-1",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(yesterday),
					},
				},
				{
					Name:            "role-2",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
				{
					Name:            "role-3",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits:          &storage.Traits{},
				},
			},
			expectedRoleDeletions: set.NewFrozenStringSet("role-1"),
			expectedPSDeletions:   set.NewFrozenStringSet(),
			expectedASDeletions:   set.NewFrozenStringSet(),
		},
		{
			name: "remove expired permission sets only",
			permissionSets: []*storage.PermissionSet{
				{
					Id:   ps1ID,
					Name: "ps-1",
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(twoDaysAgo),
					},
				},
				{
					Id:   ps2ID,
					Name: "ps-2",
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
				{
					Id:     ps3ID,
					Name:   "ps-3",
					Traits: &storage.Traits{},
				},
			},
			expectedRoleDeletions: set.NewFrozenStringSet(),
			expectedPSDeletions:   set.NewFrozenStringSet(ps1ID),
			expectedASDeletions:   set.NewFrozenStringSet(),
		},
		{
			name: "remove expired access scopes only",
			accessScopes: []*storage.SimpleAccessScope{
				{
					Id:    as1ID,
					Name:  "as-1",
					Rules: &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(yesterday),
					},
				},
				{
					Id:    as2ID,
					Name:  "as-2",
					Rules: &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
				{
					Id:     as3ID,
					Name:   "as-3",
					Rules:  &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{},
				},
			},
			expectedRoleDeletions: set.NewFrozenStringSet(),
			expectedPSDeletions:   set.NewFrozenStringSet(),
			expectedASDeletions:   set.NewFrozenStringSet(as1ID),
		},
		{
			name: "remove expired objects of all types",
			roles: []*storage.Role{
				{
					Name:            "role-expired",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(yesterday),
					},
				},
				{
					Name:            "role-active",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
			},
			permissionSets: []*storage.PermissionSet{
				{
					Id:   psExpiredID,
					Name: "ps-expired",
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(twoDaysAgo),
					},
				},
				{
					Id:     psNoExpiryID,
					Name:   "ps-no-expiry",
					Traits: &storage.Traits{},
				},
			},
			accessScopes: []*storage.SimpleAccessScope{
				{
					Id:    asExpiredID,
					Name:  "as-expired",
					Rules: &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(yesterday),
					},
				},
				{
					Id:    asActiveID,
					Name:  "as-active",
					Rules: &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
			},
			expectedRoleDeletions: set.NewFrozenStringSet("role-expired"),
			expectedPSDeletions:   set.NewFrozenStringSet(psExpiredID),
			expectedASDeletions:   set.NewFrozenStringSet(asExpiredID),
		},
		{
			name: "nothing to remove when all unexpired",
			roles: []*storage.Role{
				{
					Name:            "role-1",
					PermissionSetId: classicPS.GetId(),
					AccessScopeId:   classicAS.GetId(),
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
			},
			permissionSets: []*storage.PermissionSet{
				{
					Id:     uuid.NewV4().String(),
					Name:   "ps-1",
					Traits: &storage.Traits{},
				},
			},
			accessScopes: []*storage.SimpleAccessScope{
				{
					Id:    uuid.NewV4().String(),
					Name:  "as-1",
					Rules: &storage.SimpleAccessScope_Rules{},
					Traits: &storage.Traits{
						ExpiresAt: timestamppb.New(tomorrow),
					},
				},
			},
			expectedRoleDeletions: set.NewFrozenStringSet(),
			expectedPSDeletions:   set.NewFrozenStringSet(),
			expectedASDeletions:   set.NewFrozenStringSet(),
		},
		{
			name:                  "nothing to remove when no objects exist",
			expectedRoleDeletions: set.NewFrozenStringSet(),
			expectedPSDeletions:   set.NewFrozenStringSet(),
			expectedASDeletions:   set.NewFrozenStringSet(),
		},
	}

	for _, c := range cases {
		s.T().Run(c.name, func(t *testing.T) {
			roleStore := roleDataStore.GetTestPostgresDataStore(t, s.pool)

			// Add classic permission set and access scope for roles to reference.
			assert.NoError(t, roleStore.AddPermissionSet(pruningCtx, classicPS))
			assert.NoError(t, roleStore.AddAccessScope(pruningCtx, classicAS))
			t.Cleanup(func() {
				_ = roleStore.RemovePermissionSet(pruningCtx, classicPS.GetId())
				_ = roleStore.RemoveAccessScope(pruningCtx, classicAS.GetId())
			})

			for _, role := range c.roles {
				assert.NoError(t, roleStore.AddRole(pruningCtx, role))
				t.Cleanup(func() {
					_ = roleStore.RemoveRole(pruningCtx, role.GetName())
				})
			}

			for _, ps := range c.permissionSets {
				assert.NoError(t, roleStore.AddPermissionSet(pruningCtx, ps))
				t.Cleanup(func() {
					_ = roleStore.RemovePermissionSet(pruningCtx, ps.GetId())
				})
			}

			for _, as := range c.accessScopes {
				assert.NoError(t, roleStore.AddAccessScope(pruningCtx, as))
				t.Cleanup(func() {
					_ = roleStore.RemoveAccessScope(pruningCtx, as.GetId())
				})
			}

			gc := &garbageCollectorImpl{
				roleStore: roleStore,
			}

			gc.removeExpiredDynamicRBACObjects()

			for _, role := range c.roles {
				_, ok, err := roleStore.GetRole(pruningCtx, role.GetName())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedRoleDeletions.Contains(role.GetName()), ok)
			}

			for _, ps := range c.permissionSets {
				_, ok, err := roleStore.GetPermissionSet(pruningCtx, ps.GetId())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedPSDeletions.Contains(ps.GetId()), ok)
			}

			for _, as := range c.accessScopes {
				_, ok, err := roleStore.GetAccessScope(pruningCtx, as.GetId())
				assert.NoError(t, err)
				assert.Equal(t, !c.expectedASDeletions.Contains(as.GetId()), ok)
			}
		})
	}
}

func (s *PruningTestSuite) TestRemoveExpiredDynamicRBACObjects_WhenDisabled() {
	disableDynamicRBACPruningForTest(s.T())

	now := time.Now()
	yesterday := now.Add(-24 * time.Hour)

	// Create classic (non-expiring) access scope and permission set for roles to reference.
	classicPS := &storage.PermissionSet{
		Id:               uuid.NewV4().String(),
		Name:             "classic-ps-disabled",
		ResourceToAccess: map[string]storage.Access{"Cluster": storage.Access_READ_ACCESS},
		Traits:           nil,
	}
	classicAS := &storage.SimpleAccessScope{
		Id:     uuid.NewV4().String(),
		Name:   "classic-as-disabled",
		Rules:  &storage.SimpleAccessScope_Rules{},
		Traits: nil,
	}

	roleStore := roleDataStore.GetTestPostgresDataStore(s.T(), s.pool)

	// Add classic permission set and access scope for roles to reference.
	s.Require().NoError(roleStore.AddPermissionSet(pruningCtx, classicPS))
	s.Require().NoError(roleStore.AddAccessScope(pruningCtx, classicAS))
	s.T().Cleanup(func() {
		_ = roleStore.RemovePermissionSet(pruningCtx, classicPS.GetId())
		_ = roleStore.RemoveAccessScope(pruningCtx, classicAS.GetId())
	})

	// Create expired RBAC objects.
	expiredRole := &storage.Role{
		Name:            "expired-role-disabled",
		PermissionSetId: classicPS.GetId(),
		AccessScopeId:   classicAS.GetId(),
		Traits: &storage.Traits{
			ExpiresAt: timestamppb.New(yesterday),
		},
	}
	expiredPS := &storage.PermissionSet{
		Id:   uuid.NewV4().String(),
		Name: "expired-ps-disabled",
		Traits: &storage.Traits{
			ExpiresAt: timestamppb.New(yesterday),
		},
	}
	expiredAS := &storage.SimpleAccessScope{
		Id:    uuid.NewV4().String(),
		Name:  "expired-as-disabled",
		Rules: &storage.SimpleAccessScope_Rules{},
		Traits: &storage.Traits{
			ExpiresAt: timestamppb.New(yesterday),
		},
	}

	s.Require().NoError(roleStore.AddRole(pruningCtx, expiredRole))
	s.Require().NoError(roleStore.AddPermissionSet(pruningCtx, expiredPS))
	s.Require().NoError(roleStore.AddAccessScope(pruningCtx, expiredAS))
	s.T().Cleanup(func() {
		_ = roleStore.RemoveRole(pruningCtx, expiredRole.GetName())
		_ = roleStore.RemovePermissionSet(pruningCtx, expiredPS.GetId())
		_ = roleStore.RemoveAccessScope(pruningCtx, expiredAS.GetId())
	})

	gc := &garbageCollectorImpl{
		roleStore: roleStore,
	}

	// Call pruning - it should be a no-op since pruning is disabled.
	gc.removeExpiredDynamicRBACObjects()

	// Verify that none of the expired objects were deleted.
	_, ok, err := roleStore.GetRole(pruningCtx, expiredRole.GetName())
	s.NoError(err)
	s.True(ok, "expired role should still exist when pruning is disabled")

	_, ok, err = roleStore.GetPermissionSet(pruningCtx, expiredPS.GetId())
	s.NoError(err)
	s.True(ok, "expired permission set should still exist when pruning is disabled")

	_, ok, err = roleStore.GetAccessScope(pruningCtx, expiredAS.GetId())
	s.NoError(err)
	s.True(ok, "expired access scope should still exist when pruning is disabled")
}

func (s *PruningTestSuite) addSomePods(podDS podDatastore.DataStore, clusterID string, numberPods int) {
	for range numberPods {
		pod := &storage.Pod{
			Id:        uuid.NewV4().String(),
			ClusterId: clusterID,
		}
		err := podDS.UpsertPod(s.ctx, pod)
		s.Nil(err)
	}
}

func (s *PruningTestSuite) addNodes(nodeDS testNodeDatastore.DataStore, clusterID string, numberOfNodes int) {
	for range numberOfNodes {
		pod := &storage.Node{
			Id:        uuid.NewV4().String(),
			ClusterId: clusterID,
		}
		err := nodeDS.UpsertNode(s.ctx, pod)
		s.Nil(err)
	}
}

func getAllAlerts() *v1.Query {
	return search.NewQueryBuilder().AddStrings(
		search.ViolationState,
		storage.ViolationState_ACTIVE.String(),
		storage.ViolationState_RESOLVED.String(),
		storage.ViolationState_ATTEMPTED.String(),
	).ProtoQuery()
}

func resourceWithAccess(access storage.Access, resource permissions.ResourceMetadata) permissions.ResourceWithAccess {
	return permissions.ResourceWithAccess{
		Access:   access,
		Resource: resource,
	}
}

func (s *PruningTestSuite) generateImageV1PruningDataStructures() (imageDatastore.DataStore, imageV2Datastore.DataStore, deploymentDatastore.DataStore, watchedImageDatastore.DataStore) {
	ctrl := gomock.NewController(s.T())

	mockRiskDatastore := riskDatastoreMocks.NewMockDataStore(ctrl)
	mockRiskDatastore.EXPECT().RemoveRisk(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	mockFilter := filterMocks.NewMockFilter(ctrl)
	mockFilter.EXPECT().UpdateByPod(gomock.Any()).AnyTimes()
	mockFilter.EXPECT().DeleteByPod(gomock.Any()).AnyTimes()
	mockFilter.EXPECT().Delete(gomock.Any()).AnyTimes()

	mockBaselineDataStore := processBaselineDatastoreMocks.NewMockDataStore(ctrl)
	mockBaselineDataStore.EXPECT().RemoveProcessBaselinesByDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	mockNetworkFlows := networkFlowDatastoreMocks.NewMockClusterDataStore(ctrl)
	mockFlowStore := networkFlowDatastoreMocks.NewMockFlowDataStore(ctrl)
	mockNetworkFlows.EXPECT().GetFlowStore(gomock.Any(), gomock.Any()).AnyTimes().Return(mockFlowStore, nil)
	mockFlowStore.EXPECT().RemoveFlowsForDeployment(gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	images := imageDatastore.NewWithPostgres(
		imagePostgresV2.New(s.pool, true, concurrency.NewKeyFence()),
		mockRiskDatastore,
		ranking.ImageRanker(),
		ranking.ComponentRanker(),
	)
	imagesV2 := imageV2Datastore.NewWithPostgres(
		imageV2Postgres.New(s.pool, true, concurrency.NewKeyFence()),
		mockRiskDatastore,
		ranking.ImageRanker(),
		ranking.ComponentRanker(),
	)
	deployments, err := deploymentDatastore.New(s.pool, nil, nil, mockBaselineDataStore, mockNetworkFlows, mockRiskDatastore, nil, mockFilter,
		ranking.NewRanker(), ranking.NewRanker(), ranking.NewRanker(),
		platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(ctrl))
	s.Require().NoError(err)

	watchedImages := watchedImageDatastore.GetTestPostgresDataStore(s.T(), s.pool)

	return images, imagesV2, deployments, watchedImages
}

func newV1ImageWithCVEs(id string, cves int32) *storage.Image {
	digest := types.NewDigest(id).Digest()
	name := &storage.ImageName{FullName: "test/" + id + ":latest"}
	return &storage.Image{
		Id:            digest,
		LastUpdated:   protoconv.ConvertTimeToTimestamp(time.Now()),
		Name:          name,
		Names:         []*storage.ImageName{name},
		SetCves:       &storage.Image_Cves{Cves: cves},
		SetComponents: &storage.Image_Components{Components: cves},
	}
}

func (s *PruningTestSuite) TestPruneImageV1Batch() {
	if !features.FlattenImageData.Enabled() {
		s.T().Skip("V1 image pruning only runs when FlattenImageData is enabled")
	}
	if !env.PruneV1Images.BooleanSetting() {
		s.T().Skip("V1 image pruning is disabled")
	}

	ctx := sac.WithAllAccess(context.Background())
	images, imagesV2, depDS, watchedDS := s.generateImageV1PruningDataStructures()

	// Create V1 images covering all pruning scenarios.
	image1 := newV1ImageWithCVEs("img-no-cves", 0)
	image2 := newV1ImageWithCVEs("img-enriched", 5)
	image3 := newV1ImageWithCVEs("img-not-enriched", 3)
	image4 := newV1ImageWithCVEs("img-no-twin", 2)
	image5 := newV1ImageWithCVEs("img-missing-v2", 4)
	image6 := newV1ImageWithCVEs("img-watched-enriched", 6)
	image7 := newV1ImageWithCVEs("img-watched-not-enriched", 7)
	image8 := newV1ImageWithCVEs("img-watched-no-v2", 8)

	v1Images := []*storage.Image{image1, image2, image3, image4, image5, image6, image7, image8}
	for _, img := range v1Images {
		s.Require().NoError(images.UpsertImage(ctx, img))
	}

	// Create V2 images: one enriched, one not enriched.
	v2IDImg2 := utils.NewImageV2ID(image2.GetName(), image2.GetId())
	v2IDImg3 := utils.NewImageV2ID(image3.GetName(), image3.GetId())
	v2IDImg5 := utils.NewImageV2ID(image5.GetName(), image5.GetId())
	v2IDImg6 := utils.NewImageV2ID(image6.GetName(), image6.GetId())
	v2IDImg7 := utils.NewImageV2ID(image7.GetName(), image7.GetId())

	s.Require().NoError(imagesV2.UpsertImage(ctx, &storage.ImageV2{
		Id: v2IDImg2, Digest: image2.GetId(),
		Name:      image2.GetName(),
		ScanStats: &storage.ImageV2_ScanStats{CveCount: 5},
	}))
	s.Require().NoError(imagesV2.UpsertImage(ctx, &storage.ImageV2{
		Id: v2IDImg3, Digest: image3.GetId(),
		Name:      image3.GetName(),
		ScanStats: &storage.ImageV2_ScanStats{CveCount: 0},
	}))
	// Watched image6: V2 twin enriched.
	s.Require().NoError(imagesV2.UpsertImage(ctx, &storage.ImageV2{
		Id: v2IDImg6, Digest: image6.GetId(),
		Name:      image6.GetName(),
		ScanStats: &storage.ImageV2_ScanStats{CveCount: 6},
	}))
	// Watched image7: V2 twin not enriched.
	s.Require().NoError(imagesV2.UpsertImage(ctx, &storage.ImageV2{
		Id: v2IDImg7, Digest: image7.GetId(),
		Name:      image7.GetName(),
		ScanStats: &storage.ImageV2_ScanStats{CveCount: 0},
	}))

	// Watch image6, image7, and image8 (none are deployed).
	s.Require().NoError(watchedDS.UpsertWatchedImage(ctx, image6.GetName().GetFullName()))
	s.Require().NoError(watchedDS.UpsertWatchedImage(ctx, image7.GetName().GetFullName()))
	s.Require().NoError(watchedDS.UpsertWatchedImage(ctx, image8.GetName().GetFullName()))

	// Create deployment referencing image2 (enriched), image3 (not enriched), and image5 (missing from images_v2).
	dep := &storage.Deployment{
		Id: fixtureconsts.Deployment1,
		Containers: []*storage.Container{
			{Image: &storage.ContainerImage{Id: image2.GetId(), IdV2: v2IDImg2, Name: image2.GetName()}},
			{Image: &storage.ContainerImage{Id: image3.GetId(), IdV2: v2IDImg3, Name: image3.GetName()}},
			{Image: &storage.ContainerImage{Id: image5.GetId(), IdV2: v2IDImg5, Name: image5.GetName()}},
		},
	}
	s.Require().NoError(depDS.UpsertDeployment(ctx, dep))

	gc := &garbageCollectorImpl{
		images:        images,
		imagesV2:      imagesV2,
		deployments:   depDS,
		watchedImages: watchedDS,
		postgres:      s.pool,
	}

	lastPrunedV1ImageID = ""
	gc.pruneImageV1Batch()

	remaining, err := images.SearchListImages(ctx, search.EmptyQuery())
	s.Require().NoError(err)

	var remainingIDs []string
	for _, img := range remaining {
		remainingIDs = append(remainingIDs, img.GetId())
	}

	// image1 (0 CVEs): deleted
	// image2 (deployed, V2 twin enriched): deleted
	// image3 (deployed, V2 twin not enriched): kept
	// image4 (not deployed, not watched): deleted
	// image5 (deployed, V2 missing from images_v2): kept
	// image6 (not deployed, watched, V2 twin enriched): deleted
	// image7 (not deployed, watched, V2 twin not enriched): kept
	// image8 (not deployed, watched, V2 missing): kept
	s.Assert().ElementsMatch([]string{image3.GetId(), image5.GetId(), image7.GetId(), image8.GetId()}, remainingIDs)

	// Cleanup
	_ = images.DeleteImages(ctx, image3.GetId(), image5.GetId(), image7.GetId(), image8.GetId())
	_ = imagesV2.DeleteImages(ctx, v2IDImg2, v2IDImg3, v2IDImg6, v2IDImg7)
	_ = depDS.RemoveDeployment(ctx, "", dep.GetId())
}

func (s *PruningTestSuite) TestPruneImageV1BatchCursor() {
	if !features.FlattenImageData.Enabled() {
		s.T().Skip("V1 image pruning only runs when FlattenImageData is enabled")
	}
	if !env.PruneV1Images.BooleanSetting() {
		s.T().Skip("V1 image pruning is disabled")
	}

	ctx := sac.WithAllAccess(context.Background())
	images, imagesV2, depDS, watchedDS := s.generateImageV1PruningDataStructures()

	for range 3 {
		img := newV1ImageWithCVEs(uuid.NewV4().String(), 0)
		s.Require().NoError(images.UpsertImage(ctx, img))
	}

	gc := &garbageCollectorImpl{
		images:        images,
		imagesV2:      imagesV2,
		deployments:   depDS,
		watchedImages: watchedDS,
		postgres:      s.pool,
	}

	// With batch size = 2, first batch processes 2, cursor advances.
	s.T().Setenv("ROX_V1_IMAGE_PRUNE_BATCH_SIZE", "2")

	lastPrunedV1ImageID = ""
	gc.pruneImageV1Batch()
	s.Assert().NotEmpty(lastPrunedV1ImageID, "cursor should advance after full batch")

	// Second batch processes remaining 1, cursor resets.
	gc.pruneImageV1Batch()
	s.Assert().Empty(lastPrunedV1ImageID, "cursor should reset when batch < batchSize")

	remaining, err := images.SearchListImages(ctx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Assert().Empty(remaining, "all 0-CVE images should be pruned")
}

func TestPruneImageWorkloadHistoryFlagOff(t *testing.T) {
	t.Setenv(features.ImageWorkloadHistory.EnvVar(), "false")

	testDB := pgtest.ForT(t)
	ctx := sac.WithAllAccess(t.Context())
	ds := workloadHistoryDS.GetTestPostgresDataStore(t, testDB.DB)

	now := time.Now()
	earlier := now.Add(-time.Minute)
	image1Newer := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "image-1", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&now)}
	image1Older := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "image-1", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&earlier)}
	missingImage := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "missing-image", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&now)}
	entries := []*storage.ImageWorkloadHistory{
		image1Newer,
		image1Older,
		missingImage,
	}
	require.NoError(t, ds.Upsert(ctx, entries...))

	gc := &garbageCollectorImpl{postgres: testDB.DB}
	gc.pruneImageWorkloadHistory()

	history, err := ds.GetByImageID(ctx, "image-1")
	require.NoError(t, err)
	protoassert.SlicesEqual(t, []*storage.ImageWorkloadHistory{image1Newer, image1Older}, history)

	history, err = ds.GetByImageID(ctx, "missing-image")
	require.NoError(t, err)
	protoassert.SlicesEqual(t, []*storage.ImageWorkloadHistory{missingImage}, history)
}

func TestPruneImageWorkloadHistoryFlagOn(t *testing.T) {
	t.Setenv(features.ImageWorkloadHistory.EnvVar(), "true")

	testDB := pgtest.ForT(t)
	ctx := sac.WithAllAccess(t.Context())
	ds := workloadHistoryDS.GetTestPostgresDataStore(t, testDB.DB)

	now := time.Now()
	earlier := now.Add(-time.Minute)
	image1Newer := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "image-1", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&now)}
	image1Older := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "image-1", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&earlier)}
	missingImage := &storage.ImageWorkloadHistory{Id: uuid.NewV4().String(), ImageIdV2: "missing-image", RemovedAt: protocompat.ConvertTimeToTimestampOrNil(&now)}
	entries := []*storage.ImageWorkloadHistory{
		image1Newer,
		image1Older,
		missingImage,
	}
	require.NoError(t, ds.Upsert(ctx, entries...))

	imageV2DS := imageV2Datastore.GetTestPostgresDataStore(t, testDB.DB)
	require.NoError(t, imageV2DS.UpsertImage(ctx, &storage.ImageV2{Id: "image-1"}))

	gc := &garbageCollectorImpl{postgres: testDB.DB}
	gc.pruneImageWorkloadHistory()

	history, err := ds.GetByImageID(ctx, "image-1")
	require.NoError(t, err)
	protoassert.SlicesEqual(t, []*storage.ImageWorkloadHistory{image1Newer}, history)

	history, err = ds.GetByImageID(ctx, "missing-image")
	require.NoError(t, err)
	assert.Empty(t, history)
}
