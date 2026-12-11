package reprocessor

import (
	"context"
	"errors"
	"testing"

	alertDSMocks "github.com/stackrox/rox/central/alert/datastore/mocks"
	configDatastoreMocks "github.com/stackrox/rox/central/config/datastore/mocks"
	deploymentDSMocks "github.com/stackrox/rox/central/deployment/datastore/mocks"
	platformmatcher "github.com/stackrox/rox/central/platform/matcher"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/semaphore"
)

func TestPlatformReprocessorImpl(t *testing.T) {
	suite.Run(t, new(platformReprocessorImplTestSuite))
}

type platformReprocessorImplTestSuite struct {
	suite.Suite

	reprocessor         *platformReprocessorImpl
	alertDatastore      *alertDSMocks.MockDataStore
	configDatastore     *configDatastoreMocks.MockDataStore
	deploymentDatastore *deploymentDSMocks.MockDataStore
	matcher             platformmatcher.PlatformMatcher

	mockCtrl *gomock.Controller
}

func (s *platformReprocessorImplTestSuite) SetupTest() {
	s.mockCtrl = gomock.NewController(s.T())
	s.alertDatastore = alertDSMocks.NewMockDataStore(s.mockCtrl)
	s.configDatastore = configDatastoreMocks.NewMockDataStore(s.mockCtrl)
	s.deploymentDatastore = deploymentDSMocks.NewMockDataStore(s.mockCtrl)
	s.matcher = platformmatcher.GetTestPlatformMatcherWithDefaultPlatformComponentConfig(s.mockCtrl)

	s.reprocessor = &platformReprocessorImpl{
		alertDatastore:      s.alertDatastore,
		configDatastore:     s.configDatastore,
		deploymentDatastore: s.deploymentDatastore,
		platformMatcher:     s.matcher,
		stopSignal:          concurrency.NewSignal(),
		semaphore:           semaphore.NewWeighted(1),
	}
}

func (s *platformReprocessorImplTestSuite) TearDownTest() {
	s.mockCtrl.Finish()
	s.reprocessor.stopSignal.Signal()
}

func (s *platformReprocessorImplTestSuite) TestRunReprocessing() {
	deployments := expectedDeployments()
	gomock.InOrder(
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(walk()),
		s.alertDatastore.EXPECT().UpsertAlerts(gomock.Any(), expectedAlerts()).Return(nil),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(testDeployments(), nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), deployments[0]).Return(nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), deployments[1]).Return(nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), deployments[2]).Return(nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), deployments[3]).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(nil, nil),
		s.configDatastore.EXPECT().MarkPCCReevaluated(gomock.Any()).Return(nil),
	)

	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) TestSkipsCompletedReevaluation() {
	s.configDatastore.EXPECT().GetPlatformComponentConfig(gomock.Any()).Return(&storage.PlatformComponentConfig{}, true, nil)

	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) TestAlertWriteFailureLeavesReevaluationPending() {
	gomock.InOrder(
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(walk()),
		s.alertDatastore.EXPECT().UpsertAlerts(gomock.Any(), expectedAlerts()).Return(errors.New("alert write failed")),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(nil, nil),
	)

	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) TestDeploymentWriteFailureCanRetry() {
	gomock.InOrder(
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(testDeployments()[:1], nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), expectedDeployments()[0]).Return(errors.New("deployment write failed")),
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(testDeployments()[:1], nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), expectedDeployments()[0]).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(nil, nil),
		s.configDatastore.EXPECT().MarkPCCReevaluated(gomock.Any()).Return(nil),
	)

	s.reprocessor.RunReprocessor()
	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) TestStopDuringAlertReprocessingLeavesReevaluationPending() {
	gomock.InOrder(
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(walk()),
		s.alertDatastore.EXPECT().UpsertAlerts(gomock.Any(), expectedAlerts()).DoAndReturn(func(context.Context, []*storage.Alert) error {
			s.reprocessor.stopSignal.Signal()
			return nil
		}),
	)

	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) TestStopDuringDeploymentReprocessingLeavesReevaluationPending() {
	gomock.InOrder(
		s.expectPendingReevaluation(),
		s.alertDatastore.EXPECT().WalkByQuery(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
		s.deploymentDatastore.EXPECT().SearchRawDeployments(gomock.Any(), gomock.Any()).Return(testDeployments()[:1], nil),
		s.deploymentDatastore.EXPECT().UpsertDeployment(gomock.Any(), expectedDeployments()[0]).DoAndReturn(func(context.Context, *storage.Deployment) error {
			s.reprocessor.stopSignal.Signal()
			return nil
		}),
	)

	s.reprocessor.RunReprocessor()
}

func (s *platformReprocessorImplTestSuite) expectPendingReevaluation() *gomock.Call {
	return s.configDatastore.EXPECT().GetPlatformComponentConfig(gomock.Any()).Return(&storage.PlatformComponentConfig{NeedsReevaluation: true}, true, nil)
}

func testAlerts() []*storage.Alert {
	return []*storage.Alert{
		{
			Id: "1",
			Entity: &storage.Alert_Resource_{
				Resource: &storage.Alert_Resource{},
			},
		},
		{
			Id: "2",
			Entity: &storage.Alert_Image{
				Image: &storage.ContainerImage{},
			},
		},
		{
			Id: "3",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "my-namespace",
				},
			},
		},
		{
			Id: "4",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "hive-suffix",
				},
			},
		},
		{
			Id: "5",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "openshift-123",
				},
			},
		},
		{
			Id: "6",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "stackrox",
				},
			},
		},
	}
}

func expectedAlerts() []*storage.Alert {
	return []*storage.Alert{
		{
			Id: "1",
			Entity: &storage.Alert_Resource_{
				Resource: &storage.Alert_Resource{},
			},
			EntityType:        storage.Alert_RESOURCE,
			PlatformComponent: false,
		},
		{
			Id: "2",
			Entity: &storage.Alert_Image{
				Image: &storage.ContainerImage{},
			},
			EntityType:        storage.Alert_CONTAINER_IMAGE,
			PlatformComponent: false,
		},
		{
			Id: "3",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "my-namespace",
				},
			},
			EntityType:        storage.Alert_DEPLOYMENT,
			PlatformComponent: false,
		},
		{
			Id: "4",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "hive-suffix",
				},
			},
			EntityType:        storage.Alert_DEPLOYMENT,
			PlatformComponent: false,
		},
		{
			Id: "5",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "openshift-123",
				},
			},
			EntityType:        storage.Alert_DEPLOYMENT,
			PlatformComponent: true,
		},
		{
			Id: "6",
			Entity: &storage.Alert_Deployment_{
				Deployment: &storage.Alert_Deployment{
					Name:      "dep1",
					Namespace: "stackrox",
				},
			},
			EntityType:        storage.Alert_DEPLOYMENT,
			PlatformComponent: true,
		},
	}
}

func testDeployments() []*storage.Deployment {
	return []*storage.Deployment{
		{
			Id:        "1",
			Namespace: "my-namespace",
		},
		{
			Id:        "2",
			Namespace: "prefix-aap",
		},
		{
			Id:        "3",
			Namespace: "kube-123",
		},
		{
			Id:        "4",
			Namespace: "open-cluster-management",
		},
	}
}

func expectedDeployments() []*storage.Deployment {
	return []*storage.Deployment{
		{
			Id:                "1",
			Namespace:         "my-namespace",
			PlatformComponent: false,
		},
		{
			Id:                "2",
			Namespace:         "prefix-aap",
			PlatformComponent: false,
		},
		{
			Id:                "3",
			Namespace:         "kube-123",
			PlatformComponent: true,
		},
		{
			Id:                "4",
			Namespace:         "open-cluster-management",
			PlatformComponent: true,
		},
	}
}

func walk() func(_ context.Context, _ *v1.Query, fn func(*storage.Alert) error) error {
	return func(_ context.Context, _ *v1.Query, fn func(*storage.Alert) error) error {
		for _, alert := range testAlerts() {
			err := fn(alert)
			if err != nil {
				return err
			}
		}
		return nil
	}
}
