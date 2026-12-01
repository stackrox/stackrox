package reporter

import (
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

func newTestReporter(t *testing.T, ds healthDS.DataStore) *DatastoreBasedIntegrationHealthReporter {
	t.Helper()
	return &DatastoreBasedIntegrationHealthReporter{
		healthUpdates:        make(chan *storage.IntegrationHealth, 5),
		healthRemoval:        make(chan string, 5),
		stopSig:              concurrency.NewSignal(),
		latestDBTimestampMap: make(map[string]*time.Time),
		integrationDS:        ds,
	}
}

func newHealth(status storage.IntegrationHealth_Status, lastTimestamp time.Time) *storage.IntegrationHealth {
	return &storage.IntegrationHealth{
		Id:            testIntegrationID,
		Name:          "integration",
		Status:        status,
		LastTimestamp: protocompat.ConvertTimeToTimestampOrNil(&lastTimestamp),
	}
}

func TestProcessIntegrationHealthUpdate(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	earlier := now.Add(-time.Minute)

	testCases := map[string]struct {
		health         *storage.IntegrationHealth
		existingDBTime *time.Time
		setupMocks     func(*mocks.MockDataStore)
		wantDBTime     *time.Time
	}{
		"initial registration upserts and records the timestamp": {
			health: newHealth(storage.IntegrationHealth_UNINITIALIZED, now),
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantDBTime: &now,
		},
		"failed initial registration keeps the timestamp retryable": {
			health: newHealth(storage.IntegrationHealth_UNINITIALIZED, now),
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Return(errors.New("db unavailable"))
			},
			wantDBTime: nil,
		},
		"present row update upserts and records the timestamp": {
			health:         newHealth(storage.IntegrationHealth_HEALTHY, now),
			existingDBTime: &earlier,
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().Exists(gomock.Any(), testIntegrationID).Return(true, nil)
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantDBTime: &now,
		},
		"missing row update is a no-op": {
			health:         newHealth(storage.IntegrationHealth_HEALTHY, now),
			existingDBTime: &earlier,
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().Exists(gomock.Any(), testIntegrationID).Return(false, nil)
			},
			wantDBTime: &earlier,
		},
		"existence check failure does not advance the timestamp": {
			health:         newHealth(storage.IntegrationHealth_HEALTHY, now),
			existingDBTime: &earlier,
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().Exists(gomock.Any(), testIntegrationID).Return(false, errors.New("read failed"))
			},
			wantDBTime: &earlier,
		},
		"failed update does not advance the timestamp": {
			health:         newHealth(storage.IntegrationHealth_HEALTHY, now),
			existingDBTime: &earlier,
			setupMocks: func(ds *mocks.MockDataStore) {
				ds.EXPECT().Exists(gomock.Any(), testIntegrationID).Return(true, nil)
				ds.EXPECT().UpsertIntegrationHealth(gomock.Any(), gomock.Any()).Return(errors.New("write failed"))
			},
			wantDBTime: &earlier,
		},
		"stale update is ignored without a database call": {
			health:         newHealth(storage.IntegrationHealth_HEALTHY, earlier),
			existingDBTime: &now,
			setupMocks:     func(*mocks.MockDataStore) {},
			wantDBTime:     &now,
		},
	}

	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDS := mocks.NewMockDataStore(ctrl)
			testCase.setupMocks(mockDS)

			reporter := newTestReporter(t, mockDS)
			if testCase.existingDBTime != nil {
				reporter.latestDBTimestampMap[testIntegrationID] = testCase.existingDBTime
			}

			reporter.processIntegrationHealthUpdate(testCase.health)

			got := reporter.latestDBTimestampMap[testIntegrationID]
			if testCase.wantDBTime == nil {
				assert.Nil(t, got)
			} else {
				require.NotNil(t, got)
				assert.True(t, testCase.wantDBTime.Equal(*got), "want %v, got %v", *testCase.wantDBTime, *got)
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
			mockDS.EXPECT().Exists(gomock.Any(), testIntegrationID).Return(testCase.existsReturn, testCase.existsErr)

			reporter := newTestReporter(t, mockDS)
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
