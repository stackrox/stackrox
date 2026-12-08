package writer

import (
	"context"
	"testing"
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
