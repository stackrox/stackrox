package consumer

import (
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/safe"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/sensor/common/pubsub"
	pubsubErrors "github.com/stackrox/rox/sensor/common/pubsub/errors"
	"github.com/stackrox/rox/sensor/common/pubsub/metrics"
)

const (
	defaultBufferSize = 1000
	defaultWorkers    = 1

	bufferedConsumerLoggingRateLimiter = "pubsub-buffered-consumer"
)

// bufferedEvent wraps an event with its error channel to pipe callback errors back to the caller
type bufferedEvent struct {
	event     pubsub.Event
	errC      chan<- error
	startTime time.Time
}

func WithBufferedConsumerSize(size int) pubsub.ConsumerOption[*BufferedConsumer] {
	return func(consumer *BufferedConsumer) {
		if size < 0 {
			return
		}
		consumer.size = size
	}
}

// WithBufferedConsumerWorkers configures the number of concurrent worker goroutines
// pulling from the consumer's buffer. Values <= 0 are ignored (default: 1).
func WithBufferedConsumerWorkers(workers int) pubsub.ConsumerOption[*BufferedConsumer] {
	return func(consumer *BufferedConsumer) {
		if workers <= 0 {
			return
		}
		consumer.workers = workers
	}
}

func NewBufferedConsumer(opts ...pubsub.ConsumerOption[*BufferedConsumer]) pubsub.NewConsumer {
	return func(laneID pubsub.LaneID, topic pubsub.Topic, consumerID pubsub.ConsumerID, callback pubsub.EventCallback) (pubsub.Consumer, error) {
		if callback == nil {
			return nil, errors.Wrap(pubsubErrors.UndefinedEventCallbackErr, "")
		}
		ret := &BufferedConsumer{
			laneID:     laneID,
			topic:      topic,
			consumerID: consumerID,
			callback:   callback,
			stopper:    concurrency.NewStopper(),
			size:       defaultBufferSize,
			workers:    defaultWorkers,
		}
		for _, opt := range opts {
			opt(ret)
		}
		ret.buffer = safe.NewChannel[*bufferedEvent](ret.size, ret.stopper.LowLevel().GetStopRequestSignal())
		var wg sync.WaitGroup
		wg.Add(ret.workers)
		for range ret.workers {
			go func() {
				defer wg.Done()
				ret.run()
			}()
		}
		go func() {
			wg.Wait()
			ret.stopper.Flow().ReportStopped()
		}()
		return ret, nil
	}
}

type BufferedConsumer struct {
	laneID     pubsub.LaneID
	topic      pubsub.Topic
	consumerID pubsub.ConsumerID
	callback   pubsub.EventCallback
	size       int
	workers    int
	stopper    concurrency.Stopper
	buffer     *safe.Channel[*bufferedEvent]
}

func (c *BufferedConsumer) Consume(waitable concurrency.Waitable, event pubsub.Event) <-chan error {
	errC := make(chan error, 1)
	// No goroutine needed: all operations in consume are non-blocking.
	// The select statements use default cases, TryWrite is non-blocking by design,
	// and errC has size 1 so the single send on error won't block.
	c.consume(waitable, event, errC)
	return errC
}

func (c *BufferedConsumer) consume(waitable concurrency.Waitable, event pubsub.Event, errC chan<- error) {
	// IMPORTANT: All operations must remain non-blocking.
	start := time.Now()
	operation := metrics.ConsumerError

	// Priority 1: Check if already cancelled
	select {
	case <-waitable.Done():
		c.closeAndRecord(errC, operation, start)
		return
	case <-c.stopper.Flow().StopRequested():
		c.closeAndRecord(errC, operation, start)
		return
	default:
	}

	// Wrap event with its errC to pipe callback errors back to caller
	wrappedEvent := &bufferedEvent{
		event:     event,
		errC:      errC,
		startTime: start,
	}

	// SafeChannel.TryWrite is non-blocking by design, so it's safe to call directly
	writeErr := c.buffer.TryWrite(wrappedEvent)

	// Priority 2: If write failed, send error and close. Otherwise keep errC open.
	if writeErr != nil {
		errC <- writeErr // Won't block - buffered channel of size 1
		c.closeAndRecord(errC, operation, start)
	}
	// If writeErr is nil, errC stays open and will be closed later when callback completes
}

func (c *BufferedConsumer) Stop() {
	c.stopper.Client().Stop()
	<-c.stopper.Client().Stopped().Done()
	// Channel will be closed automatically when the waitable is done
	// Drain events and close their errC
	for ev := range c.buffer.Chan() {
		close(ev.errC)
	}
}

func (c *BufferedConsumer) run() {
	for {
		// Priority 1: Check if stop requested
		select {
		case <-c.stopper.Flow().StopRequested():
			return
		default:
		}
		// Priority 2: Read event, but respect stop during blocking read
		select {
		case <-c.stopper.Flow().StopRequested():
			return
		case wrappedEv, ok := <-c.buffer.Chan():
			if !ok {
				return
			}
			c.handleEvent(wrappedEv)
		}
	}
}

func (c *BufferedConsumer) handleEvent(wrappedEv *bufferedEvent) {
	// Execute callback in separate goroutine to prevent blocking the consumer
	callbackDone := make(chan error, 1)
	go func() {
		callbackDone <- c.callback(wrappedEv.event)
		close(callbackDone)
	}()
	// Wait for callback or stopper, allowing clean exit if callback blocks
	operation := metrics.Processed
	select {
	case <-c.stopper.Flow().StopRequested():
		// Consumer is stopping - close the errC without waiting for callback
		operation = metrics.ConsumerError
	case err := <-callbackDone:
		// Callback completed - send error if present, otherwise just close errC
		if err != nil {
			operation = metrics.ConsumerError
			logging.GetRateLimitedLogger().ErrorL(bufferedConsumerLoggingRateLimiter, "unable to handle event on lane %s, topic %s: %v", c.laneID, c.topic, err)
			wrappedEv.errC <- err
		}
		// On success (err == nil), defer close handles it without sending
	}
	c.closeAndRecord(wrappedEv.errC, operation, wrappedEv.startTime)
}

func (c *BufferedConsumer) closeAndRecord(errC chan<- error, op metrics.Operation, start time.Time) {
	close(errC)
	c.recordMetrics(op, start)
}

func (c *BufferedConsumer) recordMetrics(op metrics.Operation, start time.Time) {
	metrics.ObserveProcessingDuration(c.laneID, c.topic, c.consumerID, time.Since(start), op)
	metrics.RecordConsumerOperation(c.laneID, c.topic, c.consumerID, op)
}
