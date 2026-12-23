package sensor

import (
	"testing"

	sensorAPI "github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/testutils/goleak"
	"github.com/stackrox/rox/sensor/common/filesystem/pipeline"
	filesystemService "github.com/stackrox/rox/sensor/common/filesystem/service"
	"github.com/stackrox/rox/sensor/common/pubsub"
	"github.com/stackrox/rox/sensor/common/pubsub/dispatcher"
	"github.com/stackrox/rox/sensor/common/pubsub/lane"
	"github.com/stretchr/testify/require"
)

func TestStopShutsDownFileActivityPipelineWithoutClients(t *testing.T) {
	t.Setenv(features.SensorInternalPubSub.EnvVar(), "true")
	leakCheck := append(goleak.CommonIgnores(), goleak.IgnoreCurrent())
	d, err := dispatcher.NewDispatcher(dispatcher.WithLaneConfigs([]pubsub.LaneConfig{
		lane.NewBlockingLane(pubsub.EnrichedProcessIndicatorLane),
		lane.NewBlockingLane(pubsub.FakeFileActivityLane),
	}))
	require.NoError(t, err)
	s := &Sensor{
		centralCommunicationLock: &sync.Mutex{},
		pubSubDispatcher:         d,
		stoppedSig:               concurrency.NewErrorSignal(),
	}
	activityChan := make(chan *sensorAPI.FileActivity)
	svc := filesystemService.NewService(pipeline.NewFileSystemPipeline(nil, nil, activityChan, d), activityChan)
	t.Cleanup(svc.Stop)
	s.AddStoppableAPIService(svc)

	s.Stop()

	select {
	case _, ok := <-activityChan:
		require.False(t, ok, "file activity channel should be closed")
	default:
		t.Fatal("file activity channel is still open")
	}
	require.NoError(t, goleak.Find(leakCheck...))
}
