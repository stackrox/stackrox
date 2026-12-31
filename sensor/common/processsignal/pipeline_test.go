package processsignal

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/process/filter"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stackrox/rox/sensor/common"
	"github.com/stackrox/rox/sensor/common/clusterentities"
	detectorEvents "github.com/stackrox/rox/sensor/common/detector/events"
	"github.com/stackrox/rox/sensor/common/detector/mocks"
	"github.com/stackrox/rox/sensor/common/message"
	"github.com/stackrox/rox/sensor/common/pubsub"
	pubsubDispatcher "github.com/stackrox/rox/sensor/common/pubsub/dispatcher"
	"github.com/stackrox/rox/sensor/common/pubsub/lane"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	containerID1      = "1e43ac4f61f9"
	containerID2      = "2e43ac4f61f9"
	containerID3      = "3e43ac4f61f9"
	deploymentID1     = "mock-deployment-1"
	deploymentID2     = "mock-deployment-2"
	deploymentID3     = "mock-deployment-3"
	outputChannelSize = 2
)

type pipelineAssertFunc = func(*testing.T, *Pipeline, chan *message.ExpiringMessage)

func TestProcessPipelineOfflineV3(t *testing.T) {
	// With event buffering enabled, going from online to offline and vice-versa won't do anything.
	// The tests add the functions online and offline to illustrate how the pipeline would be called in a real scenario.
	cases := map[string]struct {
		entities []clusterentities.ContainerMetadata
		events   []pipelineAssertFunc
	}{
		"Online -> signal -> read -> offline -> signal -> online -> read": {
			entities: []clusterentities.ContainerMetadata{
				newEntity(containerID1, deploymentID1),
				newEntity(containerID2, deploymentID2),
			},
			events: []pipelineAssertFunc{
				online,
				signal(&storage.ProcessSignal{ContainerId: containerID1}, false),
				assertSize(1),
				read(containerID1, deploymentID1),
				assertSize(0),
				offline,
				signal(&storage.ProcessSignal{ContainerId: containerID2}, false),
				assertSize(1),
				online,
				read(containerID2, deploymentID2),
				assertSize(0),
			},
		},
		"Offline -> signal -> signal -> online -> read -> read": {
			entities: []clusterentities.ContainerMetadata{
				newEntity(containerID1, deploymentID1),
				newEntity(containerID2, deploymentID2),
			},
			events: []pipelineAssertFunc{
				offline,
				signal(&storage.ProcessSignal{ContainerId: containerID1}, false),
				signal(&storage.ProcessSignal{ContainerId: containerID2}, false),
				assertSize(2),
				online,
				read(containerID1, deploymentID1),
				read(containerID2, deploymentID2),
				assertSize(0),
			},
		},
		"Offline -> signal -> signal -> signal -> Online -> read -> read": {
			entities: []clusterentities.ContainerMetadata{
				newEntity(containerID1, deploymentID1),
				newEntity(containerID2, deploymentID2),
				newEntity(containerID3, deploymentID3),
			},
			events: []pipelineAssertFunc{
				offline,
				signal(&storage.ProcessSignal{ContainerId: containerID1}, false),
				signal(&storage.ProcessSignal{ContainerId: containerID2}, false),
				signal(&storage.ProcessSignal{ContainerId: containerID3}, true),
				assertSize(2), // The third signal should be dropped
				online,
				read(containerID1, deploymentID1),
				read(containerID2, deploymentID2),
				assertSize(0), // The buffer should be empty at this point
			},
		},
	}
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sensorEvents := make(chan *message.ExpiringMessage, outputChannelSize)
			mockStore := clusterentities.NewStore(0, nil, false)
			mockDetector := mocks.NewMockDetector(mockCtrl)
			pipeline, err := NewProcessPipeline(sensorEvents, mockStore,
				filter.NewFilter(5, 5, []int{3, 3, 3}),
				mockDetector, nil)
			require.NoError(t, err)
			t.Cleanup(func() {
				pipeline.Shutdown()
				for _, entity := range tc.entities {
					deleteStore(entity.DeploymentID, mockStore)
				}
				close(sensorEvents)
			})
			mockDetector.EXPECT().ProcessIndicator(gomock.Any(), gomock.Any()).AnyTimes()
			for _, entity := range tc.entities {
				updateStore(entity.ContainerID, entity.DeploymentID, entity, mockStore)
			}
			for _, fn := range tc.events {
				fn(t, pipeline, sensorEvents)
			}
		})
	}
}

func newEntity(containerID, deploymentID string) clusterentities.ContainerMetadata {
	return clusterentities.ContainerMetadata{
		DeploymentID: deploymentID,
		ContainerID:  containerID,
	}
}

func online(_ *testing.T, pipeline *Pipeline, _ chan *message.ExpiringMessage) {
	pipeline.Notify(common.SensorComponentEventCentralReachable)
}

func offline(_ *testing.T, pipeline *Pipeline, _ chan *message.ExpiringMessage) {
	pipeline.Notify(common.SensorComponentEventOfflineMode)
}

func signal(signal *storage.ProcessSignal, shouldBeDropped bool) func(*testing.T, *Pipeline, chan *message.ExpiringMessage) {
	return func(t *testing.T, pipeline *Pipeline, indicators chan *message.ExpiringMessage) {
		previousLen := len(indicators)
		pipeline.Process(signal)
		if shouldBeDropped {
			assert.Never(t, func() bool {
				return previousLen < len(indicators)
			}, 500*time.Millisecond, 10*time.Millisecond, "the indicator should be dropped")
		} else {
			assert.Eventually(t, func() bool {
				return previousLen < len(indicators)
			}, 500*time.Millisecond, 10*time.Millisecond, "timeout waiting for indicator")
		}
	}
}

func read(containerID, deploymentID string) func(*testing.T, *Pipeline, chan *message.ExpiringMessage) {
	return func(t *testing.T, pipeline *Pipeline, indicators chan *message.ExpiringMessage) {
		select {
		case msg, ok := <-indicators:
			if !ok {
				t.Error("The indicators channel should not be closed")
			}
			assert.False(t, msg.IsExpired())
			require.NotNil(t, msg.GetEvent().GetProcessIndicator())
			assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
			assert.Equal(t, containerID, msg.GetEvent().GetProcessIndicator().GetSignal().GetContainerId())
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Timeout waiting for indicator")
		}
	}
}

func assertSize(size int) func(*testing.T, *Pipeline, chan *message.ExpiringMessage) {
	return func(t *testing.T, pipeline *Pipeline, indicators chan *message.ExpiringMessage) {
		assert.Len(t, indicators, size)
	}
}

func TestProcessPipelineOnline(t *testing.T) {
	sensorEvents := make(chan *message.ExpiringMessage, 10)

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	mockStore := clusterentities.NewStore(0, nil, false)
	mockDetector := mocks.NewMockDetector(mockCtrl)

	p, err := NewProcessPipeline(sensorEvents, mockStore, filter.NewFilter(5, 5, []int{10, 10, 10}),
		mockDetector, nil)
	require.NoError(t, err)
	p.Notify(common.SensorComponentEventCentralReachable)
	ctx := t.Context()

	actualEvents := forwardEvents(ctx, sensorEvents)

	containerID := "fe43ac4f61f9"
	deploymentID := "mock-deployment"
	containerMetadata := clusterentities.ContainerMetadata{
		DeploymentID: deploymentID,
		ContainerID:  containerID,
	}

	// 1. Signal which has metadata present in store
	updateStore(containerID, deploymentID, containerMetadata, mockStore)
	signal := storage.ProcessSignal{
		ContainerId: containerID,
	}
	mockDetector.EXPECT().ProcessIndicator(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ind *storage.ProcessIndicator) {
		assert.Equal(t, deploymentID, ind.GetDeploymentId())
	})
	p.Process(&signal)

	msg := <-actualEvents
	assert.NotNil(t, msg)
	assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
	deleteStore(deploymentID, mockStore)

	// 2. Signal which does not have metadata.
	signal = storage.ProcessSignal{
		ContainerId: containerID,
	}
	mockDetector.EXPECT().ProcessIndicator(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ind *storage.ProcessIndicator) {
		assert.Equal(t, deploymentID, ind.GetDeploymentId())
	})
	p.Process(&signal)
	updateStore(containerID, deploymentID, containerMetadata, mockStore)
	msg = <-actualEvents
	assert.NotNil(t, msg)
	assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
	deleteStore(deploymentID, mockStore)

	// 3. back to back signals
	signal = storage.ProcessSignal{
		ContainerId: containerID,
	}
	mockDetector.EXPECT().ProcessIndicator(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ind *storage.ProcessIndicator) {
		assert.Equal(t, deploymentID, ind.GetDeploymentId())
	})
	p.Process(&signal)
	updateStore(containerID, deploymentID, containerMetadata, mockStore)
	msg = <-actualEvents
	assert.NotNil(t, msg)
	assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
	mockDetector.EXPECT().ProcessIndicator(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ind *storage.ProcessIndicator) {
		assert.Equal(t, deploymentID, ind.GetDeploymentId())
	})
	p.Process(&signal)
	msg = <-actualEvents
	assert.NotNil(t, msg)
	assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
	deleteStore(deploymentID, mockStore)
}

func forwardEvents(ctx context.Context, sensorEvents chan *message.ExpiringMessage) <-chan *message.ExpiringMessage {
	results := make(chan *message.ExpiringMessage)
	go func() {
		defer close(results)
		for {
			select {
			case results <- <-sensorEvents:
			case <-ctx.Done():
				return
			}
		}
	}()
	return results
}

func updateStore(containerID, deploymentID string, containerMetadata clusterentities.ContainerMetadata, mockStore *clusterentities.Store) {
	entityData := &clusterentities.EntityData{}
	entityData.AddContainerID(containerID, containerMetadata)
	updates := map[string]*clusterentities.EntityData{
		deploymentID: entityData,
	}
	mockStore.Apply(updates, false)
}

func deleteStore(deploymentID string, mockStore *clusterentities.Store) {
	entityData := &clusterentities.EntityData{}
	updates := map[string]*clusterentities.EntityData{
		deploymentID: entityData,
	}
	mockStore.Apply(updates, false)
}

// fakeDispatcher is a test-local implementation of common.PubSubDispatcher
// that allows injecting errors for RegisterConsumerToLane and Publish.
type fakeDispatcher struct {
	registerErr error
	publishErr  error
}

func (f *fakeDispatcher) RegisterConsumer(_ pubsub.ConsumerID, _ pubsub.Topic, _ pubsub.EventCallback) error {
	return f.registerErr
}

func (f *fakeDispatcher) RegisterConsumerToLane(_ pubsub.ConsumerID, _ pubsub.Topic, _ pubsub.LaneID, _ pubsub.EventCallback) error {
	return f.registerErr
}

func (f *fakeDispatcher) Publish(_ pubsub.Event) error {
	return f.publishErr
}

func (f *fakeDispatcher) Stop() {}

func newTestDispatcher(t *testing.T) common.PubSubDispatcher {
	t.Helper()
	d, err := pubsubDispatcher.NewDispatcher(pubsubDispatcher.WithLaneConfigs(
		[]pubsub.LaneConfig{
			lane.NewBlockingLane(pubsub.UnenrichedProcessIndicatorLane),
			lane.NewBlockingLane(pubsub.EnrichedProcessIndicatorLane),
			lane.NewBlockingLane(pubsub.DetectorProcessIndicatorLane),
		},
	))
	require.NoError(t, err)
	t.Cleanup(d.Stop)
	return d
}

func TestPubSubPipelineEnrichesAndDeliversIndicator(t *testing.T) {
	t.Setenv(features.SensorInternalPubSub.EnvVar(), "true")
	testutils.PrepareRandomForSynctest(t)

	synctest.Test(t, func(t *testing.T) {
		sensorEvents := make(chan *message.ExpiringMessage, 1)
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		mockStore := clusterentities.NewStore(0, nil, false)
		mockDetector := mocks.NewMockDetector(mockCtrl)
		dispatcher := newTestDispatcher(t)

		// Register a test consumer to capture the event published to the
		// detector topic — the pipeline no longer calls detector.ProcessIndicator()
		// directly in pubsub mode.
		var receivedEvent *detectorEvents.IndicatorEvent
		err := dispatcher.RegisterConsumerToLane(
			pubsub.DetectorProcessIndicatorConsumer,
			pubsub.DetectorProcessIndicatorTopic,
			pubsub.DetectorProcessIndicatorLane,
			func(e pubsub.Event) error {
				ie, ok := e.(*detectorEvents.IndicatorEvent)
				require.True(t, ok, "expected *detectorEvents.IndicatorEvent, got %T", e)
				receivedEvent = ie
				return nil
			},
		)
		require.NoError(t, err)

		p, err := NewProcessPipeline(sensorEvents, mockStore, filter.NewFilter(5, 5, []int{10, 10, 10}),
			mockDetector, dispatcher)
		require.NoError(t, err)
		t.Cleanup(p.Shutdown)

		containerID := "pubsub-container"
		deploymentID := "pubsub-deployment"
		containerMetadata := clusterentities.ContainerMetadata{
			DeploymentID: deploymentID,
			ContainerID:  containerID,
		}
		updateStore(containerID, deploymentID, containerMetadata, mockStore)

		p.Process(&storage.ProcessSignal{ContainerId: containerID})

		// Wait for all goroutines in the bubble to settle.
		synctest.Wait()

		// Verify the indicator was published to the detector topic.
		require.NotNil(t, receivedEvent, "expected an IndicatorEvent published to the detector topic")
		assert.Equal(t, deploymentID, receivedEvent.Indicator.GetDeploymentId())
		assert.Equal(t, containerID, receivedEvent.Indicator.GetSignal().GetContainerId())

		// Verify the indicator was also sent to Central via the output channel.
		msg := <-sensorEvents
		require.NotNil(t, msg)
		assert.Equal(t, deploymentID, msg.GetEvent().GetProcessIndicator().GetDeploymentId())
		assert.Equal(t, containerID, msg.GetEvent().GetProcessIndicator().GetSignal().GetContainerId())
	})
}

func TestPubSubPipelineFailsOnRegistrationError(t *testing.T) {
	t.Setenv(features.SensorInternalPubSub.EnvVar(), "true")

	sensorEvents := make(chan *message.ExpiringMessage, 1)
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	mockStore := clusterentities.NewStore(0, nil, false)
	mockDetector := mocks.NewMockDetector(mockCtrl)
	failingDispatcher := &fakeDispatcher{registerErr: errors.New("registration failed")}

	_, err := NewProcessPipeline(sensorEvents, mockStore, filter.NewFilter(5, 5, []int{10, 10, 10}),
		mockDetector, failingDispatcher)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "registration failed")
}

func TestPubSubPipelineDropsSignalOnPublishFailure(t *testing.T) {
	t.Setenv(features.SensorInternalPubSub.EnvVar(), "true")
	testutils.PrepareRandomForSynctest(t)

	synctest.Test(t, func(t *testing.T) {
		sensorEvents := make(chan *message.ExpiringMessage, 1)
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		mockStore := clusterentities.NewStore(0, nil, false)
		mockDetector := mocks.NewMockDetector(mockCtrl)
		failingDispatcher := &fakeDispatcher{publishErr: errors.New("publish failed")}

		p, err := NewProcessPipeline(sensorEvents, mockStore, filter.NewFilter(5, 5, []int{10, 10, 10}),
			mockDetector, failingDispatcher)
		require.NoError(t, err)
		t.Cleanup(p.Shutdown)

		containerID := "fail-container"
		containerMetadata := clusterentities.ContainerMetadata{
			DeploymentID: "fail-deployment",
			ContainerID:  containerID,
		}
		updateStore(containerID, "fail-deployment", containerMetadata, mockStore)

		// Process should not panic; the signal should be dropped.
		require.NotPanics(t, func() {
			p.Process(&storage.ProcessSignal{ContainerId: containerID})
		})

		// Wait for all goroutines to settle — if the signal were
		// delivered it would be in the channel by now.
		synctest.Wait()

		select {
		case msg := <-sensorEvents:
			t.Errorf("Expected no message after publish failure, got: %v", msg)
		default:
			// Expected: nothing delivered.
		}
	})
}

// TestProcessPipelineShutdownRace tests that Process() does not panic when called after Shutdown()
// This prevents the "send on closed channel" panic that occurs when fake workload goroutines
// continue sending signals after the pipeline has been shut down.
func TestProcessPipelineShutdownRace(t *testing.T) {
	sensorEvents := make(chan *message.ExpiringMessage, 10)

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	mockStore := clusterentities.NewStore(0, nil, false)
	mockDetector := mocks.NewMockDetector(mockCtrl)

	p, err := NewProcessPipeline(sensorEvents, mockStore, filter.NewFilter(5, 5, []int{10, 10, 10}),
		mockDetector, nil)
	require.NoError(t, err)

	containerID := "test-container-id"
	containerMetadata := clusterentities.ContainerMetadata{
		DeploymentID: "test-deployment",
		ContainerID:  containerID,
	}
	updateStore(containerID, "test-deployment", containerMetadata, mockStore)

	// Shutdown the pipeline
	p.Shutdown()

	// Wait for shutdown to complete deterministically by waiting on stopper completion
	// This ensures all goroutines have exited and channels are closed before testing Process()
	require.NoError(t, p.WaitForShutdown())

	// Attempt to process a signal after shutdown - this should not panic
	// The signal should be dropped silently
	signal := &storage.ProcessSignal{
		ContainerId: containerID,
	}

	// This should not panic even though the channel is closed
	require.NotPanics(t, func() {
		p.Process(signal)
	})

	// Verify no message was sent (channel should be empty or closed)
	select {
	case <-sensorEvents:
		t.Error("Expected no message to be sent after shutdown")
	default:
		// Expected: channel is empty or closed
	}

	close(sensorEvents)
}
