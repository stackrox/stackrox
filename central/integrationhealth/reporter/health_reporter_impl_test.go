package reporter

import (
	"context"
	"testing"
	"time"

	"github.com/pkg/errors"
	healthDS "github.com/stackrox/rox/central/integrationhealth/datastore"
	"github.com/stackrox/rox/central/integrationhealth/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const testIntegrationID = "integration-id"

func newHealth(status storage.IntegrationHealth_Status, lastTimestamp time.Time) *storage.IntegrationHealth {
	return &storage.IntegrationHealth{
		Id:            testIntegrationID,
		Name:          "integration",
		Status:        status,
		LastTimestamp: protocompat.ConvertTimeToTimestampOrNil(&lastTimestamp),
	}
}

func existsCall(calls chan<- struct{}, exists bool, err error) func(context.Context, string) (bool, error) {
	return func(context.Context, string) (bool, error) {
		calls <- struct{}{}
		return exists, err
	}
}

func upsertCall(calls chan<- struct{}, err error) func(context.Context, *storage.IntegrationHealth) error {
	return func(context.Context, *storage.IntegrationHealth) error {
		calls <- struct{}{}
		return err
	}
}

// TestProcessIntegrationHealthUpdates verifies timestamp bookkeeping through the reporter's
// queued update path: the in-memory timestamp only advances after a successful write, so failed
// updates are retried rather than suppressed by the ordering check.
func TestProcessIntegrationHealthUpdates(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	earlier := now.Add(-time.Minute)

	testCases := map[string]struct {
		updates    []*storage.IntegrationHealth
		setupMocks func(*mocks.MockDataStore, chan<- struct{})
		wantCalls  int
	}{
		"failed update is retried by an older update": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_HEALTHY, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).Times(2).
					DoAndReturn(existsCall(calls, true, nil))
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Times(2).
					DoAndReturn(upsertCall(calls, errors.New("write failed")))
			},
			wantCalls: 4,
		},
		"successful update suppresses a stale update": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_HEALTHY, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
				newHealth(storage.IntegrationHealth_HEALTHY, now.Add(time.Minute)),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).Times(2).
					DoAndReturn(existsCall(calls, true, nil))
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Times(2).
					DoAndReturn(upsertCall(calls, nil))
			},
			wantCalls: 4,
		},
		"missing row update does not advance the timestamp": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_HEALTHY, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).Times(2).
					DoAndReturn(existsCall(calls, false, nil))
			},
			wantCalls: 2,
		},
		"existence check failure does not advance the timestamp": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_HEALTHY, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).
					DoAndReturn(existsCall(calls, false, errors.New("read failed")))
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).
					DoAndReturn(existsCall(calls, false, nil))
			},
			wantCalls: 2,
		},
		"failed initial registration is retried by a later update": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_UNINITIALIZED, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).
					DoAndReturn(upsertCall(calls, errors.New("write failed")))
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).
					DoAndReturn(existsCall(calls, false, nil))
			},
			wantCalls: 2,
		},
		"successful initial registration suppresses a stale update": {
			updates: []*storage.IntegrationHealth{
				newHealth(storage.IntegrationHealth_UNINITIALIZED, now),
				newHealth(storage.IntegrationHealth_HEALTHY, earlier),
				newHealth(storage.IntegrationHealth_HEALTHY, now.Add(time.Minute)),
			},
			setupMocks: func(ds *mocks.MockDataStore, calls chan<- struct{}) {
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Times(2).
					DoAndReturn(upsertCall(calls, nil))
				ds.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).
					DoAndReturn(existsCall(calls, true, nil))
			},
			wantCalls: 3,
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDS := mocks.NewMockDataStore(ctrl)
			calls := make(chan struct{}, 16)
			testCase.setupMocks(mockDS, calls)

			reporter := New(mockDS)
			defer reporter.stopSig.Signal()

			for _, update := range testCase.updates {
				reporter.UpdateIntegrationHealthAsync(update)
			}

			for i := 0; i < testCase.wantCalls; i++ {
				select {
				case <-calls:
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for call %d/%d (a skipped or extra call indicates wrong timestamp bookkeeping)", i+1, testCase.wantCalls)
				}
			}
		})
	}
}

func TestRegister(t *testing.T) {
	testCases := map[string]struct {
		existsReturn bool
		existsErr    error
		wantErr      bool
		wantQueued   bool
	}{
		"existing health is left untouched": {
			existsReturn: true,
		},
		"missing health is initialized": {
			existsReturn: false,
			wantQueued:   true,
		},
		"existence error is returned": {
			existsErr: errors.New("read failed"),
			wantErr:   true,
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDS := mocks.NewMockDataStore(ctrl)
			mockDS.EXPECT().IntegrationHealthExists(gomock.Any(), testIntegrationID).
				Return(testCase.existsReturn, testCase.existsErr)

			reporter := &DatastoreBasedIntegrationHealthReporter{
				healthUpdates:        make(chan *storage.IntegrationHealth, 5),
				stopSig:              concurrency.NewSignal(),
				latestDBTimestampMap: make(map[string]*time.Time),
				integrationDS:        mockDS,
			}

			err := reporter.Register(testIntegrationID, "integration", storage.IntegrationHealth_IMAGE_INTEGRATION)
			if testCase.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}

			if testCase.wantQueued {
				require.Len(t, reporter.healthUpdates, 1)
				queued := <-reporter.healthUpdates
				assert.Equal(t, testIntegrationID, queued.GetId())
				assert.Equal(t, storage.IntegrationHealth_UNINITIALIZED, queued.GetStatus())
			} else {
				assert.Empty(t, reporter.healthUpdates)
			}
		})
	}
}

var _ healthDS.DataStore = (*mocks.MockDataStore)(nil)
