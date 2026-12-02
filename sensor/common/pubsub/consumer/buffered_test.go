package consumer

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/safe"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/testutils/goleak"
	"github.com/stackrox/rox/sensor/common/pubsub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewBufferedConsumer_NilCallback(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, nil)
	assert.Error(t, err)
	assert.Nil(t, c)
}

func TestBufferedConsumer_ConsumeSuccess(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		callbackCalled := false
		eventData := "test-data"

		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			callbackCalled = true
			te, ok := event.(*testEvent)
			require.True(t, ok)
			assert.Equal(t, eventData, te.data)
			return nil
		})
		require.NoError(t, err)
		defer c.Stop()

		ctx := context.Background()
		errC := c.Consume(ctx, &testEvent{data: eventData})

		// Wait for callback to complete
		synctest.Wait()
		assert.True(t, callbackCalled)

		// Verify errC closes without sending anything (success case)
		err, ok := <-errC
		assert.False(t, ok, "errC should be closed on success without sending nil")
		assert.Nil(t, err)
	})
}

func TestBufferedConsumer_CallbackError(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	// Initialize the rate-limited logger before entering the synctest bubble.
	// It uses a hashicorp LRU that spawns a background timer goroutine;
	// if created inside the bubble, synctest panics on exit because the
	// goroutine remains blocked.
	logging.GetRateLimitedLogger()

	synctest.Test(t, func(t *testing.T) {
		expectedErr := errors.New("callback error")

		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			return expectedErr
		})
		require.NoError(t, err)
		defer c.Stop()

		ctx := context.Background()
		errC := c.Consume(ctx, &testEvent{data: "test"})

		// Wait for callback to complete
		synctest.Wait()

		// Verify errC receives the callback error and closes
		err, ok := <-errC
		assert.True(t, ok, "errC should be open for error")
		assert.Equal(t, expectedErr, err)

		err, ok = <-errC
		assert.False(t, ok, "errC should be closed after error")
		assert.Nil(t, err)
	})
}

func TestBufferedConsumer_BufferFull(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		blockCallback := concurrency.NewSignal()

		c, err := NewBufferedConsumer(WithBufferedConsumerSize(1))(
			pubsub.DefaultLane,
			pubsub.DefaultTopic,
			pubsub.DefaultConsumer,
			func(event pubsub.Event) error {
				<-blockCallback.Done()
				return nil
			},
		)
		require.NoError(t, err)
		defer c.Stop()

		ctx := context.Background()

		// Block the buffer
		errC1 := c.Consume(ctx, &testEvent{data: "1"})
		synctest.Wait()

		// This event should be buffered
		errC2 := c.Consume(ctx, &testEvent{data: "2"})
		synctest.Wait()

		// Buffer should be full - this should fail with ErrChannelFull
		errC3 := c.Consume(ctx, &testEvent{data: "3"})
		synctest.Wait()

		// Second consume should get buffer full error
		err, ok := <-errC3
		assert.True(t, ok)
		assert.Equal(t, safe.ErrChannelFull, err)

		err, ok = <-errC3
		assert.False(t, ok, "errC2 should be closed")
		assert.Nil(t, err)

		// First errC should still be open (callback blocked)
		select {
		case err := <-errC1:
			assert.NoError(t, err)
			t.Fatal("errC1 should still be open, callback is blocked")
		default:
		}
		// Second errC should still be open (callback blocked)
		select {
		case err := <-errC2:
			assert.NoError(t, err)
			t.Fatal("errC2 should still be open, callback is blocked")
		default:
		}

		// Unblock callback and wait for completion
		blockCallback.Signal()
		synctest.Wait()

		// Now errC1 should complete (close without sending on success)
		err, ok = <-errC1
		assert.False(t, ok, "errC1 should be closed on success without sending nil")
		assert.Nil(t, err)

		// Now errC2 should complete (close without sending on success)
		err, ok = <-errC2
		assert.False(t, ok, "errC2 should be closed on success without sending nil")
		assert.Nil(t, err)
	})
}

func TestBufferedConsumer_WaitableCancellation(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			return nil
		})
		require.NoError(t, err)
		defer c.Stop()

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Cancel before Consume

		errC := c.Consume(ctx, &testEvent{data: "test"})
		synctest.Wait()

		// errC should close immediately without processing
		err, ok := <-errC
		assert.False(t, ok, "errC should be closed when waitable already cancelled")
		assert.Nil(t, err)
	})
}

func TestBufferedConsumer_StopDuringConsume(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		blockCallback := make(chan struct{})

		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			<-blockCallback
			// We should not receive an error since we are Stopping before reading
			return errors.New("some error")
		})
		require.NoError(t, err)

		ctx := context.Background()
		errC := c.Consume(ctx, &testEvent{data: "test"})

		// Wait for event to be buffered and callback to start
		synctest.Wait()

		// Stop the consumer (callback is still blocked)
		c.Stop()

		// errC should close without sending error
		err, ok := <-errC
		assert.False(t, ok, "errC should be closed after Stop")
		assert.Nil(t, err)
		// close blockCallback to not leak goroutines
		close(blockCallback)
	})
}

func TestBufferedConsumer_ConcurrentConsume(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		const numEvents = 10
		var callbackCount atomic.Int32

		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			callbackCount.Add(1)
			return nil
		})
		require.NoError(t, err)
		defer c.Stop()

		ctx := context.Background()
		var errChannelsLock sync.Mutex
		var errChannels []<-chan error

		// Consume multiple events concurrently
		for range numEvents {
			go func() {
				errC := c.Consume(ctx, &testEvent{data: "test"})
				concurrency.WithLock(&errChannelsLock, func() {
					errChannels = append(errChannels, errC)
				})
			}()
		}

		// Wait for all to complete
		synctest.Wait()

		// All callbacks should have been called
		assert.Equal(t, int32(numEvents), callbackCount.Load())

		// All errC channels should complete successfully (close without sending)
		for i, errC := range errChannels {
			err, ok := <-errC
			assert.False(t, ok, "errC %d should be closed on success without sending nil", i)
			assert.Nil(t, err, "errC %d should have no error", i)
		}
	})
}

func TestBufferedConsumer_WithBufferedConsumerSize(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	c, err := NewBufferedConsumer(WithBufferedConsumerSize(5))(
		pubsub.DefaultLane,
		pubsub.DefaultTopic,
		pubsub.DefaultConsumer,
		func(event pubsub.Event) error { return nil },
	)
	require.NoError(t, err)
	defer c.Stop()

	impl, ok := c.(*BufferedConsumer)
	require.True(t, ok)
	assert.Equal(t, 5, impl.size)
	assert.Equal(t, 5, impl.buffer.Cap())
}

func TestBufferedConsumer_WithBufferedConsumerSize_Negative(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	// Negative size should be ignored
	c, err := NewBufferedConsumer(WithBufferedConsumerSize(-1))(
		pubsub.DefaultLane,
		pubsub.DefaultTopic,
		pubsub.DefaultConsumer,
		func(event pubsub.Event) error { return nil },
	)
	require.NoError(t, err)
	defer c.Stop()

	impl, ok := c.(*BufferedConsumer)
	require.True(t, ok)
	assert.Equal(t, 1000, impl.size, "should use default size")
}

func TestBufferedConsumer_StopIdempotent(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
		return nil
	})
	require.NoError(t, err)

	// Multiple Stop() calls should not panic
	c.Stop()
	c.Stop()
	c.Stop()
}

func TestBufferedConsumer_ConsumeAfterStop(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		c, err := NewBufferedConsumer()(pubsub.DefaultLane, pubsub.DefaultTopic, pubsub.DefaultConsumer, func(event pubsub.Event) error {
			return nil
		})
		require.NoError(t, err)

		c.Stop()
		synctest.Wait()

		ctx := context.Background()
		errC := c.Consume(ctx, &testEvent{data: "test"})
		synctest.Wait()

		// errC should be closed immediately without error since stopper is triggered
		err, ok := <-errC
		assert.False(t, ok, "errC should be closed when consumer is stopped")
		assert.Nil(t, err)
	})
}

func TestBufferedConsumer_StopDrainsBufferedEvents(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		blockCallback := make(chan struct{})

		c, err := NewBufferedConsumer(WithBufferedConsumerSize(3))(
			pubsub.DefaultLane,
			pubsub.DefaultTopic,
			pubsub.DefaultConsumer,
			func(event pubsub.Event) error {
				<-blockCallback
				// We should not receive an error since we are Stopping before reading
				return errors.New("some error")
			},
		)
		require.NoError(t, err)

		ctx := context.Background()

		// Consume first event - it will be picked up by the consumer and block on callback
		errC1 := c.Consume(ctx, &testEvent{data: "1"})
		synctest.Wait()

		// Consume second and third events - they will be buffered but not yet processed
		errC2 := c.Consume(ctx, &testEvent{data: "2"})
		errC3 := c.Consume(ctx, &testEvent{data: "3"})
		synctest.Wait()

		// Stop the consumer while events 2 and 3 are still buffered
		c.Stop()

		// All errC channels should be closed by Stop()
		// errC1: closed because handleEvent detects stop
		// errC2 and errC3: closed by the drain loop in Stop()

		err, ok := <-errC1
		assert.False(t, ok, "errC1 should be closed after Stop")
		assert.Nil(t, err)

		err, ok = <-errC2
		assert.False(t, ok, "errC2 should be closed by drain loop in Stop")
		assert.Nil(t, err)

		err, ok = <-errC3
		assert.False(t, ok, "errC3 should be closed by drain loop in Stop")
		assert.Nil(t, err)

		// close blockCallback to not leak goroutines
		close(blockCallback)
	})
}

func TestBufferedConsumer_ConcurrentWorkersNoHeadOfLineBlocking(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	synctest.Test(t, func(t *testing.T) {
		blockSlow := make(chan struct{})
		fastDone := make(chan struct{})

		c, err := NewBufferedConsumer(
			WithBufferedConsumerSize(4),
			WithBufferedConsumerWorkers(2),
		)(
			pubsub.DefaultLane,
			pubsub.DefaultTopic,
			pubsub.DefaultConsumer,
			func(event pubsub.Event) error {
				te := event.(*testEvent)
				if te.data == "slow" {
					<-blockSlow
					return nil
				}
				close(fastDone)
				return nil
			},
		)
		require.NoError(t, err)
		defer func() {
			close(blockSlow)
			c.Stop()
		}()

		ctx := context.Background()
		errCSlow := c.Consume(ctx, &testEvent{data: "slow"})
		errCFast := c.Consume(ctx, &testEvent{data: "fast"})
		synctest.Wait()

		select {
		case <-fastDone:
		default:
			t.Fatal("fast event was head-of-line blocked by slow event")
		}

		err, ok := <-errCFast
		assert.False(t, ok, "errCFast should be closed after fast event completes")
		assert.Nil(t, err)

		select {
		case err := <-errCSlow:
			t.Fatalf("slow event should still be blocked, got: %v", err)
		default:
		}
	})
}

func TestBufferedConsumer_WithBufferedConsumerWorkers_NonPositive(t *testing.T) {
	defer goleak.AssertNoGoroutineLeaks(t)

	for _, workers := range []int{0, -1} {
		c, err := NewBufferedConsumer(WithBufferedConsumerWorkers(workers))(
			pubsub.DefaultLane,
			pubsub.DefaultTopic,
			pubsub.DefaultConsumer,
			func(pubsub.Event) error { return nil },
		)
		require.NoError(t, err)
		bc, ok := c.(*BufferedConsumer)
		require.True(t, ok)
		assert.Equal(t, defaultWorkers, bc.workers)
		c.Stop()
	}
}
