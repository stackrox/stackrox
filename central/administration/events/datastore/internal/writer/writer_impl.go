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
	"golang.org/x/sync/semaphore"
)

const maxWriterSize = 1000

var _ Writer = (*writerImpl)(nil)

type writerImpl struct {
	mutex  sync.Mutex
	buffer map[string]*storage.AdministrationEvent

	// The flush semaphore serializes DB writes and protects the batch retained for retry.
	flushSem *semaphore.Weighted
	pending  map[string]*storage.AdministrationEvent
	prepared bool
	store    store.Store
}

func (c *writerImpl) Upsert(ctx context.Context, event *events.AdministrationEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}

	enriched := event.ToStorageEvent()
	for {
		c.mutex.Lock()
		if len(c.buffer) < maxWriterSize {
			// Merge events to up the occurrence and update the time stamps.
			c.buffer[enriched.GetId()] = mergeEvents(enriched, c.buffer[enriched.GetId()])
			c.mutex.Unlock()
			return nil
		}
		c.mutex.Unlock()

		if err := c.Flush(ctx); err != nil {
			return errors.Wrap(err, "failed to flush events when buffer was full")
		}
	}
}

func (c *writerImpl) Flush(ctx context.Context) error {
	if err := c.flushSem.Acquire(ctx, 1); err != nil {
		return err
	}
	defer c.flushSem.Release(1)

	if len(c.pending) > 0 {
		if err := c.flushPending(ctx); err != nil {
			return err
		}
	}

	c.mutex.Lock()
	// Short-circuit here in case we have no events to be added.
	if len(c.buffer) == 0 {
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
		// De-duplicate against stored events during Flush to avoid a database read for each emitted log event.
		stored, _, err := c.store.GetMany(ctx, protoutils.GetIDs(eventsToAdd))
		if err != nil {
			return errors.Wrap(err, "failed to query for existing records")
		}
		// Merge the events in the batch with the stored event's information (i.e. timestamps and occurrences).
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
