package v2

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	notifierMocks "github.com/stackrox/rox/central/notifier/datastore/mocks"
	"github.com/stackrox/rox/central/reports/config/datastore/mocks"
	reportGen "github.com/stackrox/rox/central/reports/scheduler/v2/reportgenerator"
	reportGenMocks "github.com/stackrox/rox/central/reports/scheduler/v2/reportgenerator/mocks"
	snapshotMocks "github.com/stackrox/rox/central/reports/snapshot/datastore/mocks"
	"github.com/stackrox/rox/central/reports/validation"
	collectionMocks "github.com/stackrox/rox/central/resourcecollection/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	identityMocks "github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/sync/semaphore"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gopkg.in/robfig/cron.v2"
)

var (
	acmAccessControlDelegationEnabledCases = map[string]bool{
		"ACM Access control delegation enabled":  true,
		"ACM Access control delegation disabled": false,
	}
)

func TestFindPreviousFireTime(t *testing.T) {
	// Note: robfig/cron.v2 interprets cron specs in the system's local timezone.
	// In production, Central runs in UTC. Tests use time.Local to be portable.
	loc := time.Now().Location()

	var cases = []struct {
		testname     string
		cronSpec     string
		now          time.Time
		expectedTime time.Time
	}{
		{
			testname:     "Daily at 14:30, now is 16:00 same day",
			cronSpec:     "30 14 * * *",
			now:          time.Date(2026, 2, 16, 16, 0, 0, 0, loc),
			expectedTime: time.Date(2026, 2, 16, 14, 30, 0, 0, loc),
		},
		{
			testname:     "Daily at 14:30, now is 10:00 next day - missed yesterday's run",
			cronSpec:     "30 14 * * *",
			now:          time.Date(2026, 2, 17, 10, 0, 0, 0, loc),
			expectedTime: time.Date(2026, 2, 16, 14, 30, 0, 0, loc),
		},
		{
			testname:     "Weekly Monday at 09:00, now is Wednesday",
			cronSpec:     "0 9 * * 1",
			now:          time.Date(2026, 2, 18, 12, 0, 0, 0, loc), // Wednesday
			expectedTime: time.Date(2026, 2, 16, 9, 0, 0, 0, loc),  // Previous Monday
		},
		{
			testname:     "Daily at 00:00, now is 23:59 same day",
			cronSpec:     "0 0 * * *",
			now:          time.Date(2026, 2, 16, 23, 59, 0, 0, loc),
			expectedTime: time.Date(2026, 2, 16, 0, 0, 0, 0, loc),
		},
		{
			testname:     "Daily at 23:59, now is 00:01 next day",
			cronSpec:     "59 23 * * *",
			now:          time.Date(2026, 2, 17, 0, 1, 0, 0, loc),
			expectedTime: time.Date(2026, 2, 16, 23, 59, 0, 0, loc),
		},
	}

	for _, c := range cases {
		t.Run(c.testname, func(t *testing.T) {
			schedule, err := cron.Parse(c.cronSpec)
			assert.NoError(t, err)

			previousFire := findPreviousFireTime(schedule, c.now)
			assert.Equal(t, c.expectedTime, previousFire)
		})
	}
}

func TestFindPreviousFireTimeReturnsZeroWhenNoFireInWindow(t *testing.T) {
	// Monthly on the 15th at 10:00, now is Jan 16.
	// The lookback window is 32 days, starting from Dec 15.
	// Dec 15 at 10:00 is the only fire in that window, so it should be found.
	// But if the schedule fires only on Feb 29 (leap year), and now is Jan 1,
	// there may be no fire in the 32-day window. Use a far-future date to simulate.
	loc := time.Now().Location()
	schedule, err := cron.Parse("0 10 29 2 *") // Only Feb 29
	assert.NoError(t, err)

	// Now is March 1, 2027 (non-leap year). Feb 29 doesn't exist, so no fire in window.
	previousFire := findPreviousFireTime(schedule, time.Date(2027, 3, 1, 0, 0, 0, 0, loc))
	assert.True(t, previousFire.IsZero(), "Expected zero time when no fire exists in lookback window")
}

func TestQueueScheduledReportsSkipsEmptyResourceScope(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockReportConfigDS := mocks.NewMockDataStore(ctrl)

	weeklySchedule := &storage.Schedule{
		IntervalType: storage.Schedule_WEEKLY,
		Interval: &storage.Schedule_DaysOfWeek_{
			DaysOfWeek: &storage.Schedule_DaysOfWeek{
				Days: []int32{1},
			},
		},
	}

	validCollectionScope := &storage.ReportConfiguration{
		Id:   "config-with-collection",
		Name: "Valid Collection Config",
		Type: storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_CollectionId{CollectionId: "collection-1"},
		},
		Schedule: weeklySchedule,
	}
	validEntityScope := &storage.ReportConfiguration{
		Id:   "config-with-entity-scope",
		Name: "Valid Entity Scope Config",
		Type: storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_EntityScope{
				EntityScope: &storage.EntityScope{
					Rules: []*storage.EntityScopeRule{
						{
							Entity: storage.EntityType_ENTITY_TYPE_NAMESPACE,
							Field:  storage.EntityField_FIELD_NAME,
							Values: []*storage.RuleValue{{Value: "production"}},
						},
					},
				},
			},
		},
		Schedule: weeklySchedule,
	}
	emptyResourceScope := &storage.ReportConfiguration{
		Id:            "config-empty-scope",
		Name:          "Empty Scope Config (downgrade scenario)",
		Type:          storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{},
		Schedule:      weeklySchedule,
	}
	nilResourceScope := &storage.ReportConfiguration{
		Id:            "config-nil-scope",
		Name:          "Nil Scope Config",
		Type:          storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: nil,
		Schedule:      weeklySchedule,
	}

	mockReportConfigDS.EXPECT().
		GetReportConfigurations(gomock.Any(), gomock.Any()).
		Return([]*storage.ReportConfiguration{
			validCollectionScope,
			validEntityScope,
			emptyResourceScope,
			nilResourceScope,
		}, nil)

	cronScheduler := cron.New()
	cronScheduler.Start()
	defer cronScheduler.Stop()

	s := newSchedulerImpl(mockReportConfigDS, nil, nil, nil, nil, nil, nil, cronScheduler)
	s.queueScheduledReports()

	// Only the two valid configs should have been scheduled
	assert.Len(t, s.reportConfigToEntryIDs, 2)
	assert.Contains(t, s.reportConfigToEntryIDs, "config-with-collection")
	assert.Contains(t, s.reportConfigToEntryIDs, "config-with-entity-scope")
	assert.NotContains(t, s.reportConfigToEntryIDs, "config-empty-scope")
	assert.NotContains(t, s.reportConfigToEntryIDs, "config-nil-scope")
}

func TestCancelReportRequestCancelsRunningReport(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockReportGen := reportGenMocks.NewMockReportGenerator(ctrl)

	cronScheduler := cron.New()
	cronScheduler.Start()
	defer cronScheduler.Stop()

	s := newSchedulerImpl(nil, nil, nil, nil, mockReportGen, nil, nil, cronScheduler)
	imageQueue := s.queueByType[storage.ReportSnapshot_VULNERABILITY]

	started := make(chan struct{})
	done := make(chan struct{})
	var capturedCtx context.Context

	mockReportGen.EXPECT().ProcessReportRequest(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, req *reportGen.ReportRequest) {
			capturedCtx = ctx
			close(started)
			<-done
		},
	)

	req := &reportGen.ReportRequest{
		ReportSnapshot: &storage.ReportSnapshot{
			ReportId:              "running-report-id",
			ReportConfigurationId: "test-config-id",
			Type:                  storage.ReportSnapshot_VULNERABILITY,
			ReportStatus: &storage.ReportStatus{
				RunState: storage.ReportStatus_WAITING,
			},
		},
	}

	// Acquire the semaphore since runSingleReport releases it
	err := s.concurrencySema.Acquire(context.Background(), 1)
	assert.NoError(t, err)

	go s.runSingleReport(imageQueue, mockReportGen, req)
	<-started

	// Report is not in queue (it's running), so CancelReportRequest should cancel the running context
	cancelled, cancelErr := s.CancelReportRequest(context.Background(), "running-report-id")
	assert.NoError(t, cancelErr)
	assert.True(t, cancelled)

	assert.Error(t, capturedCtx.Err())
	assert.ErrorIs(t, context.Cause(capturedCtx), reportGen.ErrUserCancelled)

	close(done)
}

func TestCancelReportRequestReturnsFalseForUnknownReport(t *testing.T) {
	cronScheduler := cron.New()
	cronScheduler.Start()
	defer cronScheduler.Stop()

	s := newSchedulerImpl(nil, nil, nil, nil, nil, nil, nil, cronScheduler)

	cancelled, err := s.CancelReportRequest(context.Background(), "nonexistent-id")
	assert.NoError(t, err)
	assert.False(t, cancelled)
}

func TestQueuePendingReports(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockSnapshotStore := snapshotMocks.NewMockDataStore(ctrl)
	mockReportConfigDS := mocks.NewMockDataStore(ctrl)
	mockCollectionDS := collectionMocks.NewMockDataStore(ctrl)

	viewBasedSnap := &storage.ReportSnapshot{
		ReportId: "view-based-report-1",
		Name:     "View Based Report",
		Type:     storage.ReportSnapshot_VULNERABILITY,
		ReportStatus: &storage.ReportStatus{
			RunState:          storage.ReportStatus_PREPARING,
			ReportRequestType: storage.ReportStatus_VIEW_BASED,
		},
		Filter: &storage.ReportSnapshot_ViewBasedVulnReportFilters{
			ViewBasedVulnReportFilters: &storage.ViewBasedVulnerabilityReportFilters{
				Query: "CVE Type:IMAGE_CVE",
			},
		},
		Requester: &storage.SlimUser{Id: "user-1", Name: "user-1"},
	}

	configBasedSnap := &storage.ReportSnapshot{
		ReportId:              "config-based-report-1",
		ReportConfigurationId: "config-1",
		Name:                  "Config Based Report",
		Type:                  storage.ReportSnapshot_VULNERABILITY,
		ReportStatus: &storage.ReportStatus{
			RunState:          storage.ReportStatus_WAITING,
			ReportRequestType: storage.ReportStatus_ON_DEMAND,
		},
		Filter: &storage.ReportSnapshot_VulnReportFilters{
			VulnReportFilters: &storage.VulnerabilityReportFilters{},
		},
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_CollectionId{CollectionId: "collection-1"},
		},
		Collection: &storage.CollectionSnapshot{Id: "collection-1", Name: "collection-1"},
		Requester:  &storage.SlimUser{Id: "user-2", Name: "user-2"},
	}

	mockSnapshotStore.EXPECT().
		SearchReportSnapshots(gomock.Any(), gomock.Any()).
		Return([]*storage.ReportSnapshot{viewBasedSnap, configBasedSnap}, nil)

	// View-based report should NOT trigger a config lookup.
	// Config-based report should trigger a config lookup.
	mockReportConfigDS.EXPECT().
		Exists(gomock.Any(), "config-1").
		Return(true, nil)

	mockCollectionDS.EXPECT().
		Get(gomock.Any(), "collection-1").
		Return(&storage.ResourceCollection{Id: "collection-1"}, true, nil)

	// Both should be updated via resubmission.
	mockSnapshotStore.EXPECT().UpdateReportSnapshot(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	cronScheduler := cron.New()
	cronScheduler.Start()
	defer cronScheduler.Stop()

	s := newSchedulerImpl(mockReportConfigDS, mockSnapshotStore, mockCollectionDS, nil, nil, nil, nil, cronScheduler)
	s.isStarted.Store(true)
	s.queuePendingReports()

	assert.Equal(t, 2, s.queues[0].queue.Len())
}

func TestCancelReportRequestUpdatesWaitingReportToFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockSnapshotStore := snapshotMocks.NewMockDataStore(ctrl)

	cronScheduler := cron.New()
	cronScheduler.Start()
	defer cronScheduler.Stop()

	s := newSchedulerImpl(nil, mockSnapshotStore, nil, nil, nil, nil, nil, cronScheduler)
	imageQueue := s.queueByType[storage.ReportSnapshot_VULNERABILITY]

	req := &reportGen.ReportRequest{
		ReportSnapshot: &storage.ReportSnapshot{
			ReportId:              "waiting-report-id",
			ReportConfigurationId: "test-config-id",
			Name:                  "test-report",
			Type:                  storage.ReportSnapshot_VULNERABILITY,
			ReportStatus: &storage.ReportStatus{
				RunState: storage.ReportStatus_WAITING,
			},
		},
	}
	imageQueue.Enqueue(req)

	mockSnapshotStore.EXPECT().UpdateReportSnapshot(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, snap *storage.ReportSnapshot) error {
			assert.Equal(t, storage.ReportStatus_FAILURE, snap.GetReportStatus().GetRunState())
			assert.Equal(t, reportGen.ErrUserCancelled.Error(), snap.GetReportStatus().GetErrorMsg())
			assert.NotNil(t, snap.GetReportStatus().GetCompletedAt())
			return nil
		})

	cancelled, err := s.CancelReportRequest(context.Background(), "waiting-report-id")
	assert.NoError(t, err)
	assert.True(t, cancelled)
	assert.Equal(t, 0, imageQueue.Len())
}

func TestSaturatedNodeReportRemainsCancellable(t *testing.T) {
	t.Setenv("ROX_NODE_VULNERABILITY_REPORTS", "true")

	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockSnapshotStore := snapshotMocks.NewMockDataStore(ctrl)
		mockNodeReportGen := reportGenMocks.NewMockReportGenerator(ctrl)

		cronScheduler := cron.New()
		s := newSchedulerImpl(nil, mockSnapshotStore, nil, nil, nil, mockNodeReportGen, nil, cronScheduler)
		s.isStarted.Store(true)
		s.concurrencySema = semaphore.NewWeighted(1)
		require.NoError(t, s.concurrencySema.Acquire(context.Background(), 1))
		defer s.concurrencySema.Release(1)

		nodeQueue := s.queueByType[storage.ReportSnapshot_NODE_VULNERABILITY]
		req := &reportGen.ReportRequest{
			ReportSnapshot: &storage.ReportSnapshot{
				ReportId:              "waiting-node-report-id",
				ReportConfigurationId: "node-config-id",
				Name:                  "waiting-node-report",
				Type:                  storage.ReportSnapshot_NODE_VULNERABILITY,
				ReportStatus: &storage.ReportStatus{
					RunState:          storage.ReportStatus_WAITING,
					ReportRequestType: storage.ReportStatus_ON_DEMAND,
				},
			},
		}
		nodeQueue.Enqueue(req)

		mockSnapshotStore.EXPECT().UpdateReportSnapshot(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, snap *storage.ReportSnapshot) error {
				assert.Equal(t, storage.ReportStatus_FAILURE, snap.GetReportStatus().GetRunState())
				return nil
			})

		s.readyForReports.Signal()
		go s.runReports()
		synctest.Wait()
		assert.Equal(t, 1, nodeQueue.Len())

		cancelled, err := s.CancelReportRequest(context.Background(), req.ReportSnapshot.GetReportId())
		require.NoError(t, err)
		require.True(t, cancelled)
		assert.Equal(t, 0, nodeQueue.Len())

		s.Stop()
	})
}

func TestStopInterruptsReportCapacityWait(t *testing.T) {
	t.Setenv("ROX_NODE_VULNERABILITY_REPORTS", "true")

	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockNodeReportGen := reportGenMocks.NewMockReportGenerator(ctrl)
		cronScheduler := cron.New()
		s := newSchedulerImpl(nil, nil, nil, nil, nil, mockNodeReportGen, nil, cronScheduler)
		s.isStarted.Store(true)
		s.concurrencySema = semaphore.NewWeighted(1)
		require.NoError(t, s.concurrencySema.Acquire(context.Background(), 1))
		defer s.concurrencySema.Release(1)

		nodeQueue := s.queueByType[storage.ReportSnapshot_NODE_VULNERABILITY]
		nodeQueue.Enqueue(&reportGen.ReportRequest{
			ReportSnapshot: &storage.ReportSnapshot{
				ReportId: "waiting-node-report-id",
				Type:     storage.ReportSnapshot_NODE_VULNERABILITY,
				ReportStatus: &storage.ReportStatus{
					ReportRequestType: storage.ReportStatus_ON_DEMAND,
				},
			},
		})
		s.readyForReports.Signal()
		go s.runReports()
		synctest.Wait()
		assert.Equal(t, 1, nodeQueue.Len())

		s.Stop()
		assert.Equal(t, 1, nodeQueue.Len())
	})
}

func TestStoppingSchedulerDoesNotCancelOtherInstance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := newSchedulerImpl(nil, nil, nil, nil, nil, nil, nil, cron.New())
		second := newSchedulerImpl(nil, nil, nil, nil, nil, nil, nil, cron.New())
		defer second.stopCancel()
		first.isStarted.Store(true)
		go first.runReports()
		synctest.Wait()
		first.Stop()
		assert.ErrorIs(t, first.stopCtx.Err(), context.Canceled)
		assert.NoError(t, second.stopCtx.Err())
	})
}

// reportConfigForClosureTests returns a fully valid vulnerability report configuration
// used by the reportClosure tests below.
func reportConfigForClosureTests() *storage.ReportConfiguration {
	return &storage.ReportConfiguration{
		Id:   "report-config-1",
		Name: "Weekly Image CVE Report",
		Type: storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_CollectionId{CollectionId: "collection-1"},
		},
		Filter: &storage.ReportConfiguration_VulnReportFilters{
			VulnReportFilters: &storage.VulnerabilityReportFilters{
				Fixability: storage.VulnerabilityReportFilters_BOTH,
			},
		},
		Notifiers: []*storage.NotifierConfiguration{
			{
				NotifierConfig: &storage.NotifierConfiguration_EmailConfig{
					EmailConfig: &storage.EmailNotifierConfiguration{
						NotifierId:   "notifier-1",
						MailingLists: []string{"security@example.com"},
					},
				},
				Ref: &storage.NotifierConfiguration_Id{Id: "notifier-1"},
			},
		},
		Creator: &storage.SlimUser{Id: "creator-user-id", Name: "Report Creator"},
	}
}

var (
	collectionOne = &storage.ResourceCollection{Id: "collection-1", Name: "Collection One"}

	collectionSnapshotOne = &storage.CollectionSnapshot{Id: "collection-1", Name: "Collection One"}

	notifierOne = &storage.Notifier{Id: "notifier-1", Name: "Email Notifier"}
)

// testUtilContainer is a helper for testing, which contains a scheduler,
// the associated store mocks, and a placeholder for a report snapshot.
type testUtilContainer struct {
	reportConfigDS *mocks.MockDataStore
	snapshotStore  *snapshotMocks.MockDataStore
	collectionDS   *collectionMocks.MockDataStore
	notifierDS     *notifierMocks.MockDataStore

	mockCtrl      *gomock.Controller
	cronScheduler *cron.Cron
	scheduler     *scheduler

	persistedSnapshot *storage.ReportSnapshot
}

// setupTestScheduler instantiates a scheduler, along with a mock controller, the stores and the validator
// it needs.
func setupTestScheduler(t *testing.T) *testUtilContainer {
	result := &testUtilContainer{}

	result.mockCtrl = gomock.NewController(t)
	result.reportConfigDS = mocks.NewMockDataStore(result.mockCtrl)
	result.snapshotStore = snapshotMocks.NewMockDataStore(result.mockCtrl)
	result.collectionDS = collectionMocks.NewMockDataStore(result.mockCtrl)
	result.notifierDS = notifierMocks.NewMockDataStore(result.mockCtrl)

	result.cronScheduler = cron.New()
	result.cronScheduler.Start()

	validator := validation.New(result.reportConfigDS, result.snapshotStore, result.collectionDS, result.notifierDS)
	result.scheduler = newSchedulerImpl(
		result.reportConfigDS,
		result.snapshotStore,
		result.collectionDS,
		result.notifierDS,
		nil,
		nil,
		validator,
		result.cronScheduler,
	)
	result.scheduler.isStarted.Store(true)

	return result
}

func (c *testUtilContainer) setupMocks(
	reportConfigMapping map[string]*storage.ReportConfiguration,
	collectionMapping map[string]*storage.ResourceCollection,
	notifierKeys []string,
	notifierValues []*storage.Notifier,
) {
	for k, v := range reportConfigMapping {
		c.reportConfigDS.EXPECT().
			GetReportConfiguration(gomock.Any(), k).
			Return(v, true, nil)
	}
	for k, v := range collectionMapping {
		c.collectionDS.EXPECT().
			Get(gomock.Any(), k).
			Return(v, true, nil)
	}
	c.notifierDS.EXPECT().
		GetManyNotifiers(gomock.Any(), notifierKeys).
		Return(notifierValues, nil)
}

func TestReportClosureSubmitsScheduledReport(t *testing.T) {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		t.Run(name, func(it *testing.T) {
			if acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			testUtils := setupTestScheduler(it)
			defer testUtils.cronScheduler.Stop()

			config := reportConfigForClosureTests()

			testUtils.setupMocks(
				map[string]*storage.ReportConfiguration{"report-config-1": config},
				map[string]*storage.ResourceCollection{"collection-1": collectionOne},
				[]string{"notifier-1"}, []*storage.Notifier{notifierOne},
			)

			testUtils.snapshotStore.EXPECT().
				AddReportSnapshot(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, snapshot *storage.ReportSnapshot) (string, error) {
					testUtils.persistedSnapshot = snapshot
					return "generated-report-id", nil
				})

			testUtils.scheduler.reportClosure(config)()

			// The report request produced by the closure must have been persisted and enqueued.
			assert.Equal(it, 1, testUtils.scheduler.queues[0].queue.Len())
			persistedSnapshot := testUtils.persistedSnapshot
			require.NotNil(it, persistedSnapshot)

			assert.Equal(it, "report-config-1", persistedSnapshot.GetReportConfigurationId())
			assert.Equal(it, storage.ReportSnapshot_VULNERABILITY, persistedSnapshot.GetType())
			protoassert.Equal(it, collectionSnapshotOne, persistedSnapshot.GetCollection())
			assert.Equal(it, "generated-report-id", persistedSnapshot.GetReportId())

			reportStatus := persistedSnapshot.GetReportStatus()
			assert.Equal(it, storage.ReportStatus_WAITING, reportStatus.GetRunState())
			assert.Equal(it, storage.ReportStatus_SCHEDULED, reportStatus.GetReportRequestType())
			assert.Equal(it, storage.ReportStatus_EMAIL, reportStatus.GetReportNotificationMethod())

			// The closure passes a nil requester identity (scheduled reports have no
			// requesting user), so the requester falls back to the report config creator
			// and generateReportSnapshot must not call common.ExtractAccessScopeRules.
			protoassert.Equal(it, config.GetCreator(), persistedSnapshot.GetRequester())
			require.NotNil(it, persistedSnapshot.GetVulnReportFilters())
			assert.Empty(it, persistedSnapshot.GetVulnReportFilters().GetAccessScopeRules())
		})
	}
}

func TestReportClosureWithMissingConfigDoesNotSubmitReport(t *testing.T) {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		t.Run(name, func(it *testing.T) {
			if acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			testUtils := setupTestScheduler(it)
			defer testUtils.cronScheduler.Stop()

			missingConfig := &storage.ReportConfiguration{
				Id:   "missing-config",
				Name: "Missing Config",
				Type: storage.ReportConfiguration_VULNERABILITY,
			}

			testUtils.reportConfigDS.EXPECT().
				GetReportConfiguration(gomock.Any(), "missing-config").
				Return(nil, false, nil)

			// The closure only logs validation errors; it must not panic and must not
			// submit anything (SubmitReportRequest rejects the nil report request).
			testUtils.scheduler.reportClosure(missingConfig)()

			assert.Equal(it, 0, testUtils.scheduler.queues[0].queue.Len())
		})
	}
}

var testAccessScope = &storage.SimpleAccessScope{
	Id: "custom-access-scope",
	Rules: &storage.SimpleAccessScope_Rules{
		IncludedClusterIds: []string{"cluster-a"},
	},
}

func getOnDemandIdentity(mockCtrl *gomock.Controller) authn.Identity {
	role := permissionsMocks.NewMockResolvedRole(mockCtrl)
	role.EXPECT().GetAccessScope().Return(testAccessScope).Times(1)

	identity := identityMocks.NewMockIdentity(mockCtrl)
	identity.EXPECT().UID().Return("on-demand-user").AnyTimes()
	identity.EXPECT().FullName().Return("On Demand User").AnyTimes()
	identity.EXPECT().FriendlyName().Return("on-demand-user").AnyTimes()
	identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)

	return identity
}

// TestReportClosureValidatorOnDemandExtractsAccessScopeRules exercises the only
// path from the scheduler's validator into common.ExtractAccessScopeRules:
// reportClosure always requests SCHEDULED reports with a nil identity, for which
// generateReportSnapshot skips ExtractAccessScopeRules. The ON_DEMAND request
// type, submitted via the API handlers, is what triggers the extraction for both
// vulnerability and node vulnerability report filters.
func TestReportClosureValidatorOnDemandExtractsAccessScopeRules(t *testing.T) {
	nodeConfig := &storage.ReportConfiguration{
		Id:   "node-report-config-1",
		Name: "Node CVE Report",
		Type: storage.ReportConfiguration_NODE_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_EntityScope{
				EntityScope: &storage.EntityScope{
					Rules: []*storage.EntityScopeRule{
						{
							Entity: storage.EntityType_ENTITY_TYPE_CLUSTER,
							Field:  storage.EntityField_FIELD_NAME,
							Values: []*storage.RuleValue{{Value: "cluster-a"}},
						},
					},
				},
			},
		},
		Filter: &storage.ReportConfiguration_NodeVulnReportFilters{
			NodeVulnReportFilters: &storage.NodeVulnerabilityReportFilters{},
		},
		Notifiers: []*storage.NotifierConfiguration{
			{
				NotifierConfig: &storage.NotifierConfiguration_EmailConfig{
					EmailConfig: &storage.EmailNotifierConfiguration{
						NotifierId:   "notifier-1",
						MailingLists: []string{"security@example.com"},
					},
				},
				Ref: &storage.NotifierConfiguration_Id{Id: "notifier-1"},
			},
		},
		Creator: &storage.SlimUser{Id: "creator-user-id", Name: "Report Creator"},
	}

	cases := map[string]struct {
		config *storage.ReportConfiguration
		// getAccessScopeRules returns the access scope rules carried by the
		// generated snapshot's report filters.
		getAccessScopeRules func(snap *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules
	}{
		"vulnerability report": {
			config: reportConfigForClosureTests(),
			getAccessScopeRules: func(snap *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules {
				return snap.GetVulnReportFilters().GetAccessScopeRules()
			},
		},
		"node vulnerability report": {
			config: nodeConfig,
			getAccessScopeRules: func(snap *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules {
				return snap.GetNodeVulnReportFilters().GetAccessScopeRules()
			},
		},
	}

	for name, c := range cases {
		t.Run(name, func(it *testing.T) {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(subCaseName, func(iit *testing.T) {
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					testUtils := setupTestScheduler(iit)
					defer testUtils.cronScheduler.Stop()

					collectionMapping := make(map[string]*storage.ResourceCollection)
					if collectionID := c.config.GetResourceScope().GetCollectionId(); collectionID != "" {
						collectionMapping[collectionID] = collectionOne
					}
					testUtils.setupMocks(
						map[string]*storage.ReportConfiguration{c.config.GetId(): c.config},
						collectionMapping,
						[]string{"notifier-1"}, []*storage.Notifier{notifierOne},
					)

					identity := getOnDemandIdentity(testUtils.mockCtrl)

					ctx := iit.Context()
					if acmAccessControlDelegationEnabled {
						// Note: the on-demand identity limits to one call to its Roles method
						// This also ensures the roles are retrieves from the context instead
						// of the identity in the refactor case (the one call from identity
						// is consumed in the role transfer to the context).
						ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
					}
					reportReq, err := testUtils.scheduler.validator.ValidateAndGenerateReportRequest(ctx,
						c.config.GetId(), storage.ReportStatus_EMAIL, storage.ReportStatus_ON_DEMAND, identity)
					require.NoError(iit, err)
					require.NotNil(iit, reportReq)

					snapshot := reportReq.ReportSnapshot
					// On-demand reports are attributed to the requesting identity...
					assert.Equal(iit, "on-demand-user", snapshot.GetRequester().GetId())
					assert.Equal(iit, "On Demand User", snapshot.GetRequester().GetName())
					assert.Equal(iit, storage.ReportStatus_ON_DEMAND, snapshot.GetReportStatus().GetReportRequestType())
					// ...and carry the access scope rules extracted from that identity's roles.
					protoassert.SlicesEqual(iit,
						[]*storage.SimpleAccessScope_Rules{testAccessScope.GetRules()},
						c.getAccessScopeRules(snapshot),
					)
				})
			}
		})
	}
}

// TestRecoverMissedSchedulesRecoversMissedScheduledReport exercises the recovery
// branch of recoverMissedSchedules: when the most recent scheduled snapshot for a
// report config was queued before the schedule's previous fire time, the missed
// run is recovered by going through the validator's
// ValidateAndGenerateReportRequest and submitting a new report request.
func TestRecoverMissedSchedulesRecoversMissedScheduledReport(t *testing.T) {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		t.Run(name, func(it *testing.T) {
			if acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			// recoverMissedSchedules is gated on this env var; pin it so the test does
			// not depend on the registered default.
			it.Setenv("ROX_REPORT_MISSED_SCHEDULE_RECOVERY", "true")

			testUtils := setupTestScheduler(it)
			defer testUtils.cronScheduler.Stop()

			config := reportConfigForClosureTests()
			// Daily at 00:00, so the previous fire time is at most ~24h in the past.
			config.Schedule = &storage.Schedule{
				IntervalType: storage.Schedule_DAILY,
				Hour:         0,
				Minute:       0,
			}

			// The most recent scheduled snapshot completed but was queued three days
			// ago, i.e. before the previous fire time: the schedule was missed.
			lastSnapshot := &storage.ReportSnapshot{
				ReportId:              "last-report-id",
				ReportConfigurationId: config.GetId(),
				Type:                  storage.ReportSnapshot_VULNERABILITY,
				ReportStatus: &storage.ReportStatus{
					RunState:          storage.ReportStatus_GENERATED,
					ReportRequestType: storage.ReportStatus_SCHEDULED,
					QueuedAt:          timestamppb.New(time.Now().Add(-72 * time.Hour)),
				},
			}

			testUtils.reportConfigDS.EXPECT().
				GetReportConfigurations(gomock.Any(), gomock.Any()).
				Return([]*storage.ReportConfiguration{config}, nil)
			testUtils.snapshotStore.EXPECT().
				SearchReportSnapshots(gomock.Any(), gomock.Any()).
				Return([]*storage.ReportSnapshot{lastSnapshot}, nil)

			// The recovery path runs through the real validator, backed by mock data stores.
			testUtils.setupMocks(
				map[string]*storage.ReportConfiguration{"report-config-1": config},
				map[string]*storage.ResourceCollection{"collection-1": collectionOne},
				[]string{"notifier-1"}, []*storage.Notifier{notifierOne},
			)

			testUtils.snapshotStore.EXPECT().
				AddReportSnapshot(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, snapshot *storage.ReportSnapshot) (string, error) {
					testUtils.persistedSnapshot = snapshot
					return "recovered-report-id", nil
				})

			testUtils.scheduler.recoverMissedSchedules()

			// The missed run must have been recovered: a new snapshot was persisted and enqueued.
			assert.Equal(it, 1, testUtils.scheduler.queues[0].queue.Len())
			recoveredSnapshot := testUtils.persistedSnapshot
			require.NotNil(it, recoveredSnapshot)

			assert.Equal(it, "report-config-1", recoveredSnapshot.GetReportConfigurationId())
			assert.Equal(it, "recovered-report-id", recoveredSnapshot.GetReportId())
			assert.Equal(it, storage.ReportSnapshot_VULNERABILITY, recoveredSnapshot.GetType())
			reportStatus := recoveredSnapshot.GetReportStatus()
			assert.Equal(it, storage.ReportStatus_WAITING, reportStatus.GetRunState())
			assert.Equal(it, storage.ReportStatus_SCHEDULED, reportStatus.GetReportRequestType())
			assert.Equal(it, storage.ReportStatus_EMAIL, reportStatus.GetReportNotificationMethod())
		})
	}
}
