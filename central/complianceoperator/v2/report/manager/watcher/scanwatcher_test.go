package watcher

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pkg/errors"
	checkResultsMocks "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/datastore/mocks"
	coIntegrationMocks "github.com/stackrox/rox/central/complianceoperator/v2/integration/datastore/mocks"
	snapshotMocks "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore/mocks"
	scanConfigMocks "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore/mocks"
	"github.com/stackrox/rox/central/complianceoperator/v2/scans/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/queue"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	testDBAccess = sac.WithAllAccess(context.Background())
)

type testEvent func(*testing.T, ScanWatcher)

func handleScan(id string, startTime *protocompat.Timestamp) func(*testing.T, ScanWatcher) {
	return func(t *testing.T, scanWatcher ScanWatcher) {
		err := scanWatcher.PushScan(&storage.ComplianceOperatorScanV2{
			Id:              id,
			LastStartedTime: startTime,
		})
		require.NoError(t, err)
	}
}

func handleScanWithAnnotation(id, checkCount string, startTime *protocompat.Timestamp) func(*testing.T, ScanWatcher) {
	return func(t *testing.T, scanWatcher ScanWatcher) {
		err := scanWatcher.PushScan(&storage.ComplianceOperatorScanV2{
			Id:              id,
			Annotations:     map[string]string{CheckCountAnnotationKey: checkCount},
			LastStartedTime: startTime,
		})
		require.NoError(t, err)
	}
}

func handleScanNotApplicable(id string, startTime *protocompat.Timestamp) func(*testing.T, ScanWatcher) {
	return func(t *testing.T, scanWatcher ScanWatcher) {
		err := scanWatcher.PushScan(&storage.ComplianceOperatorScanV2{
			Id:              id,
			Annotations:     map[string]string{CheckCountAnnotationKey: "0"},
			LastStartedTime: startTime,
			Status: &storage.ScanStatus{
				Phase:  "DONE",
				Result: ScanResultNotApplicable,
			},
		})
		require.NoError(t, err)
	}
}

func handleScanNotApplicableNoAnnotation(id string, startTime *protocompat.Timestamp) func(*testing.T, ScanWatcher) {
	return func(t *testing.T, scanWatcher ScanWatcher) {
		err := scanWatcher.PushScan(&storage.ComplianceOperatorScanV2{
			Id:              id,
			LastStartedTime: startTime,
			Status: &storage.ScanStatus{
				Phase:  "DONE",
				Result: ScanResultNotApplicable,
			},
		})
		require.NoError(t, err)
	}
}

func handleResult(id string, startTime *protocompat.Timestamp) func(*testing.T, ScanWatcher) {
	return func(t *testing.T, scanWatcher ScanWatcher) {
		err := scanWatcher.PushCheckResult(&storage.ComplianceOperatorCheckResultV2{
			CheckId: id,
			Annotations: map[string]string{
				LastScannedAnnotationKey: startTime.AsTime().Format(time.RFC3339Nano),
			},
		})
		require.NoError(t, err)
	}
}

func TestScanWatcher(t *testing.T) {
	timestampNow := protocompat.TimestampNow()
	timeFuture := timestampNow.AsTime().Add(10 * time.Second)
	timestampFuture, err := protocompat.ConvertTimeToTimestampOrError(timeFuture)
	require.NoError(t, err)
	timePast := timestampNow.AsTime().Add(-10 * time.Second)
	timestampPast, err := protocompat.ConvertTimeToTimestampOrError(timePast)
	require.NoError(t, err)

	cases := map[string]struct {
		events          []testEvent
		assertScanID    string
		assertResultIDs []string
	}{
		"scan ready -> result -> result": {
			events: []testEvent{
				handleScanWithAnnotation("id-1", "2", timestampNow),
				handleResult("id-1", timestampNow),
				handleResult("id-2", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"scan -> result -> result -> scan ready": {
			events: []testEvent{
				handleScan("id-1", timestampNow),
				handleResult("id-1", timestampNow),
				handleResult("id-2", timestampNow),
				handleScanWithAnnotation("id-1", "2", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"scan -> result -> scan ready -> result": {
			events: []testEvent{
				handleScan("id-1", timestampNow),
				handleResult("id-1", timestampNow),
				handleScanWithAnnotation("id-1", "2", timestampNow),
				handleResult("id-2", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"result -> result -> scan ready": {
			events: []testEvent{
				handleResult("id-1", timestampNow),
				handleResult("id-2", timestampNow),
				handleScanWithAnnotation("id-1", "2", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"scan -> result -> new scan -> new result -> new result -> scan ready": {
			events: []testEvent{
				handleScan("id-1", timestampNow),
				handleResult("id-1", timestampNow),
				handleScan("id-1", timestampFuture),
				handleResult("id-1", timestampFuture),
				handleResult("id-2", timestampFuture),
				handleScanWithAnnotation("id-1", "2", timestampFuture),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"scan -> result -> new scan -> new result -> new result -> old result -> scan ready": {
			events: []testEvent{
				handleScan("id-1", timestampNow),
				handleResult("id-1", timestampNow),
				handleScan("id-1", timestampFuture),
				handleResult("id-1", timestampFuture),
				handleResult("id-2", timestampFuture),
				handleResult("id-1", timestampPast),
				handleScanWithAnnotation("id-1", "2", timestampFuture),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{"id-1", "id-2"},
		},
		"scan not-applicable with zero check-count annotation": {
			events: []testEvent{
				handleScanNotApplicable("id-1", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{},
		},
		"scan not-applicable without check-count annotation": {
			events: []testEvent{
				handleScanNotApplicableNoAnnotation("id-1", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{},
		},
		"scan -> scan not-applicable (two-step update)": {
			events: []testEvent{
				handleScan("id-1", timestampNow),
				handleScanNotApplicable("id-1", timestampNow),
			},
			assertScanID:    "id-1",
			assertResultIDs: []string{},
		},
	}
	for tName, tCase := range cases {
		t.Run(tName, func(t *testing.T) {
			watcherID := "id"
			ctx := t.Context()
			resultQueue := queue.NewQueue[*ScanWatcherResults]()
			scanWatcher := NewScanWatcher(ctx, ctx, watcherID, resultQueue)
			for _, event := range tCase.events {
				event(t, scanWatcher)
			}
			require.Eventually(t, func() bool {
				return resultQueue.Len() > 0
			}, 200*time.Millisecond, 10*time.Millisecond)
			result := resultQueue.Pull()
			require.NotNil(t, result)
			assert.NoError(t, result.Error)
			assert.Equal(t, tCase.assertScanID, result.Scan.GetId())
			assert.Equal(t, len(tCase.assertResultIDs), len(result.CheckResults))
			for _, checkID := range tCase.assertResultIDs {
				found := false
				for checkResult := range result.CheckResults {
					if checkID == checkResult {
						found = true
						break
					}
				}
				assert.Truef(t, found, "Expected to find %s", checkID)
			}
		})
	}
}

func TestScanWatcherCancel(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	watcherID := "id"
	ctx, cancel := context.WithCancel(context.Background())
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	scanWatcher := NewScanWatcher(ctx, ctx, watcherID, readyTestQueue)
	handleScan("id-1", timeNow)(t, scanWatcher)
	handleResult("id-1", timeNow)(t, scanWatcher)
	cancel()
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	assert.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.ErrorIs(t, result.Error, ErrScanContextCancelled)
}

func TestScanWatcherStop(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	watcherID := "id"
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	scanWatcher := NewScanWatcher(context.Background(), context.Background(), watcherID, readyTestQueue)
	handleScan("id-1", timeNow)(t, scanWatcher)
	handleResult("id-1", timeNow)(t, scanWatcher)
	scanWatcher.Stop(nil)
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	assert.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.ErrorIs(t, result.Error, ErrScanContextCancelled)
}

func TestScanWatcherStopWithError(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	watcherID := "id"
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	scanWatcher := NewScanWatcher(context.Background(), context.Background(), watcherID, readyTestQueue)
	handleScan("id-1", timeNow)(t, scanWatcher)
	handleResult("id-1", timeNow)(t, scanWatcher)
	scanWatcher.Stop(ErrScanRemoved)
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	assert.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.ErrorIs(t, result.Error, ErrScanRemoved)
}

func TestScanWatcherTimeout(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	ctx, cancel := context.WithCancel(context.Background())
	finishedSignal := concurrency.NewSignal()
	timeoutC := make(chan time.Time)
	defer close(timeoutC)
	timeout := &testTimer{
		ch: timeoutC,
	}
	scanWatcher := &scanWatcherImpl{
		ctx:        ctx,
		sensorCtx:  ctx,
		cancel:     cancel,
		timeout:    timeout,
		scanC:      make(chan *storage.ComplianceOperatorScanV2),
		resultC:    make(chan *storage.ComplianceOperatorCheckResultV2),
		stopped:    &finishedSignal,
		readyQueue: readyTestQueue,
		scanResults: &ScanWatcherResults{
			SensorCtx:    ctx,
			WatcherID:    "id",
			CheckResults: set.NewStringSet(),
		},
	}
	go scanWatcher.run()
	handleScan("id-1", timeNow)(t, scanWatcher)
	handleResult("id-1", timeNow)(t, scanWatcher)
	// We signal the timeout
	timeoutC <- time.Now()
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	// We should have a result in the queue with an error
	require.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.Error(t, result.Error)
}

// TestScanWatcherTimeoutResultFirstRecordsScope covers a watcher created from a check result that
// times out before any Scan update arrives. The result that did arrive must leave the run's scope
// (scan ref and start time) on ScanWatcherResults so the manager can still mark prior results stale.
func TestScanWatcherTimeoutResultFirstRecordsScope(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	ctx, cancel := context.WithCancel(context.Background())
	finishedSignal := concurrency.NewSignal()
	timeoutC := make(chan time.Time)
	defer close(timeoutC)
	timeout := &testTimer{
		ch: timeoutC,
	}
	scanWatcher := &scanWatcherImpl{
		ctx:        ctx,
		sensorCtx:  ctx,
		cancel:     cancel,
		timeout:    timeout,
		scanC:      make(chan *storage.ComplianceOperatorScanV2),
		resultC:    make(chan *storage.ComplianceOperatorCheckResultV2),
		stopped:    &finishedSignal,
		readyQueue: readyTestQueue,
		scanResults: &ScanWatcherResults{
			SensorCtx:    ctx,
			WatcherID:    "id",
			CheckResults: set.NewStringSet(),
		},
	}
	go scanWatcher.run()
	// No scan is ever pushed: only a check result carrying the run's scope.
	err := scanWatcher.PushCheckResult(&storage.ComplianceOperatorCheckResultV2{
		CheckId:   "check-1",
		ScanRefId: "ref-1",
		Annotations: map[string]string{
			LastScannedAnnotationKey: timeNow.AsTime().Format(time.RFC3339Nano),
		},
	})
	require.NoError(t, err)
	timeoutC <- time.Now()
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	require.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.ErrorIs(t, result.Error, ErrScanTimeout)
	assert.Nil(t, result.Scan)
	assert.Equal(t, "ref-1", result.Scope.ScanRefID)
	require.NotNil(t, result.Scope.LastStartedTime)
	assert.Equal(t, timeNow.AsTime(), result.Scope.LastStartedTime.AsTime())
}

// TestScanWatcherNewerResultAfterScanUpdatesScope covers M1: after a Scan is recorded, a result for
// a newer run resets the watcher. The recorded scope must advance to the newer run's start time, so
// the manager does not mark stale against the superseded Scan's older start time.
func TestScanWatcherNewerResultAfterScanUpdatesScope(t *testing.T) {
	scanStart := protocompat.TimestampNow()
	newerStart := protocompat.TimestampNow().AsTime().Add(time.Minute)
	readyTestQueue := queue.NewQueue[*ScanWatcherResults]()
	ctx, cancel := context.WithCancel(context.Background())
	finishedSignal := concurrency.NewSignal()
	timeoutC := make(chan time.Time)
	defer close(timeoutC)
	timeout := &testTimer{ch: timeoutC}
	scanWatcher := &scanWatcherImpl{
		ctx:        ctx,
		sensorCtx:  ctx,
		cancel:     cancel,
		timeout:    timeout,
		scanC:      make(chan *storage.ComplianceOperatorScanV2),
		resultC:    make(chan *storage.ComplianceOperatorCheckResultV2),
		stopped:    &finishedSignal,
		readyQueue: readyTestQueue,
		scanResults: &ScanWatcherResults{
			SensorCtx:    ctx,
			WatcherID:    "id",
			CheckResults: set.NewStringSet(),
		},
	}
	go scanWatcher.run()
	// Scan for the current run, then a result for a newer run that resets the watcher.
	handleScanWithAnnotation("scan-1", "5", scanStart)(t, scanWatcher)
	err := scanWatcher.PushCheckResult(&storage.ComplianceOperatorCheckResultV2{
		CheckId:   "check-1",
		ScanRefId: "ref-1",
		Annotations: map[string]string{
			LastScannedAnnotationKey: newerStart.Format(time.RFC3339Nano),
		},
	})
	require.NoError(t, err)
	timeoutC <- time.Now()
	select {
	case <-scanWatcher.Finished().Done():
	case <-time.After(100 * time.Millisecond):
		t.Error("timeout waiting for the watcher to stop")
	}
	require.Equal(t, 1, readyTestQueue.Len())
	result := readyTestQueue.Pull()
	assert.ErrorIs(t, result.Error, ErrScanTimeout)
	// Recorded scope advanced to the newer run, not the Scan's older start time.
	assert.Equal(t, "ref-1", result.Scope.ScanRefID)
	require.NotNil(t, result.Scope.LastStartedTime)
	assert.Equal(t, newerStart, result.Scope.LastStartedTime.AsTime())
	assert.True(t, result.Scope.LastStartedTime.AsTime().After(scanStart.AsTime()))
}

func TestGetIDFromScan(t *testing.T) {
	ctrl := gomock.NewController(t)
	snapshotDS := snapshotMocks.NewMockDataStore(ctrl)
	scanConfigDS := scanConfigMocks.NewMockDataStore(ctrl)
	_, err := GetWatcherIDFromScan(testDBAccess, nil, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	scan := &storage.ComplianceOperatorScanV2{}
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	scan.ClusterId = "cluster-1"
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	scan.Id = "scan-1"
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	assert.Equal(t, ErrComplianceOperatorScanMissingLastStartedFiled, err)
	timeNow := protocompat.TimestampNow()
	scan.LastStartedTime = timeNow
	scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).Times(1).
		Return(nil, errors.New("some error"))
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)

	scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).Times(1).
		Return([]*storage.ComplianceOperatorScanConfigurationV2{}, nil)
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)

	scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).AnyTimes().
		Return(
			[]*storage.ComplianceOperatorScanConfigurationV2{
				{
					Id: "scan-config-id",
				},
			}, nil,
		)
	snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorReportSnapshotV2, error) {
			return nil, errors.New("db error")
		})
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorReportSnapshotV2, error) {
			return []*storage.ComplianceOperatorReportSnapshotV2{
				{
					ReportId: "report-1",
					// A snapshot that already recorded this scan run at the same or a
					// newer start time marks the scan as already handled.
					Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
						{ScanRefId: scan.GetScanRefId(), LastStartedTime: timeNow},
					},
				},
			}, nil
		})
	_, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.Error(t, err)
	assert.Equal(t, ErrScanAlreadyHandled, err)
	snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).Times(2).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorReportSnapshotV2, error) {
			return []*storage.ComplianceOperatorReportSnapshotV2{}, nil
		})
	id, err := GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, nil)
	assert.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%s:%s", scan.GetClusterId(), scan.GetId()), id)
	timeNow = protocompat.TimestampNow()
	id, err = GetWatcherIDFromScan(testDBAccess, scan, snapshotDS, scanConfigDS, timeNow)
	assert.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("%s:%s", scan.GetClusterId(), scan.GetId()), id)
}

func TestGetIDFromResult(t *testing.T) {
	timeNow := protocompat.TimestampNow()
	ctrl := gomock.NewController(t)
	scanDS := mocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotMocks.NewMockDataStore(ctrl)
	scanConfigDS := scanConfigMocks.NewMockDataStore(ctrl)

	snapshotDS.EXPECT().SearchSnapshots(gomock.Any(), gomock.Any()).AnyTimes().
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorReportSnapshotV2, error) {
			return []*storage.ComplianceOperatorReportSnapshotV2{}, nil
		})
	scanConfigDS.EXPECT().GetScanConfigurations(gomock.Any(), gomock.Any()).AnyTimes().
		Return(
			[]*storage.ComplianceOperatorScanConfigurationV2{
				{
					Id: "scan-config-id",
				},
			}, nil,
		)

	_, err := GetWatcherIDFromCheckResult(testDBAccess, nil, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)

	// Error querying the Scan DataStore
	scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorScanV2, error) {
			return nil, errors.New("db error")
		})
	result := &storage.ComplianceOperatorCheckResultV2{}
	_, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)

	// No Scan retrieved
	scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorScanV2, error) {
			return nil, nil
		})
	_, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)

	// Scan retrieved successfully
	scanDS.EXPECT().SearchScans(gomock.Any(), gomock.Any()).Times(5).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceOperatorScanV2, error) {
			return []*storage.ComplianceOperatorScanV2{
				{
					ClusterId:       "cluster-1",
					Id:              "scan-1",
					LastStartedTime: timeNow,
				},
			}, nil
		})
	// Empty annotation
	_, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)

	// Invalid format in the annotation
	result.Annotations = map[string]string{
		LastScannedAnnotationKey: protocompat.TimestampNow().String(),
	}
	_, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)

	// The timestamp is in the past
	result.Annotations = map[string]string{
		LastScannedAnnotationKey: timeNow.AsTime().Add(-10 * time.Second).Format(time.RFC3339Nano),
	}
	_, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.Error(t, err)
	assert.Error(t, ErrComplianceOperatorReceivedOldCheckResult)

	// The timestamp is in the future
	futureTime := timeNow.AsTime().Add(10 * time.Second)
	result.Annotations = map[string]string{
		LastScannedAnnotationKey: futureTime.Format(time.RFC3339Nano),
	}
	id, err := GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.NoError(t, err)
	assert.Equal(t, "cluster-1:scan-1", id)

	// The timestamp is the same
	result.Annotations = map[string]string{
		LastScannedAnnotationKey: timeNow.AsTime().Format(time.RFC3339Nano),
	}
	id, err = GetWatcherIDFromCheckResult(testDBAccess, result, scanDS, snapshotDS, scanConfigDS)
	assert.NoError(t, err)
	assert.Equal(t, "cluster-1:scan-1", id)
}

func TestIsComplianceOperatorHealthy(t *testing.T) {
	clusterID := "cluster-id"
	ctrl := gomock.NewController(t)
	ds := coIntegrationMocks.NewMockDataStore(ctrl)

	// DataStore error
	ds.EXPECT().GetComplianceIntegrationByCluster(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceIntegration, error) {
			return []*storage.ComplianceIntegration{}, ErrComplianceOperatorIntegrationDataStore
		})

	_, err := IsComplianceOperatorHealthy(testDBAccess, clusterID, ds)
	assert.Error(t, err)

	// No integrations retrieved
	ds.EXPECT().GetComplianceIntegrationByCluster(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceIntegration, error) {
			return []*storage.ComplianceIntegration{}, ErrComplianceOperatorIntegrationZeroIntegrations
		})
	_, err = IsComplianceOperatorHealthy(testDBAccess, clusterID, ds)
	assert.Error(t, err)

	// Compliance Operator not installed
	ds.EXPECT().GetComplianceIntegrationByCluster(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceIntegration, error) {
			return []*storage.ComplianceIntegration{
				{
					OperatorInstalled: false,
				},
			}, nil
		})
	_, err = IsComplianceOperatorHealthy(testDBAccess, clusterID, ds)
	assert.Error(t, err)
	assert.Error(t, ErrComplianceOperatorNotInstalled, err)

	// Minimum version error
	ds.EXPECT().GetComplianceIntegrationByCluster(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceIntegration, error) {
			return []*storage.ComplianceIntegration{
				{
					OperatorInstalled: true,
					Version:           "v1.5.0",
				},
			}, nil
		})
	_, err = IsComplianceOperatorHealthy(testDBAccess, clusterID, ds)
	assert.Error(t, err)
	assert.Equal(t, ErrComplianceOperatorVersion, err)

	// Compliance Operator is healthy
	ds.EXPECT().GetComplianceIntegrationByCluster(gomock.Any(), gomock.Any()).Times(1).
		DoAndReturn(func(_, _ any) ([]*storage.ComplianceIntegration, error) {
			return []*storage.ComplianceIntegration{
				{
					OperatorInstalled: true,
					Version:           "v1.6.0",
				},
			}, nil
		})
	_, err = IsComplianceOperatorHealthy(testDBAccess, clusterID, ds)
	assert.NoError(t, err)
}

func TestDeleteOldResults(t *testing.T) {
	ctrl := gomock.NewController(t)
	ds := checkResultsMocks.NewMockDataStore(ctrl)
	timeNow := timestamppb.Now()
	t.Run("nil results should return an error", func(tt *testing.T) {
		assert.Error(tt, DeleteOldResults(context.Background(), nil, ds))
	})
	t.Run("results with error should also delete current CheckResults", func(tt *testing.T) {
		results := &ScanWatcherResults{
			Scope: ScanScope{
				ScanRefID:       "ref-id",
				LastStartedTime: timeNow,
			},
			Error: errors.New("some error"),
		}
		ds.EXPECT().DeleteOldResults(gomock.Any(),
			gomock.Eq(results.Scope.LastStartedTime),
			gomock.Eq(results.Scope.ScanRefID),
			gomock.Eq(true)).Times(1).Return(nil)
		assert.NoError(tt, DeleteOldResults(context.Background(), results, ds))
	})
	t.Run("results with no error should not delete current CheckResults", func(tt *testing.T) {
		results := &ScanWatcherResults{
			Scope: ScanScope{
				ScanRefID:       "ref-id",
				LastStartedTime: timeNow,
			},
		}
		ds.EXPECT().DeleteOldResults(gomock.Any(),
			gomock.Eq(results.Scope.LastStartedTime),
			gomock.Eq(results.Scope.ScanRefID),
			gomock.Eq(false)).Times(1).Return(nil)
		assert.NoError(tt, DeleteOldResults(context.Background(), results, ds))
	})
	t.Run("DataStore error should return an error", func(tt *testing.T) {
		results := &ScanWatcherResults{
			Scope: ScanScope{
				ScanRefID:       "ref-id",
				LastStartedTime: timeNow,
			},
		}
		ds.EXPECT().DeleteOldResults(gomock.Any(),
			gomock.Eq(results.Scope.LastStartedTime),
			gomock.Eq(results.Scope.ScanRefID),
			gomock.Eq(false)).Times(1).Return(errors.New("some error"))
		assert.Error(tt, DeleteOldResults(context.Background(), results, ds))
	})
	t.Run("DataStore success should not return error", func(tt *testing.T) {
		results := &ScanWatcherResults{
			Scope: ScanScope{
				ScanRefID:       "ref-id",
				LastStartedTime: timeNow,
			},
		}
		ds.EXPECT().DeleteOldResults(gomock.Any(),
			gomock.Eq(results.Scope.LastStartedTime),
			gomock.Eq(results.Scope.ScanRefID),
			gomock.Eq(false)).Times(1).Return(nil)
		assert.NoError(tt, DeleteOldResults(context.Background(), results, ds))
	})
}

func TestIsScanNotApplicable(t *testing.T) {
	cases := map[string]struct {
		scan     *storage.ComplianceOperatorScanV2
		expected bool
	}{
		"nil scan": {
			scan:     nil,
			expected: false,
		},
		"nil status": {
			scan:     &storage.ComplianceOperatorScanV2{},
			expected: false,
		},
		"empty result": {
			scan:     &storage.ComplianceOperatorScanV2{Status: &storage.ScanStatus{Result: ""}},
			expected: false,
		},
		"NON-COMPLIANT result": {
			scan:     &storage.ComplianceOperatorScanV2{Status: &storage.ScanStatus{Result: "NON-COMPLIANT"}},
			expected: false,
		},
		"NOT-APPLICABLE result": {
			scan:     &storage.ComplianceOperatorScanV2{Status: &storage.ScanStatus{Result: ScanResultNotApplicable}},
			expected: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.expected, IsScanNotApplicable(tc.scan))
		})
	}
}
