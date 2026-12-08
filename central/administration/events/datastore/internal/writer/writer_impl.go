package writer

import (
	"context"
	"maps"
	"slices"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/administration/events/datastore/internal/store"
	"github.com/stackrox/rox/central/metrics"
	"github.com/stackrox/rox/central/metrics/custom/refresh"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/administration/events"
	"github.com/stackrox/rox/pkg/protoutils"
	"github.com/stackrox/rox/pkg/sync"
)

const maxWriterSize = 1000

var _ Writer = (*writerImpl)(nil)

type writerImpl struct {
	mutex  sync.Mutex
	buffer map[string]*storage.AdministrationEvent

	// The flush slot serializes DB writes and protects the batch retained for retry.
	flushSlot chan struct{}
	pending   map[string]*storage.AdministrationEvent
	prepared  bool
	store     store.Store
}

func (c *writerImpl) Upsert(ctx context.Context, event *events.AdministrationEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}

	enriched := event.ToStorageEvent()
	for {
		c.mutex.Lock()
		if len(c.buffer) < maxWriterSize {
			// We operate the de-duplication under the context of the buffer and are not taking into account events within
			// the database. This will be done once Flush is called. The reason for this is that upserting events is done in a
			// high frequency (i.e. each time a log statement is issued that is subject to administration event creation), and
			// we want to avoid high bursts of read operations for the database and instead do those _only_ during the flush
			// operation.
			// Merge events to up the occurrence and update the time stamps.
			c.buffer[enriched.GetId()] = mergeEvents(enriched, c.buffer[enriched.GetId()])
			c.mutex.Unlock()
			return nil
		}
		c.mutex.Unlock()

		if err := c.flush(ctx, maxWriterSize); err != nil {
			return errors.Wrap(err, "failed to flush events when buffer was full")
		}
	}
}

func (c *writerImpl) Flush(ctx context.Context) error {
	return c.flush(ctx, 1)
}

func (c *writerImpl) flush(ctx context.Context, minBatchSize int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case c.flushSlot <- struct{}{}:
		defer func() { <-c.flushSlot }()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if len(c.pending) > 0 {
		if err := c.flushPending(ctx); err != nil {
			return err
		}
	}

	c.mutex.Lock()
	// Short-circuit here in case we have no events to be added.
	// Another waiter may have drained the full buffer while this caller waited.
	if len(c.buffer) < minBatchSize {
		c.mutex.Unlock()
		return nil
	}
	c.pending = c.buffer
	c.buffer = make(map[string]*storage.AdministrationEvent)
	c.mutex.Unlock()

	return c.flushPending(ctx)
}

func (c *writerImpl) flushPending(ctx context.Context) error {
	eventsToAdd := slices.Collect(maps.Values(c.pending))

	if !c.prepared {
		// The events we currently hold in the buffer are de-duplicated within the context of the buffer. However, they are
		// not de-duplicated against stored events from the database. The reason why we do the de-duplication during Flush
		// instead of upon adding is to lower the amount of database operations, since adding events may be done quite
		// frequently (i.e. for each emitted log statement that is subject to administration events creation).
		stored, _, err := c.store.GetMany(ctx, protoutils.GetIDs(eventsToAdd))
		if err != nil {
			return errors.Wrap(err, "failed to query for existing records")
		}
		// Merge the events in the buffer with the stored event's information (i.e. timestamps and occurrences).
		for _, event := range stored {
			mergeEvents(c.pending[event.GetId()], event)
		}
		// Retry the same absolute counts if the database committed but the response was lost.
		c.prepared = true
	}

	// After merging events, upsert both the newly added events, and the merged events.
	if err := c.store.UpsertMany(ctx, eventsToAdd); err != nil {
		return errors.Wrap(err, "failed to upsert events chunk")
	}

	c.prepared = false
	c.pending = nil
	refresh.RefreshTracker(metrics.AdminEvents)
	return nil
}

// Modifies `updated` with the values of the base event and returns the merged event.
// mergeEvents sums occurrence counts and keeps the earliest creation and latest occurrence timestamps.
func mergeEvents(updated *storage.AdministrationEvent, base *storage.AdministrationEvent) *storage.AdministrationEvent {
	if base == nil {
		return updated
	}
	if updated == nil {
		updated = base
		return updated
	}

	// Set CreatedAt timestamp to the earliest timestamp.
	if base.GetCreatedAt().GetSeconds() < updated.GetCreatedAt().GetSeconds() {
		updated.CreatedAt = base.GetCreatedAt()
	}
	// Set LastOccurred timestamp to the latest timestamp.
	if base.GetLastOccurredAt().GetSeconds() > updated.GetLastOccurredAt().GetSeconds() {
		updated.LastOccurredAt = base.GetLastOccurredAt()
	}
	updated.NumOccurrences = base.GetNumOccurrences() + updated.GetNumOccurrences()
	return updated
}
