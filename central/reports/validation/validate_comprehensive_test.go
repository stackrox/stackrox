package validation

import (
	"context"
	"testing"

	notifierDSMocks "github.com/stackrox/rox/central/notifier/datastore/mocks"
	reportConfigDSMocks "github.com/stackrox/rox/central/reports/config/datastore/mocks"
	snapshotDSMocks "github.com/stackrox/rox/central/reports/snapshot/datastore/mocks"
	collectionDSMocks "github.com/stackrox/rox/central/resourcecollection/datastore/mocks"
	apiV2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/features"
	authnMocks "github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestValidateReportConfiguration(t *testing.T) {
	t.Setenv(features.VulnerabilityReportsEnhancedFiltering.EnvVar(), "true")
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		config      *apiV2.ReportConfiguration
		setupMocks  func()
		expectError bool
		errContains string
	}{
		"empty name fails": {
			config: &apiV2.ReportConfiguration{
				Name: "",
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "name is empty",
		},
		"scheduled report without notifiers fails": {
			config: &apiV2.ReportConfiguration{
				Name: "Test Report",
				Schedule: &apiV2.ReportSchedule{
					IntervalType: apiV2.ReportSchedule_DAILY,
					Hour:         9,
					Minute:       0,
				},
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "must specify a notifier",
		},
		"missing resource scope fails": {
			config: &apiV2.ReportConfiguration{
				Name: "Test Report",
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "must specify a valid resource scope",
		},
		"valid node report with entity scope": {
			config: &apiV2.ReportConfiguration{
				Name: "Node Report",
				Type: apiV2.ReportConfiguration_NODE_VULNERABILITY,
				ResourceScope: &apiV2.ResourceScope{
					ScopeReference: &apiV2.ResourceScope_EntityScope{
						EntityScope: &apiV2.EntityScope{
							Rules: []*apiV2.EntityScopeRule{
								{
									Entity: apiV2.ScopeEntity_SCOPE_ENTITY_CLUSTER,
									Field:  apiV2.ScopeField_FIELD_NAME,
									Values: []*apiV2.RuleValue{
										{Value: "prod", MatchType: apiV2.MatchType_EXACT},
									},
								},
							},
						},
					},
				},
				Filter: &apiV2.ReportConfiguration_NodeVulnReportFilters{
					NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
						CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
							AllVuln: true,
						},
					},
				},
			},
			setupMocks:  func() {},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.setupMocks()
			err := validator.ValidateReportConfiguration(tc.config)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateNotifiers(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		config      *apiV2.ReportConfiguration
		setupMocks  func()
		expectError bool
		errContains string
	}{
		"no notifiers without schedule is valid": {
			config: &apiV2.ReportConfiguration{
				Notifiers: nil,
				Schedule:  nil,
			},
			setupMocks:  func() {},
			expectError: false,
		},
		"notifier without email config fails": {
			config: &apiV2.ReportConfiguration{
				Notifiers: []*apiV2.NotifierConfiguration{
					{},
				},
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "must specify an email notifier configuration",
		},
		"valid notifier": {
			config: &apiV2.ReportConfiguration{
				Notifiers: []*apiV2.NotifierConfiguration{
					{
						NotifierConfig: &apiV2.NotifierConfiguration_EmailConfig{
							EmailConfig: &apiV2.EmailNotifierConfiguration{
								NotifierId:   "notifier-1",
								MailingLists: []string{"user@example.com"},
							},
						},
					},
				},
			},
			setupMocks: func() {
				notifierDS.EXPECT().GetScrubbedNotifier(gomock.Any(), "notifier-1").Return(&storage.Notifier{Type: "email"}, true, nil)
			},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.setupMocks()
			err := validator.validateNotifiers(tc.config)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateEmailConfig(t *testing.T) {
	tests := map[string]struct {
		emailConfig *apiV2.EmailNotifierConfiguration
		setupMocks  func(*notifierDSMocks.MockDataStore)
		expectError bool
		errContains string
	}{
		"empty notifier ID fails": {
			emailConfig: &apiV2.EmailNotifierConfiguration{
				NotifierId:   "",
				MailingLists: []string{"user@example.com"},
			},
			setupMocks:  func(notifierDS *notifierDSMocks.MockDataStore) {},
			expectError: true,
			errContains: "must specify a valid email notifier",
		},
		"empty mailing list fails": {
			emailConfig: &apiV2.EmailNotifierConfiguration{
				NotifierId:   "notifier-1",
				MailingLists: []string{},
			},
			setupMocks:  func(notifierDS *notifierDSMocks.MockDataStore) {},
			expectError: true,
			errContains: "must specify at least one email recipient",
		},
		"invalid email address fails": {
			emailConfig: &apiV2.EmailNotifierConfiguration{
				NotifierId:   "notifier-1",
				MailingLists: []string{"invalid-email"},
			},
			setupMocks:  func(notifierDS *notifierDSMocks.MockDataStore) {},
			expectError: true,
			errContains: "invalid email recipient address",
		},
		"notifier not found fails": {
			emailConfig: &apiV2.EmailNotifierConfiguration{
				NotifierId:   "missing-notifier",
				MailingLists: []string{"user@example.com"},
			},
			setupMocks: func(notifierDS *notifierDSMocks.MockDataStore) {
				notifierDS.EXPECT().GetScrubbedNotifier(gomock.Any(), "missing-notifier").Return(nil, false, nil)
			},
			expectError: true,
			errContains: "not found",
		},
		"valid email config": {
			emailConfig: &apiV2.EmailNotifierConfiguration{
				NotifierId:    "notifier-1",
				MailingLists:  []string{"user@example.com", "admin@example.com"},
				CustomSubject: "Test Report",
				CustomBody:    "Report body",
			},
			setupMocks: func(notifierDS *notifierDSMocks.MockDataStore) {
				notifierDS.EXPECT().GetScrubbedNotifier(gomock.Any(), "notifier-1").Return(&storage.Notifier{Type: "email"}, true, nil)
			},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			// Create fresh mocks for each subtest to avoid mock conflicts
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
			collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
			reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
			snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

			validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

			tc.setupMocks(notifierDS)
			err := validator.validateEmailConfig(tc.emailConfig)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateNodeResourceScope(t *testing.T) {
	t.Setenv(features.VulnerabilityReportsEnhancedFiltering.EnvVar(), "true")
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		scope       *apiV2.ResourceScope
		expectError bool
		errContains string
	}{
		"collection scope not allowed for nodes": {
			scope: &apiV2.ResourceScope{
				ScopeReference: &apiV2.ResourceScope_CollectionScope{
					CollectionScope: &apiV2.CollectionReference{
						CollectionId: "collection-1",
					},
				},
			},
			expectError: true,
			errContains: "must use entity scope",
		},
		"nil entity scope fails": {
			scope: &apiV2.ResourceScope{
				ScopeReference: &apiV2.ResourceScope_EntityScope{
					EntityScope: nil,
				},
			},
			expectError: true,
			errContains: "cannot be nil",
		},
		"namespace scope not allowed for nodes": {
			scope: &apiV2.ResourceScope{
				ScopeReference: &apiV2.ResourceScope_EntityScope{
					EntityScope: &apiV2.EntityScope{
						Rules: []*apiV2.EntityScopeRule{
							{
								Entity: apiV2.ScopeEntity_SCOPE_ENTITY_NAMESPACE,
								Field:  apiV2.ScopeField_FIELD_NAME,
								Values: []*apiV2.RuleValue{
									{Value: "default", MatchType: apiV2.MatchType_EXACT},
								},
							},
						},
					},
				},
			},
			expectError: true,
			errContains: "only support cluster-level scoping",
		},
		"valid cluster scope": {
			scope: &apiV2.ResourceScope{
				ScopeReference: &apiV2.ResourceScope_EntityScope{
					EntityScope: &apiV2.EntityScope{
						Rules: []*apiV2.EntityScopeRule{
							{
								Entity: apiV2.ScopeEntity_SCOPE_ENTITY_CLUSTER,
								Field:  apiV2.ScopeField_FIELD_NAME,
								Values: []*apiV2.RuleValue{
									{Value: "prod", MatchType: apiV2.MatchType_EXACT},
								},
							},
						},
					},
				},
			},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := validator.validateNodeResourceScope(tc.scope)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateCollectionScope(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		collectionRef *apiV2.CollectionReference
		setupMocks    func()
		expectError   bool
		errContains   string
	}{
		"nil collection reference fails": {
			collectionRef: nil,
			setupMocks:    func() {},
			expectError:   true,
			errContains:   "must specify a valid collection ID",
		},
		"empty collection ID fails": {
			collectionRef: &apiV2.CollectionReference{
				CollectionId: "",
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "must specify a valid collection ID",
		},
		"collection not found fails": {
			collectionRef: &apiV2.CollectionReference{
				CollectionId: "missing-collection",
			},
			setupMocks: func() {
				collectionDS.EXPECT().Exists(gomock.Any(), "missing-collection").Return(false, nil)
			},
			expectError: true,
			errContains: "not found",
		},
		"valid collection": {
			collectionRef: &apiV2.CollectionReference{
				CollectionId: "collection-1",
			},
			setupMocks: func() {
				collectionDS.EXPECT().Exists(gomock.Any(), "collection-1").Return(true, nil)
			},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.setupMocks()
			err := validator.validateCollectionScope(tc.collectionRef)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateNodeFilters(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		filters     *apiV2.NodeVulnerabilityReportFilters
		expectError bool
		errContains string
	}{
		"nil filters fail": {
			filters:     nil,
			expectError: true,
			errContains: "cannot be nil",
		},
		"missing CVE time filter fails": {
			filters: &apiV2.NodeVulnerabilityReportFilters{
				CvesSince: nil,
			},
			expectError: true,
			errContains: "must specify CVE time filter",
		},
		"valid all vulnerabilities filter": {
			filters: &apiV2.NodeVulnerabilityReportFilters{
				CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
					AllVuln: true,
				},
			},
			expectError: false,
		},
		"valid filter with query": {
			filters: &apiV2.NodeVulnerabilityReportFilters{
				CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
					AllVuln: true,
				},
				Query: "Cluster:prod",
			},
			expectError: false,
		},
		"invalid query fails": {
			filters: &apiV2.NodeVulnerabilityReportFilters{
				CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
					AllVuln: true,
				},
				Query: "invalid query syntax [",
			},
			expectError: true,
			errContains: "invalid query",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := validator.validateNodeFilters(tc.filters)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateResourceScope(t *testing.T) {
	t.Setenv(features.VulnerabilityReportsEnhancedFiltering.EnvVar(), "true")
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		config      *apiV2.ReportConfiguration
		setupMocks  func()
		expectError bool
		errContains string
	}{
		"nil scope fails": {
			config: &apiV2.ReportConfiguration{
				Type:          apiV2.ReportConfiguration_VULNERABILITY,
				ResourceScope: nil,
			},
			setupMocks:  func() {},
			expectError: true,
			errContains: "must specify a valid resource scope",
		},
		"valid collection scope for vulnerability report": {
			config: &apiV2.ReportConfiguration{
				Type: apiV2.ReportConfiguration_VULNERABILITY,
				ResourceScope: &apiV2.ResourceScope{
					ScopeReference: &apiV2.ResourceScope_CollectionScope{
						CollectionScope: &apiV2.CollectionReference{
							CollectionId: "collection-1",
						},
					},
				},
			},
			setupMocks: func() {
				collectionDS.EXPECT().Exists(gomock.Any(), "collection-1").Return(true, nil)
			},
			expectError: false,
		},
		"valid entity scope for vulnerability report": {
			config: &apiV2.ReportConfiguration{
				Type: apiV2.ReportConfiguration_VULNERABILITY,
				ResourceScope: &apiV2.ResourceScope{
					ScopeReference: &apiV2.ResourceScope_EntityScope{
						EntityScope: &apiV2.EntityScope{
							Rules: []*apiV2.EntityScopeRule{
								{
									Entity: apiV2.ScopeEntity_SCOPE_ENTITY_CLUSTER,
									Field:  apiV2.ScopeField_FIELD_NAME,
									Values: []*apiV2.RuleValue{
										{Value: "prod", MatchType: apiV2.MatchType_EXACT},
									},
								},
							},
						},
					},
				},
			},
			setupMocks:  func() {},
			expectError: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.setupMocks()
			err := validator.validateResourceScope(tc.config)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateCancelReportRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	tests := map[string]struct {
		reportID    string
		setupMocks  func()
		expectError bool
		errContains string
	}{
		"snapshot not found": {
			reportID: "missing-report",
			setupMocks: func() {
				snapshotDS.EXPECT().Get(gomock.Any(), "missing-report").Return(nil, false, nil)
			},
			expectError: true,
			errContains: "not found",
		},
		"node vulnerability snapshot is rejected": {
			reportID: "node-job",
			setupMocks: func() {
				snapshotDS.EXPECT().Get(gomock.Any(), "node-job").Return(&storage.ReportSnapshot{
					ReportId: "node-job",
					Type:     storage.ReportSnapshot_NODE_VULNERABILITY,
					ReportStatus: &storage.ReportStatus{
						RunState: storage.ReportStatus_WAITING,
					},
					Requester: &storage.SlimUser{Id: "user-1"},
				}, true, nil)
			},
			expectError: true,
			errContains: "node report service",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tc.setupMocks()
			requester := &storage.SlimUser{
				Id:   "user-1",
				Name: "Test User",
			}
			err := validator.ValidateCancelReportRequest(tc.reportID, requester)
			if tc.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPersistReportSnapshot_NodeOnDemandPending(t *testing.T) {
	ctrl := gomock.NewController(t)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)
	validator := New(reportConfigDSMocks.NewMockDataStore(ctrl), snapshotDS, collectionDSMocks.NewMockDataStore(ctrl), notifierDSMocks.NewMockDataStore(ctrl))

	pending := &storage.ReportSnapshot{
		ReportConfigurationId: "cfg",
		Type:                  storage.ReportSnapshot_NODE_VULNERABILITY,
		Requester:             &storage.SlimUser{Id: "u1"},
	}
	snapshotDS.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).Return([]*storage.ReportSnapshot{pending}, nil)

	_, err := validator.PersistReportSnapshot(t.Context(), nodeOnDemandSnapshot("cfg", "u1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already has a report running")
}

func TestPersistReportSnapshot_NodeViewBasedPending(t *testing.T) {
	ctrl := gomock.NewController(t)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)
	validator := New(reportConfigDSMocks.NewMockDataStore(ctrl), snapshotDS, collectionDSMocks.NewMockDataStore(ctrl), notifierDSMocks.NewMockDataStore(ctrl))

	snapshotDS.EXPECT().Count(gomock.Any(), gomock.Any()).Return(1, nil)

	_, err := validator.PersistReportSnapshot(t.Context(), nodeViewBasedSnapshot("u1"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "view based report queued")
}

func TestPersistReportSnapshot_NodeViewBasedElevatesSAC(t *testing.T) {
	ctrl := gomock.NewController(t)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)
	validator := New(reportConfigDSMocks.NewMockDataStore(ctrl), snapshotDS, collectionDSMocks.NewMockDataStore(ctrl), notifierDSMocks.NewMockDataStore(ctrl))

	snapshotDS.EXPECT().Count(gomock.Any(), gomock.Any()).Return(0, nil)
	snapshotDS.EXPECT().AddReportSnapshot(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *storage.ReportSnapshot) (string, error) {
			ok, err := sac.ForResource(resources.WorkflowAdministration).WriteAllowed(ctx)
			require.NoError(t, err)
			assert.True(t, ok)
			return "report-id", nil
		})

	id, err := validator.PersistReportSnapshot(sac.WithNoAccess(t.Context()), nodeViewBasedSnapshot("u1"))
	require.NoError(t, err)
	assert.Equal(t, "report-id", id)
}

func nodeOnDemandSnapshot(configID, userID string) *storage.ReportSnapshot {
	return &storage.ReportSnapshot{
		ReportConfigurationId: configID,
		Type:                  storage.ReportSnapshot_NODE_VULNERABILITY,
		Requester:             &storage.SlimUser{Id: userID},
		Filter: &storage.ReportSnapshot_NodeVulnReportFilters{
			NodeVulnReportFilters: &storage.NodeVulnerabilityReportFilters{
				Query: "Cluster:c1",
			},
		},
		ReportStatus: &storage.ReportStatus{
			ReportRequestType: storage.ReportStatus_ON_DEMAND,
		},
	}
}

func nodeViewBasedSnapshot(userID string) *storage.ReportSnapshot {
	return &storage.ReportSnapshot{
		Type:      storage.ReportSnapshot_NODE_VULNERABILITY,
		Requester: &storage.SlimUser{Id: userID},
		Filter: &storage.ReportSnapshot_NodeVulnReportFilters{
			NodeVulnReportFilters: &storage.NodeVulnerabilityReportFilters{
				Query: "Cluster:c1",
			},
		},
		ReportStatus: &storage.ReportStatus{
			ReportRequestType: storage.ReportStatus_VIEW_BASED,
		},
	}
}

func TestValidateAndGenerateViewBasedReportRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	notifierDS := notifierDSMocks.NewMockDataStore(ctrl)
	collectionDS := collectionDSMocks.NewMockDataStore(ctrl)
	reportConfigDS := reportConfigDSMocks.NewMockDataStore(ctrl)
	snapshotDS := snapshotDSMocks.NewMockDataStore(ctrl)

	validator := New(reportConfigDS, snapshotDS, collectionDS, notifierDS)

	identity := authnMocks.NewMockIdentity(ctrl)
	identity.EXPECT().UID().Return("user-1").AnyTimes()
	identity.EXPECT().FullName().Return("John Doe").AnyTimes()
	identity.EXPECT().FriendlyName().Return("jdoe").AnyTimes()
	identity.EXPECT().Roles().Return(nil).AnyTimes()

	tests := map[string]struct {
		req         *apiV2.ReportRequestViewBased
		expectError bool
		errContains string
		// verify runs on the generated snapshot when no error is expected.
		verify func(t *testing.T, snapshot *storage.ReportSnapshot)
	}{
		"nil request fails": {
			req:         nil,
			expectError: true,
			errContains: "empty request",
		},
		"unsupported report type fails": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_ReportType(-1),
			},
			expectError: true,
			errContains: "unsupported report type",
		},
		"vulnerability report without filters fails": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_VULNERABILITY,
			},
			expectError: true,
			errContains: "view-based vulnerability report filters must be provided",
		},
		"vulnerability report with filters succeeds": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_ViewBasedVulnReportFilters{
					ViewBasedVulnReportFilters: &apiV2.ViewBasedVulnerabilityReportFilters{
						Query: "Cluster:prod",
					},
				},
				AreaOfConcern: "User Workloads",
			},
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.Equal(t, storage.ReportSnapshot_VULNERABILITY, snapshot.GetType())
				assert.Equal(t, "User Workloads", snapshot.GetAreaOfConcern())
				assert.Equal(t, "Cluster:prod", snapshot.GetViewBasedVulnReportFilters().GetQuery())
			},
		},
		"node report without filters fails": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
			},
			expectError: true,
			errContains: "node vulnerability report filters must be provided",
		},
		"node report without CVE time filter defaults to all vulnerabilities": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_NodeVulnReportFilters{
					NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
						Query: "Cluster:prod",
					},
				},
			},
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				filters := snapshot.GetNodeVulnReportFilters()
				assert.Equal(t, "Cluster:prod", filters.GetQuery())
				assert.True(t, filters.GetAllVuln())
			},
		},
		"node report with explicit all vulnerabilities filter is preserved": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_NodeVulnReportFilters{
					NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
						CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
							AllVuln: true,
						},
					},
				},
			},
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.True(t, snapshot.GetNodeVulnReportFilters().GetAllVuln())
			},
		},
		"node report with all vulnerabilities set to false is not overridden": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_NodeVulnReportFilters{
					NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
						CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{
							AllVuln: false,
						},
					},
				},
			},
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.False(t, snapshot.GetNodeVulnReportFilters().GetAllVuln())
			},
		},
		"node report with invalid query fails": {
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_NodeVulnReportFilters{
					NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
						Query: "invalid query syntax [",
					},
				},
			},
			expectError: true,
			errContains: "invalid query",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(it *testing.T) {
			for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(name, func(iit *testing.T) {
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					ctx := iit.Context()
					if acmAccessControlDelegationEnabled {
						if identity != nil {
							ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
						}
					}
					result, err := validator.ValidateAndGenerateViewBasedReportRequest(ctx, tc.req, identity)
					if tc.expectError {
						require.Error(iit, err)
						assert.Contains(iit, err.Error(), tc.errContains)
						assert.Nil(iit, result)
						return
					}
					require.NoError(iit, err)
					require.NotNil(iit, result)

					snapshot := result.ReportSnapshot
					require.NotNil(iit, snapshot)
					assert.Equal(iit, storage.ReportStatus_WAITING, snapshot.GetReportStatus().GetRunState())
					assert.Equal(iit, storage.ReportStatus_VIEW_BASED, snapshot.GetReportStatus().GetReportRequestType())
					assert.Equal(iit, storage.ReportStatus_DOWNLOAD, snapshot.GetReportStatus().GetReportNotificationMethod())
					assert.Equal(iit, "user-1", snapshot.GetRequester().GetId())
					assert.Equal(iit, "John Doe", snapshot.GetRequester().GetName())
					assert.NotEmpty(iit, snapshot.GetName())
					tc.verify(iit, snapshot)
				})
			}
		})
	}
}
