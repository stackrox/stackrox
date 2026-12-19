package sensor

import (
	"math"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/sensor/queue"
	"github.com/stackrox/rox/sensor/common"
	"github.com/stackrox/rox/sensor/common/pubsub"
	"github.com/stackrox/rox/sensor/common/pubsub/consumer"
	pubsubDispatcher "github.com/stackrox/rox/sensor/common/pubsub/dispatcher"
	"github.com/stackrox/rox/sensor/common/pubsub/lane"
)

const (
	// detectorProcessIndicatorWorkers bounds concurrent process indicator detection
	// so slow uncached image scans for one deployment do not head-of-line block
	// runtime alerts (e.g. Unauthorized Process Execution) for other deployments.
	detectorProcessIndicatorWorkers = 32
)

// buildConcurrentLane creates a ConcurrentLane with a BufferedConsumer.
// When the buffer size is 0 (default unbounded), uses math.MaxInt to
// match the legacy unbounded queue behavior. When a size is explicitly
// configured, uses that size and drops when full.
func buildConcurrentLane(id pubsub.LaneID, bufferEnv *env.IntegerSetting, consumerOpts ...pubsub.ConsumerOption[*consumer.BufferedConsumer]) pubsub.LaneConfig {
	bufferSize := queue.ScaleSizeOnNonDefault(bufferEnv)
	if bufferSize <= 0 {
		log.Infof("PubSub lane %q: buffer size not configured, defaulting to math.MaxInt", id)
		bufferSize = math.MaxInt
	}
	opts := append([]pubsub.ConsumerOption[*consumer.BufferedConsumer]{
		consumer.WithBufferedConsumerSize(bufferSize),
	}, consumerOpts...)
	return lane.NewConcurrentLane(id,
		lane.WithConcurrentLaneConsumer(
			consumer.NewBufferedConsumer(opts...),
		),
	)
}

func buildPubSubDispatcher(eventPipelineQueueSize int) (common.PubSubDispatcher, error) {
	dispatcher, err := pubsubDispatcher.NewDispatcher(pubsubDispatcher.WithLaneConfigs(
		[]pubsub.LaneConfig{
			lane.NewBlockingLane(pubsub.KubernetesDispatcherEventLane),
			lane.NewBlockingLane(pubsub.FromCentralResolverEventLane),
			lane.NewBlockingLane(pubsub.EnrichedProcessIndicatorLane),
			lane.NewBlockingLane(pubsub.UnenrichedProcessIndicatorLane),
			lane.NewBlockingLane(pubsub.ResolvedResourceEventLane, lane.WithBlockingLaneSize(eventPipelineQueueSize)),
			buildConcurrentLane(pubsub.DetectorProcessIndicatorLane, env.DetectorProcessIndicatorBufferSize, consumer.WithBufferedConsumerWorkers(detectorProcessIndicatorWorkers)),
			buildConcurrentLane(pubsub.DetectorNetworkFlowLane, env.DetectorNetworkFlowBufferSize),
			buildConcurrentLane(pubsub.DetectorFileAccessLane, env.DetectorFileAccessBufferSize),
			lane.NewBlockingLane(pubsub.DetectorAuditLogLane),
			buildConcurrentLane(pubsub.DetectorDeploymentLane, env.DetectorDeploymentBufferSize),
			lane.NewBlockingLane(pubsub.DetectorScanResultLane),
			lane.NewBlockingLane(pubsub.DetectorDeployAlertOutputLane),
			lane.NewBlockingLane(pubsub.SoftRestartLane),
			lane.NewBlockingLane(pubsub.ResourceSyncFinishedLane),
			lane.NewBlockingLane(pubsub.FakeFileActivityLane),
			lane.NewBlockingLane(pubsub.NodeRoleChangeLane),
			lane.NewBlockingLane(pubsub.ComplianceCentralRequestLane),
			lane.NewBlockingLane(pubsub.ComplianceCentralResultLane),
		},
	))
	if err != nil {
		return nil, errors.Wrap(err, "unable to create the pubsub dispatcher")
	}
	return dispatcher, nil
}
