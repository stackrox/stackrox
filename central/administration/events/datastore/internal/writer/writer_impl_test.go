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
	for name, failure := range map[string]string{"read": "read", "write before commit": "write", "lost response": "commit"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				event := fixtures.GetAdministrationEvent()
				old := event.ToStorageEvent()
				firstTime := old.GetCreatedAt().GetSeconds()
				db := &retryStore{stored: map[string]*storage.AdministrationEvent{old.GetId(): old}, failure: failure, started: make(chan struct{})}
				w := New(db)
				ctx := t.Context()
				require.Error(t, w.Upsert(ctx, nil))
				require.NoError(t, w.Upsert(ctx, event))
				require.NoError(t, w.Upsert(ctx, event))
				writeCtx, stop := context.WithCancel(ctx)
				defer stop()
				first := make(chan error, 1)
				go func() { first <- w.Flush(writeCtx) }()
				<-db.started
				time.Sleep(time.Second)
				lastTime := time.Now().Unix()
				require.NoError(t, w.Upsert(ctx, event))
				other := fixtures.GetAdministrationEvent()
				other.Message += " another event"
				require.NoError(t, w.Upsert(ctx, other))
				waitCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				second := make(chan error, 1)
				go func() { second <- w.Flush(waitCtx) }()
				synctest.Wait()
				cancel()
				require.ErrorIs(t, <-second, context.Canceled)
				stop()
				require.ErrorIs(t, <-first, context.Canceled)
				require.NoError(t, w.Flush(ctx))
				saved := db.stored[old.GetId()]
				require.EqualValues(t, 4, saved.GetNumOccurrences())
				require.Equal(t, firstTime, saved.GetCreatedAt().GetSeconds())
				require.Equal(t, lastTime, saved.GetLastOccurredAt().GetSeconds())
				require.EqualValues(t, 1, db.stored[other.ToStorageEvent().GetId()].GetNumOccurrences())
				calls := db.calls
				require.NoError(t, w.Flush(waitCtx))
				require.Equal(t, calls, db.calls)
			})
		})
	}
}

func TestQueuedUpsertsPreserveBatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &batchStore{started: make(chan struct{}), release: make(chan struct{})}
		w := New(db)
		ctx := t.Context()
		event := fixtures.GetAdministrationEvent()
		require.NoError(t, w.Upsert(ctx, event))
		first := make(chan error, 1)
		go func() { first <- w.Flush(ctx) }()
		<-db.started
		for i := range maxWriterSize {
			item := *event
			item.Message = strconv.Itoa(i)
			require.NoError(t, w.Upsert(ctx, &item))
		}
		done := make(chan error, 3)
		for range cap(done) {
			go func() { done <- w.Upsert(ctx, event) }()
		}
		synctest.Wait()
		require.Empty(t, done)
		close(db.release)
		require.NoError(t, <-first)
		for range cap(done) {
			require.NoError(t, <-done)
		}
		require.Equal(t, []int{1, maxWriterSize}, db.sizes)
		require.NoError(t, w.Flush(ctx))
		require.Equal(t, []int{1, maxWriterSize, 1}, db.sizes)
	})
}

type batchStore struct {
	store.Store
	sizes            []int
	started, release chan struct{}
}

func (*batchStore) GetMany(context.Context, []string) ([]*storage.AdministrationEvent, []int, error) {
	return nil, nil, nil
}
func (s *batchStore) UpsertMany(_ context.Context, updates []*storage.AdministrationEvent) error {
	if len(s.sizes) == 0 {
		close(s.started)
		<-s.release
	}
	s.sizes = append(s.sizes, len(updates))
	return nil
}

type retryStore struct {
	store.Store
	stored  map[string]*storage.AdministrationEvent
	started chan struct{}
	failure string
	calls   int
}

func (s *retryStore) GetMany(ctx context.Context, ids []string) ([]*storage.AdministrationEvent, []int, error) {
	s.calls++
	if s.failure == "read" {
		s.failure = ""
		close(s.started)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	var found []*storage.AdministrationEvent
	for _, id := range ids {
		if e := s.stored[id]; e != nil {
			found = append(found, e.CloneVT())
		}
	}
	return found, nil, nil
}
func (s *retryStore) UpsertMany(ctx context.Context, updates []*storage.AdministrationEvent) error {
	s.calls++
	if s.failure != "write" {
		for _, e := range updates {
			s.stored[e.GetId()] = e.CloneVT()
		}
	}
	if s.failure != "" {
		s.failure = ""
		close(s.started)
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}
