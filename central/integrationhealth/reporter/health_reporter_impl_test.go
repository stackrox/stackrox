package reporter

import (
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/integrationhealth/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const testIntegrationID = "integration-id"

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
