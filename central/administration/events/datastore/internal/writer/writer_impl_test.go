package writer

import (
	"context"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stackrox/rox/central/administration/events/datastore/internal/store"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stretchr/testify/require"
)

func TestFlushRetriesWhileEventsArrive(t *testing.T) {
	event := fixtures.GetAdministrationEvent()
	db := &retryStore{
		stored:  event.ToStorageEvent(),
		started: make(chan struct{}),
	}
	writer := New(db)
	ctx := t.Context()
	require.NoError(t, writer.Upsert(ctx, event))
	require.NoError(t, writer.Upsert(ctx, event))

	writeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	flushed := make(chan error, 1)
	go func() { flushed <- writer.Flush(writeCtx) }()
	<-db.started

	added := make(chan error, 1)
	go func() { added <- writer.Upsert(ctx, event) }()
	select {
	case err := <-added:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("event ingestion blocked during database write")
	}
	cancel()
	require.ErrorIs(t, <-flushed, context.Canceled)
	require.NoError(t, writer.Flush(ctx))
	require.EqualValues(t, 4, db.stored.GetNumOccurrences())
}

func TestCancelQueuedFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := New(nil).(*writerImpl)
		w.flushSlot <- struct{}{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- w.Flush(ctx) }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		<-w.flushSlot
		require.ErrorIs(t, w.Flush(ctx), context.Canceled)
	})
}

func TestQueuedUpsertsPreserveBatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &batchStore{}
		w := New(db).(*writerImpl)
		for i := range maxWriterSize {
			id := strconv.Itoa(i)
			w.buffer[id] = &storage.AdministrationEvent{Id: id}
		}
		ctx := t.Context()
		w.flushSlot <- struct{}{}
		event := fixtures.GetAdministrationEvent()
		done := make(chan error, 3)
		for range cap(done) {
			go func() { done <- w.Upsert(ctx, event) }()
		}
		synctest.Wait()
		<-w.flushSlot
		for range cap(done) {
			require.NoError(t, <-done)
		}
		require.Equal(t, []int{maxWriterSize}, db.sizes)
		require.NoError(t, w.Flush(ctx))
		require.Equal(t, []int{maxWriterSize, 1}, db.sizes)
	})
}

type batchStore struct {
	store.Store
	sizes []int
}

func (*batchStore) GetMany(context.Context, []string) ([]*storage.AdministrationEvent, []int, error) {
	return nil, nil, nil
}
func (s *batchStore) UpsertMany(_ context.Context, updates []*storage.AdministrationEvent) error {
	s.sizes = append(s.sizes, len(updates))
	return nil
}

type retryStore struct {
	store.Store
	stored  *storage.AdministrationEvent
	started chan struct{}
}

func (s *retryStore) GetMany(context.Context, []string) ([]*storage.AdministrationEvent, []int, error) {
	return []*storage.AdministrationEvent{s.stored}, nil, nil
}

func (s *retryStore) UpsertMany(ctx context.Context, updates []*storage.AdministrationEvent) error {
	select {
	case <-s.started:
		s.stored = updates[0]
		return nil
	default:
		s.stored = updates[0].CloneVT()
		close(s.started)
		<-ctx.Done()
		return ctx.Err()
	}
}
