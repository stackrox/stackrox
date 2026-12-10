package v2

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pkg/errors"
	blobDSMocks "github.com/stackrox/rox/central/blob/datastore/mocks"
	notifierDSMocks "github.com/stackrox/rox/central/notifier/datastore/mocks"
	"github.com/stackrox/rox/central/reports/common"
	reportConfigDSMocks "github.com/stackrox/rox/central/reports/config/datastore/mocks"
	schedulerMocks "github.com/stackrox/rox/central/reports/scheduler/v2/mocks"
	reportSnapshotDSMocks "github.com/stackrox/rox/central/reports/snapshot/datastore/mocks"
	"github.com/stackrox/rox/central/reports/validation"
	collectionDSMocks "github.com/stackrox/rox/central/resourcecollection/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	apiV2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/grpc/authn"
	mockIdentity "github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/grpc/testutils"
	"github.com/stackrox/rox/pkg/notifiers"
	postgresMocks "github.com/stackrox/rox/pkg/postgres/mocks"
	pgNotify "github.com/stackrox/rox/pkg/postgres/notify"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

var (
	acmAccessControlDelegationEnabledCases = map[string]bool{
		"ACM Access control delegation enabled":  true,
		"ACM Access control delegation disabled": false,
	}
)

type upsertTestCase struct {
	desc                       string
	setMocksAndGenReportConfig func() *apiV2.ReportConfiguration
	reportConfigGen            func() *storage.ReportConfiguration
	isValidationError          bool
}

func TestReportService(t *testing.T) {
	suite.Run(t, new(ReportServiceTestSuite))
}

type ReportServiceTestSuite struct {
	suite.Suite
	mockCtrl *gomock.Controller

	ctx                     context.Context
	reportConfigDataStore   *reportConfigDSMocks.MockDataStore
	reportSnapshotDataStore *reportSnapshotDSMocks.MockDataStore
	collectionDataStore     *collectionDSMocks.MockDataStore
	notifierDataStore       *notifierDSMocks.MockDataStore
	blobStore               *blobDSMocks.MockDatastore
	scheduler               *schedulerMocks.MockScheduler
	db                      *postgresMocks.MockDB
	service                 Service
}

func (s *ReportServiceTestSuite) SetupTest() {
	s.mockCtrl = gomock.NewController(s.T())
	s.ctx = sac.WithAllAccess(context.Background())
	s.reportConfigDataStore = reportConfigDSMocks.NewMockDataStore(s.mockCtrl)
	s.reportSnapshotDataStore = reportSnapshotDSMocks.NewMockDataStore(s.mockCtrl)
	s.collectionDataStore = collectionDSMocks.NewMockDataStore(s.mockCtrl)
	s.notifierDataStore = notifierDSMocks.NewMockDataStore(s.mockCtrl)
	s.blobStore = blobDSMocks.NewMockDatastore(s.mockCtrl)
	s.scheduler = schedulerMocks.NewMockScheduler(s.mockCtrl)
	s.db = postgresMocks.NewMockDB(s.mockCtrl)
	validator := validation.New(s.reportConfigDataStore, s.reportSnapshotDataStore, s.collectionDataStore, s.notifierDataStore)
	s.service = New(s.reportConfigDataStore, s.reportSnapshotDataStore, s.collectionDataStore, s.notifierDataStore, s.scheduler, s.blobStore, validator, s.db)
}

func (s *ReportServiceTestSuite) TearDownSuite() {
	s.mockCtrl.Finish()
}

func (s *ReportServiceTestSuite) TeardownTest() {
	s.mockCtrl.Finish()
}

func (s *ReportServiceTestSuite) TestCreateReportConfiguration() {
	allAccessContext := sac.WithAllAccess(context.Background())
	s.scheduler.EXPECT().UpsertReportSchedule(gomock.Any()).Return(nil).AnyTimes()

	creator := &storage.SlimUser{
		Id:   "uid",
		Name: "name",
	}

	accessScope := &storage.SimpleAccessScope{
		Rules: &storage.SimpleAccessScope_Rules{
			IncludedClusters: []string{"cluster-1"},
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{
				{ClusterName: "cluster-2", NamespaceName: "namespace-2"},
			},
		},
	}
	for _, tc := range s.upsertReportConfigTestCases(false) {
		s.Run(tc.desc, func() {
			for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				s.Run(name, func() {
					if acmAccessControlDelegationEnabled {
						s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					requestConfig := tc.setMocksAndGenReportConfig()
					mockID := mockIdentity.NewMockIdentity(s.mockCtrl)
					ctx := authn.ContextWithIdentity(s.ctx, mockID, s.T())

					if !tc.isValidationError {
						mockID.EXPECT().UID().Return(creator.GetId()).AnyTimes()
						mockID.EXPECT().FullName().Return(creator.GetName()).AnyTimes()
						mockID.EXPECT().FriendlyName().Return(creator.GetName()).AnyTimes()

						mockRole := permissionsMocks.NewMockResolvedRole(s.mockCtrl)
						mockRole.EXPECT().GetAccessScope().Return(accessScope).Times(1)
						mockID.EXPECT().Roles().Return([]permissions.ResolvedRole{mockRole}).Times(1)

						if acmAccessControlDelegationEnabled {
							identity := authn.IdentityFromContextOrNil(ctx)
							if identity != nil {
								ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
							}
						}
						protoReportConfig := tc.reportConfigGen()
						protoReportConfig.Creator = creator
						protoReportConfig.GetVulnReportFilters().AccessScopeRules = []*storage.SimpleAccessScope_Rules{accessScope.GetRules()}
						s.reportConfigDataStore.EXPECT().AddReportConfiguration(ctx, protoReportConfig).Return(protoReportConfig.GetId(), nil).Times(1)
						s.reportConfigDataStore.EXPECT().GetReportConfiguration(ctx, protoReportConfig.GetId()).Return(protoReportConfig, true, nil).Times(1)
					}
					result, err := s.service.PostReportConfiguration(ctx, requestConfig)
					if tc.isValidationError {
						s.Error(err)
					} else {
						s.NoError(err)
						protoassert.Equal(s.T(), requestConfig, result)
					}
				})
			}
		})
	}

	// Test error on context without user identity
	requestConfig := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
	_, err := s.service.PostReportConfiguration(allAccessContext, requestConfig)
	s.Error(err)
}

func (s *ReportServiceTestSuite) TestPostReportConfiguration_RejectsNodeType() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			creator := &storage.SlimUser{Id: "uid", Name: "name"}
			ctx := s.getContextForUser(creator)
			if acmAccessControlDelegationEnabled {
				identity := authn.IdentityFromContextOrNil(ctx)
				ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
			}
			_, err := s.service.PostReportConfiguration(ctx, &apiV2.ReportConfiguration{
				Name: "node report",
				Type: apiV2.ReportConfiguration_NODE_VULNERABILITY,
			})
			s.Error(err)
			s.Contains(err.Error(), "node report service")
		})
	}
}

func (s *ReportServiceTestSuite) TestUpdateReportConfiguration_RejectsNodeTypePayloadBeforeLookup() {
	requestConfig := &apiV2.ReportConfiguration{
		Id:   "node-config",
		Name: "node report",
		Type: apiV2.ReportConfiguration_NODE_VULNERABILITY,
		Filter: &apiV2.ReportConfiguration_NodeVulnReportFilters{
			NodeVulnReportFilters: &apiV2.NodeVulnerabilityReportFilters{
				CvesSince: &apiV2.NodeVulnerabilityReportFilters_AllVuln{AllVuln: true},
			},
		},
		ResourceScope: &apiV2.ResourceScope{
			ScopeReference: &apiV2.ResourceScope_EntityScope{
				EntityScope: &apiV2.EntityScope{
					Rules: []*apiV2.EntityScopeRule{{
						Entity: apiV2.ScopeEntity_SCOPE_ENTITY_CLUSTER,
						Field:  apiV2.ScopeField_FIELD_NAME,
						Values: []*apiV2.RuleValue{{Value: "cluster"}},
					}},
				},
			},
		},
	}

	_, err := s.service.UpdateReportConfiguration(s.ctx, requestConfig)
	s.Error(err)
	s.Contains(err.Error(), "node report service")
}

func (s *ReportServiceTestSuite) TestUpdateReportConfiguration_RejectsNodeType() {
	protoReportConfig := &storage.ReportConfiguration{
		Id:   "node-config",
		Type: storage.ReportConfiguration_NODE_VULNERABILITY,
	}
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), "node-config").
		Return(protoReportConfig, true, nil).Times(1)
	s.collectionDataStore.EXPECT().Exists(gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()
	s.notifierDataStore.EXPECT().GetScrubbedNotifier(gomock.Any(), gomock.Any()).
		Return(&storage.Notifier{Type: notifiers.EmailType}, true, nil).AnyTimes()

	requestConfig := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
	requestConfig.Id = "node-config"
	_, err := s.service.UpdateReportConfiguration(s.ctx, requestConfig)
	s.Error(err)
	s.Contains(err.Error(), "node report service")
}

func (s *ReportServiceTestSuite) TestGetReportConfiguration_RejectsNodeType() {
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), "node-config").
		Return(&storage.ReportConfiguration{
			Id:   "node-config",
			Type: storage.ReportConfiguration_NODE_VULNERABILITY,
		}, true, nil).Times(1)

	_, err := s.service.GetReportConfiguration(s.ctx, &apiV2.ResourceByID{Id: "node-config"})
	s.Error(err)
	s.Contains(err.Error(), "node report service")
}

func (s *ReportServiceTestSuite) TestDeleteReportConfiguration_RejectsNodeType() {
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), "node-config").
		Return(&storage.ReportConfiguration{
			Id:   "node-config",
			Type: storage.ReportConfiguration_NODE_VULNERABILITY,
		}, true, nil).Times(1)

	_, err := s.service.DeleteReportConfiguration(s.ctx, &apiV2.ResourceByID{Id: "node-config"})
	s.Error(err)
	s.Contains(err.Error(), "node report service")
}

func (s *ReportServiceTestSuite) TestRunReport_RejectsNodeType() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			creator := &storage.SlimUser{Id: "uid", Name: "name"}
			ctx := s.getContextForUser(creator)
			nodeConfig := &storage.ReportConfiguration{
				Id:   "node-config",
				Name: "node report",
				Type: storage.ReportConfiguration_NODE_VULNERABILITY,
				ResourceScope: &storage.ResourceScope{
					ScopeReference: &storage.ResourceScope_EntityScope{
						EntityScope: &storage.EntityScope{
							Rules: []*storage.EntityScopeRule{
								{
									Entity: storage.EntityType_ENTITY_TYPE_CLUSTER,
									Field:  storage.EntityField_FIELD_ID,
									Values: []*storage.RuleValue{{Value: "cluster-1", MatchType: storage.MatchType_EXACT}},
								},
							},
						},
					},
				},
			}
			s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), "node-config").
				Return(nodeConfig, true, nil).Times(1)
			s.notifierDataStore.EXPECT().GetManyNotifiers(gomock.Any(), gomock.Any()).Return(nil, nil).Times(1)

			if acmAccessControlDelegationEnabled {
				identity := authn.IdentityFromContextOrNil(ctx)
				ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
			}
			_, err := s.service.RunReport(ctx, &apiV2.RunReportRequest{
				ReportConfigId:           "node-config",
				ReportNotificationMethod: apiV2.NotificationMethod_DOWNLOAD,
			})
			s.Error(err)
			s.Contains(err.Error(), "node report service")
		})
	}
}

func (s *ReportServiceTestSuite) TestPostViewBasedReport_RejectsNodeType() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			creator := &storage.SlimUser{Id: "uid", Name: "name"}
			ctx := s.getContextForUser(creator)
			if acmAccessControlDelegationEnabled {
				identity := authn.IdentityFromContextOrNil(ctx)
				ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
			}
			_, err := s.service.PostViewBasedReport(ctx, &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_NODE_VULNERABILITY,
			})
			s.Error(err)
			s.Contains(err.Error(), "node report service")
		})
	}
}

func imageReportTypeQuery(base *v1.Query) *v1.Query {
	return search.ConjunctionQuery(
		base,
		search.NewQueryBuilder().AddExactMatches(search.ReportType, storage.ReportConfiguration_VULNERABILITY.String()).ProtoQuery(),
	)
}

func (s *ReportServiceTestSuite) TestCreateReportConfigurationWithCentralWorker() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			s.T().Setenv(env.CentralWorkerEnabled.EnvVar(), "true")

			requestConfig := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
			requestConfig.Notifiers = nil
			requestConfig.Schedule = nil
			s.mockCollectionStoreCalls(requestConfig, true, false, false)

			creator := &storage.SlimUser{Id: "uid", Name: "name"}
			identity := mockIdentity.NewMockIdentity(s.mockCtrl)
			identity.EXPECT().UID().Return(creator.GetId()).AnyTimes()
			identity.EXPECT().FullName().Return(creator.GetName()).AnyTimes()
			identity.EXPECT().FriendlyName().Return(creator.GetName()).AnyTimes()
			role := permissionsMocks.NewMockResolvedRole(s.mockCtrl)
			role.EXPECT().GetAccessScope().Return(&storage.SimpleAccessScope{}).Times(1)
			identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)
			ctx := authn.ContextWithIdentity(s.ctx, identity, s.T())

			storedConfig := fixtures.GetValidReportConfigWithMultipleNotifiersV2()
			storedConfig.Notifiers = nil
			storedConfig.Schedule = nil
			storedConfig.Creator = creator
			storedConfig.GetVulnReportFilters().AccessScopeRules = []*storage.SimpleAccessScope_Rules{{}}
			if acmAccessControlDelegationEnabled {
				ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
			}
			s.reportConfigDataStore.EXPECT().AddReportConfiguration(ctx, storedConfig).Return(storedConfig.GetId(), nil).Times(1)
			s.reportConfigDataStore.EXPECT().GetReportConfiguration(ctx, storedConfig.GetId()).Return(storedConfig, true, nil).Times(1)
			s.db.EXPECT().Exec(ctx, "SELECT pg_notify($1, $2)", pgNotify.ReportConfigChanged, storedConfig.GetId()).
				Return(pgconn.NewCommandTag("SELECT 1"), nil).Times(1)

			_, err := s.service.PostReportConfiguration(ctx, requestConfig)
			s.NoError(err)
		})
	}
}

func (s *ReportServiceTestSuite) TestUpdateReportConfigurationError() {

	requester := &storage.SlimUser{
		Id:   "uid",
		Name: "name",
	}

	status := &storage.ReportStatus{
		RunState: storage.ReportStatus_WAITING,
	}

	reportSnapshots := []*storage.ReportSnapshot{{
		ReportId:     "test_report",
		Name:         "test_report",
		ReportStatus: status,
		Requester:    requester,
	},
	}
	user := reportSnapshots[0].GetRequester()
	userContext := s.getContextForUser(user)

	protoReportConfig := fixtures.GetValidReportConfigWithMultipleNotifiersV2()
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), gomock.Any()).
		Return(protoReportConfig, true, nil).Times(1)
	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).Return(reportSnapshots, nil).Times(1)
	s.collectionDataStore.EXPECT().Exists(gomock.Any(), gomock.Any()).Return(true, nil).Times(1)
	requestConfig := &apiV2.ReportConfiguration{
		Id:   "test_rep",
		Name: "test_rep",
		ResourceScope: &apiV2.ResourceScope{
			ScopeReference: &apiV2.ResourceScope_CollectionScope{
				CollectionScope: &apiV2.CollectionReference{
					CollectionId:   "collection-test",
					CollectionName: "collection-test",
				},
			},
		},
		Filter: &apiV2.ReportConfiguration_VulnReportFilters{
			VulnReportFilters: &apiV2.VulnerabilityReportFilters{
				Fixability: apiV2.VulnerabilityReportFilters_FIXABLE,
				Severities: []apiV2.VulnerabilityReportFilters_VulnerabilitySeverity{apiV2.VulnerabilityReportFilters_CRITICAL_VULNERABILITY_SEVERITY},
				ImageTypes: []apiV2.VulnerabilityReportFilters_ImageType{
					apiV2.VulnerabilityReportFilters_DEPLOYED,
					apiV2.VulnerabilityReportFilters_WATCHED,
				},
				CvesSince: &apiV2.VulnerabilityReportFilters_SinceLastSentScheduledReport{SinceLastSentScheduledReport: true},
			},
		},
	}
	_, err := s.service.UpdateReportConfiguration(userContext, requestConfig)
	s.Error(err)

}

func (s *ReportServiceTestSuite) TestUpdateReportConfiguration() {
	s.scheduler.EXPECT().UpsertReportSchedule(gomock.Any()).Return(nil).AnyTimes()

	creator := &storage.SlimUser{
		Id:   "uid",
		Name: "name",
	}
	userContext := s.getContextForUser(creator)

	accessScopeRules := []*storage.SimpleAccessScope_Rules{
		{
			IncludedClusters: []string{"cluster-1"},
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{
				{ClusterName: "cluster-2", NamespaceName: "namespace-2"},
			},
		},
	}
	for _, tc := range s.upsertReportConfigTestCases(true) {
		s.T().Run(tc.desc, func(t *testing.T) {
			requestConfig := tc.setMocksAndGenReportConfig()
			if !tc.isValidationError {
				protoReportConfig := tc.reportConfigGen()
				protoReportConfig.Creator = creator
				protoReportConfig.GetVulnReportFilters().AccessScopeRules = accessScopeRules
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(userContext, protoReportConfig.GetId()).
					Return(protoReportConfig, true, nil).Times(1)
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(userContext, gomock.Any()).Return([]*storage.ReportSnapshot{}, nil).Times(1)
				s.reportConfigDataStore.EXPECT().UpdateReportConfiguration(userContext, protoReportConfig).Return(nil).Times(1)
			}
			result, err := s.service.UpdateReportConfiguration(userContext, requestConfig)
			if tc.isValidationError {
				s.Error(err)
			} else {
				s.NoError(err)
				protoassert.Equal(s.T(), &apiV2.Empty{}, result)
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestUpdateReportConfigurationWithCentralWorker() {
	s.T().Setenv(env.CentralWorkerEnabled.EnvVar(), "true")

	creator := &storage.SlimUser{Id: "uid", Name: "name"}
	ctx := s.getContextForUser(creator)
	requestConfig := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
	requestConfig.Notifiers = nil
	requestConfig.Schedule = nil
	s.mockCollectionStoreCalls(requestConfig, true, false, true)

	storedConfig := fixtures.GetValidReportConfigWithMultipleNotifiersV2()
	storedConfig.Notifiers = nil
	storedConfig.Schedule = nil
	storedConfig.Creator = creator
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(ctx, storedConfig.GetId()).Return(storedConfig, true, nil).Times(1)
	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(ctx, gomock.Any()).Return([]*storage.ReportSnapshot{}, nil).Times(1)
	s.reportConfigDataStore.EXPECT().UpdateReportConfiguration(ctx, storedConfig).Return(nil).Times(1)
	s.db.EXPECT().Exec(ctx, "SELECT pg_notify($1, $2)", pgNotify.ReportConfigChanged, storedConfig.GetId()).
		Return(pgconn.NewCommandTag("SELECT 1"), nil).Times(1)

	_, err := s.service.UpdateReportConfiguration(ctx, requestConfig)
	s.NoError(err)
}

func (s *ReportServiceTestSuite) TestListReportConfigurations() {
	allAccessContext := sac.WithAllAccess(context.Background())
	testCases := []struct {
		desc      string
		query     *apiV2.RawQuery
		expectedQ *v1.Query
	}{
		{
			desc:  "Empty query",
			query: &apiV2.RawQuery{Query: ""},
			expectedQ: func() *v1.Query {
				query := imageReportTypeQuery(search.EmptyQuery())
				query.Pagination = &v1.QueryPagination{Limit: maxPaginationLimit}
				return query
			}(),
		},
		{
			desc:  "Query with search field",
			query: &apiV2.RawQuery{Query: "Report Name:name"},
			expectedQ: func() *v1.Query {
				query := imageReportTypeQuery(search.NewQueryBuilder().AddStrings(search.ReportName, "name").ProtoQuery())
				query.Pagination = &v1.QueryPagination{Limit: maxPaginationLimit}
				return query
			}(),
		},
		{
			desc: "Query with custom pagination",
			query: &apiV2.RawQuery{
				Query:      "",
				Pagination: &apiV2.Pagination{Limit: 25},
			},
			expectedQ: func() *v1.Query {
				query := imageReportTypeQuery(search.EmptyQuery())
				query.Pagination = &v1.QueryPagination{Limit: 25}
				return query
			}(),
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			expectedResp := &apiV2.ListReportConfigurationsResponse{
				ReportConfigs: []*apiV2.ReportConfiguration{fixtures.GetValidV2ReportConfigWithMultipleNotifiers()},
			}

			s.reportConfigDataStore.EXPECT().GetReportConfigurations(allAccessContext, tc.expectedQ).
				Return([]*storage.ReportConfiguration{fixtures.GetValidReportConfigWithMultipleNotifiersV2()}, nil).Times(1)

			s.mockGetNotifierCall(expectedResp.GetReportConfigs()[0].GetNotifiers()[0])
			s.mockGetNotifierCall(expectedResp.GetReportConfigs()[0].GetNotifiers()[1])
			s.mockGetCollectionCall(expectedResp.GetReportConfigs()[0])

			configs, err := s.service.ListReportConfigurations(allAccessContext, tc.query)
			s.NoError(err)
			protoassert.Equal(s.T(), expectedResp, configs)
		})
	}
}

func (s *ReportServiceTestSuite) TestGetReportConfigurationByID() {
	allAccessContext := sac.WithAllAccess(context.Background())
	testCases := []struct {
		desc                string
		id                  string
		isValidationError   bool
		isDataNotFoundError bool
	}{
		{
			desc:                "Empty ID",
			id:                  "",
			isValidationError:   true,
			isDataNotFoundError: false,
		},
		{
			desc:                "Config not found in datastore",
			id:                  "absent-id",
			isValidationError:   false,
			isDataNotFoundError: true,
		},
		{
			desc:                "valid ID",
			id:                  "present-id",
			isValidationError:   false,
			isDataNotFoundError: false,
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			var expectedResp *apiV2.ReportConfiguration
			if !tc.isValidationError {
				if !tc.isDataNotFoundError {
					s.reportConfigDataStore.EXPECT().GetReportConfiguration(allAccessContext, tc.id).
						Return(fixtures.GetValidReportConfigWithMultipleNotifiersV2(), true, nil).Times(1)

					expectedResp = fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
					s.mockGetNotifierCall(expectedResp.GetNotifiers()[0])
					s.mockGetNotifierCall(expectedResp.GetNotifiers()[1])
					s.mockGetCollectionCall(expectedResp)
				} else {
					s.reportConfigDataStore.EXPECT().GetReportConfiguration(allAccessContext, tc.id).
						Return(nil, false, nil)
				}
			}

			config, err := s.service.GetReportConfiguration(allAccessContext, &apiV2.ResourceByID{Id: tc.id})
			if tc.isValidationError || tc.isDataNotFoundError {
				s.Error(err)
			} else {
				s.NoError(err)
				protoassert.Equal(s.T(), expectedResp, config)
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestCountReportConfigurations() {
	allAccessContext := sac.WithAllAccess(context.Background())
	testCases := []struct {
		desc      string
		query     *apiV2.RawQuery
		expectedQ *v1.Query
	}{
		{
			desc:      "Empty query",
			query:     &apiV2.RawQuery{Query: ""},
			expectedQ: imageReportTypeQuery(search.NewQueryBuilder().ProtoQuery()),
		},
		{
			desc:      "Query with search field",
			query:     &apiV2.RawQuery{Query: "Report Name:name"},
			expectedQ: imageReportTypeQuery(search.NewQueryBuilder().AddStrings(search.ReportName, "name").ProtoQuery()),
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			s.reportConfigDataStore.EXPECT().Count(allAccessContext, tc.expectedQ).Return(1, nil).Times(1)
			_, err := s.service.CountReportConfigurations(allAccessContext, tc.query)
			s.NoError(err)
		})
	}
}

func (s *ReportServiceTestSuite) TestDeleteReportConfiguration() {
	allAccessContext := sac.WithAllAccess(context.Background())
	s.scheduler.EXPECT().RemoveReportSchedule(gomock.Any()).Return().AnyTimes()
	testCases := []struct {
		desc    string
		id      string
		isError bool
	}{
		{
			desc:    "Empty ID",
			id:      "",
			isError: true,
		},
		{
			desc:    "valid ID",
			id:      "config-id",
			isError: false,
		},
	}

	for _, tc := range testCases {
		if !tc.isError {
			s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), gomock.Any()).
				Return(fixtures.GetValidReportConfigWithMultipleNotifiersV2(), true, nil).Times(1)
			s.reportSnapshotDataStore.EXPECT().Count(gomock.Any(), gomock.Any()).Return(0, nil).Times(1)
			s.reportConfigDataStore.EXPECT().RemoveReportConfiguration(allAccessContext, tc.id).Return(nil).Times(1)
		}
		_, err := s.service.DeleteReportConfiguration(allAccessContext, &apiV2.ResourceByID{Id: tc.id})
		if tc.isError {
			s.Error(err)
		} else {
			s.NoError(err)
		}
	}
}

func (s *ReportServiceTestSuite) TestDeleteReportConfigurationWithCentralWorker() {
	s.T().Setenv(env.CentralWorkerEnabled.EnvVar(), "true")

	const configID = "config-id"
	ctx := sac.WithAllAccess(context.Background())
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), configID).
		Return(fixtures.GetValidReportConfigWithMultipleNotifiersV2(), true, nil).Times(1)
	s.reportSnapshotDataStore.EXPECT().Count(gomock.Any(), gomock.Any()).Return(0, nil).Times(1)
	s.reportConfigDataStore.EXPECT().RemoveReportConfiguration(ctx, configID).Return(nil).Times(1)
	s.db.EXPECT().Exec(ctx, "SELECT pg_notify($1, $2)", pgNotify.ReportConfigChanged, configID).
		Return(pgconn.NewCommandTag("SELECT 1"), nil).Times(1)

	_, err := s.service.DeleteReportConfiguration(ctx, &apiV2.ResourceByID{Id: configID})
	s.NoError(err)
}

func (s *ReportServiceTestSuite) TestDeleteReportConfiguration_ActiveSnapshotCountError() {
	ctx := sac.WithAllAccess(context.Background())
	s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), "config-id").
		Return(fixtures.GetValidReportConfigWithMultipleNotifiersV2(), true, nil).Times(1)
	s.reportSnapshotDataStore.EXPECT().Count(gomock.Any(), gomock.Any()).
		Return(0, errors.New("count failed")).Times(1)

	_, err := s.service.DeleteReportConfiguration(ctx, &apiV2.ResourceByID{Id: "config-id"})
	s.Error(err)
	s.Contains(err.Error(), "count failed")
}

func (s *ReportServiceTestSuite) upsertReportConfigTestCases(isUpdate bool) []upsertTestCase {
	cases := []upsertTestCase{
		{
			desc: "Valid report config with multiple notifiers",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()

				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, false, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, false, isUpdate)

				s.mockCollectionStoreCalls(ret, true, false, isUpdate)

				return ret
			},
			reportConfigGen: func() *storage.ReportConfiguration {
				return fixtures.GetValidReportConfigWithMultipleNotifiersV2()
			},
			isValidationError: false,
		},
		{
			desc: "Valid report config without notifiers",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers = nil
				ret.Schedule = nil

				s.mockCollectionStoreCalls(ret, true, false, isUpdate)
				return ret
			},
			reportConfigGen: func() *storage.ReportConfiguration {
				ret := fixtures.GetValidReportConfigWithMultipleNotifiersV2()
				ret.Notifiers = nil
				ret.Schedule = nil
				return ret
			},
			isValidationError: false,
		},
		{
			desc: "Report config with invalid schedule : invalid day of week",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Schedule = &apiV2.ReportSchedule{
					IntervalType: apiV2.ReportSchedule_WEEKLY,
					Interval: &apiV2.ReportSchedule_DaysOfWeek_{
						DaysOfWeek: &apiV2.ReportSchedule_DaysOfWeek{
							Days: []int32{8},
						},
					},
				}
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid schedule : missing days of week",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Schedule = &apiV2.ReportSchedule{
					IntervalType: apiV2.ReportSchedule_WEEKLY,
					Interval: &apiV2.ReportSchedule_DaysOfWeek_{
						DaysOfWeek: &apiV2.ReportSchedule_DaysOfWeek{
							Days: []int32{},
						},
					},
				}
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid schedule : invalid day of month",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Schedule = &apiV2.ReportSchedule{
					IntervalType: apiV2.ReportSchedule_MONTHLY,
					Interval: &apiV2.ReportSchedule_DaysOfMonth_{
						DaysOfMonth: &apiV2.ReportSchedule_DaysOfMonth{
							Days: []int32{30},
						},
					},
				}
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid schedule : missing days of month",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Schedule = &apiV2.ReportSchedule{
					IntervalType: apiV2.ReportSchedule_MONTHLY,
					Interval: &apiV2.ReportSchedule_DaysOfMonth_{
						DaysOfMonth: &apiV2.ReportSchedule_DaysOfMonth{
							Days: nil,
						},
					},
				}
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier : missing email config",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[1].NotifierConfig.(*apiV2.NotifierConfiguration_EmailConfig).EmailConfig = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier : empty notifierID in email config",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[1].NotifierConfig.(*apiV2.NotifierConfiguration_EmailConfig).EmailConfig.NotifierId = ""
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier : empty mailing list in email config",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[1].NotifierConfig.(*apiV2.NotifierConfiguration_EmailConfig).EmailConfig.MailingLists = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier: Custom email subject too long",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[0].GetEmailConfig().CustomSubject = strings.Repeat("a", env.ReportCustomEmailSubjectMaxLen.IntegerSetting()+1)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier: Custom email body too long",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[0].GetEmailConfig().CustomBody = strings.Repeat("a", env.ReportCustomEmailBodyMaxLen.IntegerSetting()+1)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier : invalid email in email config",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Notifiers[1].NotifierConfig.(*apiV2.NotifierConfiguration_EmailConfig).EmailConfig.MailingLists = []string{"sdfdksfjk"}
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid notifier : notifier not found",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], false, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with missing resource scope",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.ResourceScope = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid resource scope : empty collectionID",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.ResourceScope.ScopeReference.(*apiV2.ResourceScope_CollectionScope).CollectionScope.CollectionId = ""
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid resource scope : collection not found",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)

				s.mockCollectionStoreCalls(ret, false, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with missing vuln report filters",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Filter.(*apiV2.ReportConfiguration_VulnReportFilters).VulnReportFilters = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)

				s.mockCollectionStoreCalls(ret, true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid vuln report filters : cvesSince unset",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Filter.(*apiV2.ReportConfiguration_VulnReportFilters).VulnReportFilters.CvesSince = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)

				s.mockCollectionStoreCalls(ret, true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
		{
			desc: "Report config with invalid vuln report filters : image types not set",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Filter.(*apiV2.ReportConfiguration_VulnReportFilters).VulnReportFilters.ImageTypes = nil
				s.mockNotifierStoreCalls(ret.GetNotifiers()[0], true, true, isUpdate)
				s.mockNotifierStoreCalls(ret.GetNotifiers()[1], true, true, isUpdate)

				s.mockCollectionStoreCalls(ret, true, true, isUpdate)
				return ret
			},
			isValidationError: true,
		},
	}

	if isUpdate {
		cases = append(cases, upsertTestCase{
			desc: "Report config with empty id",
			setMocksAndGenReportConfig: func() *apiV2.ReportConfiguration {
				ret := fixtures.GetValidV2ReportConfigWithMultipleNotifiers()
				ret.Id = ""
				return ret
			},
			isValidationError: true,
		})
	}

	return cases
}

func (s *ReportServiceTestSuite) mockNotifierStoreCalls(reqNotifier *apiV2.NotifierConfiguration,
	notifierIDExits, isValidationError, isUpdate bool) {
	if notifierIDExits {
		s.notifierDataStore.EXPECT().GetScrubbedNotifier(gomock.Any(), reqNotifier.GetEmailConfig().GetNotifierId()).
			Return(&storage.Notifier{Type: notifiers.EmailType}, true, nil).Times(1)
	} else {
		s.notifierDataStore.EXPECT().GetScrubbedNotifier(gomock.Any(), reqNotifier.GetEmailConfig().GetNotifierId()).
			Return(nil, false, nil).Times(1)
	}

	if !isValidationError && !isUpdate {
		s.mockGetNotifierCall(reqNotifier)
	}
}

func (s *ReportServiceTestSuite) mockGetNotifierCall(reqNotifier *apiV2.NotifierConfiguration) {
	s.notifierDataStore.EXPECT().GetNotifier(gomock.Any(), reqNotifier.GetEmailConfig().GetNotifierId()).
		Return(&storage.Notifier{
			Id:   reqNotifier.GetEmailConfig().GetNotifierId(),
			Name: reqNotifier.GetNotifierName(),
		}, true, nil).Times(1)
}

func (s *ReportServiceTestSuite) mockCollectionStoreCalls(reqConfig *apiV2.ReportConfiguration,
	collectionIDExists, isValidationError, isUpdate bool) {
	if collectionIDExists {
		s.collectionDataStore.EXPECT().Exists(gomock.Any(), reqConfig.GetResourceScope().GetCollectionScope().GetCollectionId()).
			Return(true, nil).Times(1)
	} else {
		s.collectionDataStore.EXPECT().Exists(gomock.Any(), reqConfig.GetResourceScope().GetCollectionScope().GetCollectionId()).
			Return(false, nil).Times(1)
	}

	if !isValidationError && !isUpdate {
		s.mockGetCollectionCall(reqConfig)
	}
}

func (s *ReportServiceTestSuite) mockGetCollectionCall(reqConfig *apiV2.ReportConfiguration) {
	s.collectionDataStore.EXPECT().Get(gomock.Any(), reqConfig.GetResourceScope().GetCollectionScope().GetCollectionId()).
		Return(&storage.ResourceCollection{
			Id:   reqConfig.GetResourceScope().GetCollectionScope().GetCollectionId(),
			Name: reqConfig.GetResourceScope().GetCollectionScope().GetCollectionName(),
		}, true, nil).Times(1)
}

func (s *ReportServiceTestSuite) TestGetReportStatus() {
	status := &storage.ReportStatus{
		ErrorMsg: "Error msg",
	}

	snapshot := &storage.ReportSnapshot{
		ReportId:     "test_report",
		ReportStatus: status,
	}

	s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), gomock.Any()).Return(snapshot, true, nil)
	id := apiV2.ResourceByID{
		Id: "test_report",
	}
	repStatusResponse, err := s.service.GetReportStatus(s.ctx, &id)
	assert.NoError(s.T(), err)
	assert.Equal(s.T(), repStatusResponse.GetStatus().GetErrorMsg(), status.GetErrorMsg())
}

func (s *ReportServiceTestSuite) TestGetReportStatus_RejectsNodeType() {
	s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), "node-job").Return(&storage.ReportSnapshot{
		ReportId:     "node-job",
		Type:         storage.ReportSnapshot_NODE_VULNERABILITY,
		ReportStatus: &storage.ReportStatus{},
	}, true, nil)

	_, err := s.service.GetReportStatus(s.ctx, &apiV2.ResourceByID{Id: "node-job"})
	s.Error(err)
	s.Contains(err.Error(), "node report service")
}

func (s *ReportServiceTestSuite) TestGetReportHistory_FiltersImageReportType() {
	var captured *v1.Query
	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, q *v1.Query) ([]*storage.ReportSnapshot, error) {
			captured = q
			return nil, nil
		})

	_, err := s.service.GetReportHistory(s.ctx, &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: &apiV2.RawQuery{Query: ""},
	})
	s.NoError(err)
	s.True(queryHasFieldValue(captured, search.ReportType, storage.ReportSnapshot_VULNERABILITY.String()),
		"history query must constrain ReportType to VULNERABILITY, got %s", captured)
}

func (s *ReportServiceTestSuite) TestGetMyReportHistory_FiltersImageReportType() {
	user := &storage.SlimUser{Id: "user-a", Name: "user-a"}
	var captured *v1.Query
	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, q *v1.Query) ([]*storage.ReportSnapshot, error) {
			captured = q
			return nil, nil
		})

	_, err := s.service.GetMyReportHistory(s.getContextForUser(user), &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: &apiV2.RawQuery{Query: ""},
	})
	s.NoError(err)
	s.True(queryHasFieldValue(captured, search.ReportType, storage.ReportSnapshot_VULNERABILITY.String()),
		"my-history query must constrain ReportType to VULNERABILITY, got %s", captured)
}

func (s *ReportServiceTestSuite) TestGetReportHistory() {
	reportSnapshot := &storage.ReportSnapshot{
		ReportId:              "test_report",
		ReportConfigurationId: "test_report_config",
		Name:                  "Report",
		ReportStatus: &storage.ReportStatus{
			ErrorMsg:                 "Error msg",
			ReportNotificationMethod: 1,
		},
	}

	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).Return([]*storage.ReportSnapshot{reportSnapshot}, nil).AnyTimes()
	s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
	emptyQuery := &apiV2.RawQuery{Query: ""}
	req := &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: emptyQuery,
	}

	res, err := s.service.GetReportHistory(s.ctx, req)
	assert.NoError(s.T(), err)
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportJobId(), "test_report")
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportStatus().GetErrorMsg(), "Error msg")

	req = &apiV2.GetReportHistoryRequest{
		Id:               "",
		ReportParamQuery: emptyQuery,
	}

	_, err = s.service.GetReportHistory(s.ctx, req)
	assert.Error(s.T(), err)

	query := &apiV2.RawQuery{Query: "Report Name:test_report"}
	req = &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: query,
	}

	res, err = s.service.GetReportHistory(s.ctx, req)
	assert.NoError(s.T(), err)
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportJobId(), "test_report")
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportStatus().GetErrorMsg(), "Error msg")
}

func (s *ReportServiceTestSuite) TestGetMyReportHistory() {
	userA := &storage.SlimUser{
		Id:   "user-a",
		Name: "user-a",
	}

	reportSnapshot := &storage.ReportSnapshot{
		ReportId:              "test_report",
		ReportConfigurationId: "test_report_config",
		Name:                  "Report",
		ReportStatus: &storage.ReportStatus{
			ErrorMsg:                 "Error msg",
			ReportNotificationMethod: 1,
		},
		Requester: &storage.SlimUser{
			Id: "user-a",
		},
	}

	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
		Return([]*storage.ReportSnapshot{reportSnapshot}, nil).AnyTimes()
	s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
	emptyQuery := &apiV2.RawQuery{Query: ""}
	req := &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: emptyQuery,
	}

	res, err := s.service.GetMyReportHistory(s.getContextForUser(userA), req)
	assert.NoError(s.T(), err)
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportJobId(), "test_report")
	assert.Equal(s.T(), res.GetReportSnapshots()[0].GetReportStatus().GetErrorMsg(), "Error msg")

	req = &apiV2.GetReportHistoryRequest{
		Id:               "",
		ReportParamQuery: emptyQuery,
	}
	_, err = s.service.GetMyReportHistory(s.getContextForUser(userA), req)
	assert.Error(s.T(), err)

	s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
		Return(nil, nil).AnyTimes()
	emptyQuery = &apiV2.RawQuery{Query: ""}
	req = &apiV2.GetReportHistoryRequest{
		Id:               "test_report_config",
		ReportParamQuery: emptyQuery,
	}

	_, err = s.service.GetMyReportHistory(s.ctx, req)
	assert.Error(s.T(), err)
}

func (s *ReportServiceTestSuite) TestAuthz() {
	status := &storage.ReportStatus{
		ErrorMsg: "Error msg",
	}

	snapshot := &storage.ReportSnapshot{
		ReportId:     "test_report",
		ReportStatus: status,
	}
	snapshotDS := reportSnapshotDSMocks.NewMockDataStore(s.mockCtrl)
	snapshotDS.EXPECT().Get(gomock.Any(), gomock.Any()).Return(snapshot, true, nil).AnyTimes()
	metadataSlice := []*storage.ReportSnapshot{snapshot}
	snapshotDS.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).Return(metadataSlice, nil).AnyTimes()
	svc := serviceImpl{snapshotDatastore: snapshotDS}
	testutils.AssertAuthzWorks(s.T(), &svc)
}

// TestAuthzPermissions verifies that each reporting API method enforces the correct permissions.
// View-based report methods require only View Image + View Deployment (matching the CVE Results
// page) while collection-based report management requires WorkflowAdministration.
func (s *ReportServiceTestSuite) TestAuthzPermissions() {
	svc := &serviceImpl{}

	ctxWithPerms := func(perms map[string]storage.Access) context.Context {
		mockID := mockIdentity.NewMockIdentity(s.mockCtrl)
		mockID.EXPECT().Permissions().Return(perms).AnyTimes()
		return authn.ContextWithIdentity(context.Background(), mockID, s.T())
	}

	// viewImageDeployment is the minimum permission set for view-based report APIs —
	// the same permissions required to view CVE results in the UI.
	viewImageDeployment := map[string]storage.Access{
		"Image":      storage.Access_READ_ACCESS,
		"Deployment": storage.Access_READ_ACCESS,
	}
	// modifyWorkflow is required for collection-based report lifecycle operations.
	modifyWorkflow := map[string]storage.Access{
		"WorkflowAdministration": storage.Access_READ_WRITE_ACCESS,
		"Image":                  storage.Access_READ_ACCESS,
		"Deployment":             storage.Access_READ_ACCESS,
	}
	// viewWorkflow is required for read-only collection-based report APIs.
	viewWorkflow := map[string]storage.Access{
		"WorkflowAdministration": storage.Access_READ_ACCESS,
		"Image":                  storage.Access_READ_ACCESS,
		"Deployment":             storage.Access_READ_ACCESS,
	}
	// viewImageOnly is insufficient for view-based report APIs since Deployment access is missing.
	viewImageOnly := map[string]storage.Access{
		"Image": storage.Access_READ_ACCESS,
	}
	// deploymentOnly has no Image access, so it is denied by any report API that requires View Image.
	deploymentOnly := map[string]storage.Access{
		"Deployment": storage.Access_READ_ACCESS,
	}

	testCases := map[string]struct {
		method       string
		allowedPerms map[string]storage.Access
		deniedPerms  map[string]storage.Access
	}{
		// View-based report APIs require View Image + View Deployment; no WorkflowAdministration needed.
		"PostViewBasedReport allowed with View Image+Deployment, denied without Deployment": {
			method:       apiV2.ReportService_PostViewBasedReport_FullMethodName,
			allowedPerms: viewImageDeployment,
			deniedPerms:  viewImageOnly,
		},
		"GetViewBasedReportHistory allowed with View Image+Deployment, denied without Deployment": {
			method:       apiV2.ReportService_GetViewBasedReportHistory_FullMethodName,
			allowedPerms: viewImageDeployment,
			deniedPerms:  viewImageOnly,
		},
		"GetViewBasedMyReportHistory allowed with View Image+Deployment, denied without Deployment": {
			method:       apiV2.ReportService_GetViewBasedMyReportHistory_FullMethodName,
			allowedPerms: viewImageDeployment,
			deniedPerms:  viewImageOnly,
		},
		// CancelReport and DeleteReport only require View Image (per-user job operations).
		"CancelReport allowed with View Image, denied without Image": {
			method:       apiV2.ReportService_CancelReport_FullMethodName,
			allowedPerms: viewImageOnly,
			deniedPerms:  deploymentOnly,
		},
		// Collection-based report APIs require WorkflowAdministration; View Image+Deployment alone is insufficient.
		"RunReport requires Modify WorkflowAdministration, denied with View Image+Deployment only": {
			method:       apiV2.ReportService_RunReport_FullMethodName,
			allowedPerms: modifyWorkflow,
			deniedPerms:  viewImageDeployment,
		},
		"DeleteReport allowed with View Image, denied without Image": {
			method:       apiV2.ReportService_DeleteReport_FullMethodName,
			allowedPerms: viewImageOnly,
			deniedPerms:  deploymentOnly,
		},
		"ListReportConfigurations requires View WorkflowAdministration, denied without it": {
			method:       apiV2.ReportService_ListReportConfigurations_FullMethodName,
			allowedPerms: viewWorkflow,
			deniedPerms:  viewImageOnly,
		},
		"GetReportStatus requires View WorkflowAdministration, denied without it": {
			method:       apiV2.ReportService_GetReportStatus_FullMethodName,
			allowedPerms: viewWorkflow,
			deniedPerms:  viewImageDeployment,
		},
		"GetReportHistory requires View WorkflowAdministration, denied without it": {
			method:       apiV2.ReportService_GetReportHistory_FullMethodName,
			allowedPerms: viewWorkflow,
			deniedPerms:  viewImageDeployment,
		},
	}

	for name, tc := range testCases {
		s.T().Run(name, func(t *testing.T) {
			_, err := svc.AuthFuncOverride(ctxWithPerms(tc.allowedPerms), tc.method)
			assert.NoError(t, err, "should be allowed with sufficient permissions")

			_, err = svc.AuthFuncOverride(ctxWithPerms(tc.deniedPerms), tc.method)
			assert.Error(t, err, "should be denied with insufficient permissions")
		})
	}
}

func (s *ReportServiceTestSuite) TestRunReport() {
	reportConfig := fixtures.GetValidReportConfigWithMultipleNotifiersV2()
	notifierIDs := make([]string, 0, len(reportConfig.GetNotifiers()))
	notifiers := make([]*storage.Notifier, 0, len(reportConfig.GetNotifiers()))
	for _, nc := range reportConfig.GetNotifiers() {
		notifierIDs = append(notifierIDs, nc.GetId())
		notifiers = append(notifiers, &storage.Notifier{
			Id:   nc.GetEmailConfig().GetNotifierId(),
			Name: nc.GetEmailConfig().GetNotifierId(),
		})
	}
	collection := &storage.ResourceCollection{
		Id: reportConfig.GetResourceScope().GetCollectionId(),
	}

	user := &storage.SlimUser{
		Id:   "uid",
		Name: "name",
	}
	accessScope := &storage.SimpleAccessScope{
		Rules: &storage.SimpleAccessScope_Rules{
			IncludedClusters: []string{"cluster-1"},
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{
				{ClusterName: "cluster-2", NamespaceName: "namespace-2"},
			},
		},
	}

	mockID := mockIdentity.NewMockIdentity(s.mockCtrl)
	mockID.EXPECT().UID().Return(user.GetId()).AnyTimes()
	mockID.EXPECT().FullName().Return(user.GetName()).AnyTimes()
	mockID.EXPECT().FriendlyName().Return(user.GetName()).AnyTimes()

	mockRole := permissionsMocks.NewMockResolvedRole(s.mockCtrl)
	mockRole.EXPECT().GetAccessScope().Return(accessScope).AnyTimes()
	mockID.EXPECT().Roles().Return([]permissions.ResolvedRole{mockRole}).AnyTimes()
	userContext := authn.ContextWithIdentity(s.ctx, mockID, s.T())

	testCases := []struct {
		desc    string
		req     *apiV2.RunReportRequest
		ctx     context.Context
		mockGen func()
		isError bool
		resp    *apiV2.RunReportResponse
	}{
		{
			desc: "Report config ID empty",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           "",
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx:     userContext,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "User info not present in context",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx:     s.ctx,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Report config not found",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx: userContext,
			mockGen: func() {
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), reportConfig.GetId()).
					Return(nil, false, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Collection not found",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx: userContext,
			mockGen: func() {
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), reportConfig.GetId()).
					Return(reportConfig, true, nil).Times(1)
				s.collectionDataStore.EXPECT().Get(gomock.Any(), reportConfig.GetResourceScope().GetCollectionId()).
					Return(nil, false, nil)
			},
			isError: true,
		},
		{
			desc: "One of the notifiers not found",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx: userContext,
			mockGen: func() {
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), reportConfig.GetId()).
					Return(reportConfig, true, nil).Times(1)
				s.collectionDataStore.EXPECT().Get(gomock.Any(), reportConfig.GetResourceScope().GetCollectionId()).
					Return(collection, true, nil).Times(1)
				s.notifierDataStore.EXPECT().GetManyNotifiers(gomock.Any(), notifierIDs).
					Return([]*storage.Notifier{notifiers[0]}, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Successful submission; Notification method email",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_EMAIL,
			},
			ctx: userContext,
			mockGen: func() {
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), reportConfig.GetId()).
					Return(reportConfig, true, nil).Times(1)
				s.collectionDataStore.EXPECT().Get(gomock.Any(), reportConfig.GetResourceScope().GetCollectionId()).
					Return(collection, true, nil).Times(1)
				s.notifierDataStore.EXPECT().GetManyNotifiers(gomock.Any(), notifierIDs).
					Return(notifiers, nil).Times(1)
				s.scheduler.EXPECT().SubmitReportRequest(gomock.Any(), gomock.Any(), false).
					Return("reportID", nil).Times(1)
			},
			isError: false,
			resp: &apiV2.RunReportResponse{
				ReportConfigId: reportConfig.GetId(),
				ReportId:       "reportID",
			},
		},
		{
			desc: "Successful submission; Notification method download",
			req: &apiV2.RunReportRequest{
				ReportConfigId:           reportConfig.GetId(),
				ReportNotificationMethod: apiV2.NotificationMethod_DOWNLOAD,
			},
			ctx: userContext,
			mockGen: func() {
				s.reportConfigDataStore.EXPECT().GetReportConfiguration(gomock.Any(), reportConfig.GetId()).
					Return(reportConfig, true, nil).Times(1)
				s.collectionDataStore.EXPECT().Get(gomock.Any(), reportConfig.GetResourceScope().GetCollectionId()).
					Return(collection, true, nil).Times(1)
				s.notifierDataStore.EXPECT().GetManyNotifiers(gomock.Any(), notifierIDs).
					Return(notifiers, nil).Times(1)
				s.scheduler.EXPECT().SubmitReportRequest(gomock.Any(), gomock.Any(), false).
					Return("reportID", nil).Times(1)
			},
			isError: false,
			resp: &apiV2.RunReportResponse{
				ReportConfigId: reportConfig.GetId(),
				ReportId:       "reportID",
			},
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				s.Run(name, func() {
					if acmAccessControlDelegationEnabled {
						s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}

					tc.mockGen()
					ctx := tc.ctx
					if acmAccessControlDelegationEnabled {
						identity := authn.IdentityFromContextOrNil(ctx)
						if identity != nil {
							ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
						}
					}
					response, err := s.service.RunReport(ctx, tc.req)
					if tc.isError {
						s.Error(err)
					} else {
						s.NoError(err)
						protoassert.Equal(s.T(), tc.resp, response)
					}
				})
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestCancelReport() {
	reportSnapshot := fixtures.GetReportSnapshot()
	reportSnapshot.ReportId = uuid.NewV4().String()
	reportSnapshot.ReportStatus.RunState = storage.ReportStatus_WAITING
	user := reportSnapshot.GetRequester()
	userContext := s.getContextForUser(user)

	testCases := []struct {
		desc    string
		req     *apiV2.ResourceByID
		ctx     context.Context
		mockGen func()
		isError bool
	}{
		{
			desc: "Empty Report ID",
			req: &apiV2.ResourceByID{
				Id: "",
			},
			ctx:     userContext,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "User info not present in context",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx:     s.ctx,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Report ID not found",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(nil, false, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report requester id and cancelling user id mismatch",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.Requester = &storage.SlimUser{
					Id:   reportSnapshot.GetRequester().GetId() + "-1",
					Name: reportSnapshot.GetRequester().GetName() + "-1",
				}
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report is already delivered",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_DELIVERED
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report is already generated",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_GENERATED
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report already in PREPARING state",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_PREPARING
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
				s.scheduler.EXPECT().CancelReportRequest(gomock.Any(), reportSnapshot.GetReportId()).
					Return(true, nil).Times(1)
			},
			isError: false,
		},
		{
			desc: "Report in PREPARING state but no longer in running map",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_PREPARING
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
				s.scheduler.EXPECT().CancelReportRequest(gomock.Any(), reportSnapshot.GetReportId()).
					Return(false, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Scheduler error while cancelling request",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(reportSnapshot, true, nil).Times(1)
				s.scheduler.EXPECT().CancelReportRequest(gomock.Any(), gomock.Any()).
					Return(false, errors.New("Datastore error")).Times(1)
			},
			isError: true,
		},
		{
			desc: "Scheduler couldn't find report ID in queue",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(reportSnapshot, true, nil).Times(1)
				s.scheduler.EXPECT().CancelReportRequest(gomock.Any(), gomock.Any()).
					Return(false, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Request cancelled",
			req: &apiV2.ResourceByID{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(reportSnapshot, true, nil).Times(1)
				s.scheduler.EXPECT().CancelReportRequest(gomock.Any(), gomock.Any()).
					Return(true, nil).Times(1)
			},
			isError: false,
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			tc.mockGen()
			response, err := s.service.CancelReport(tc.ctx, tc.req)
			if tc.isError {
				s.Error(err)
			} else {
				s.NoError(err)
				protoassert.Equal(s.T(), &apiV2.Empty{}, response)
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestDeleteReport() {
	reportSnapshot := fixtures.GetReportSnapshot()
	reportSnapshot.ReportId = uuid.NewV4().String()
	reportSnapshot.ReportConfigurationId = uuid.NewV4().String()
	reportSnapshot.ReportStatus.RunState = storage.ReportStatus_DELIVERED
	reportSnapshot.ReportStatus.ReportNotificationMethod = storage.ReportStatus_DOWNLOAD
	user := reportSnapshot.GetRequester()
	userContext := s.getContextForUser(user)
	blobName := common.GetReportBlobPath(reportSnapshot.GetReportConfigurationId(), reportSnapshot.GetReportId())

	testCases := []struct {
		desc    string
		req     *apiV2.DeleteReportRequest
		ctx     context.Context
		mockGen func()
		isError bool
	}{
		{
			desc: "Empty Report ID",
			req: &apiV2.DeleteReportRequest{
				Id: "",
			},
			ctx:     userContext,
			isError: true,
		},
		{
			desc: "User info not present in context",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx:     s.ctx,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Report ID not found",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(nil, false, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Delete requester user id and report requester user id mismatch",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.Requester = &storage.SlimUser{
					Id:   reportSnapshot.GetRequester().GetId() + "-1",
					Name: reportSnapshot.GetRequester().GetName() + "-1",
				}
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report was not generated",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.ReportNotificationMethod = storage.ReportStatus_EMAIL
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Report job has not completed",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_PREPARING
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
		{
			desc: "Delete blob failed",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(reportSnapshot, true, nil).Times(1)
				s.blobStore.EXPECT().Delete(gomock.Any(), blobName).Times(1).Return(errors.New(""))
			},
			isError: true,
		},
		{
			desc: "Report deleted",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), reportSnapshot.GetReportId()).
					Return(reportSnapshot, true, nil).Times(1)
				s.blobStore.EXPECT().Delete(gomock.Any(), blobName).Times(1).Return(nil)
			},
			isError: false,
		},
		{
			desc: "Generated but not downloaded report deleted",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.ReportStatus.RunState = storage.ReportStatus_GENERATED
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), snap.GetReportId()).
					Return(snap, true, nil).Times(1)
				s.blobStore.EXPECT().Delete(gomock.Any(), blobName).Times(1).Return(nil)
			},
			isError: false,
		},
		{
			desc: "Node vulnerability snapshot is rejected",
			req: &apiV2.DeleteReportRequest{
				Id: reportSnapshot.GetReportId(),
			},
			ctx: userContext,
			mockGen: func() {
				snap := reportSnapshot.CloneVT()
				snap.Type = storage.ReportSnapshot_NODE_VULNERABILITY
				s.reportSnapshotDataStore.EXPECT().Get(gomock.Any(), snap.GetReportId()).
					Return(snap, true, nil).Times(1)
			},
			isError: true,
		},
	}
	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			if tc.mockGen != nil {
				tc.mockGen()
			}
			response, err := s.service.DeleteReport(tc.ctx, tc.req)
			if tc.isError {
				s.Error(err)
			} else {
				s.NoError(err)
				protoassert.Equal(s.T(), &apiV2.Empty{}, response)
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestPostViewBasedReport() {
	user := &storage.SlimUser{
		Id:   "test-user-id",
		Name: "test-user-name",
	}
	userContext := s.getContextForUser(user)

	validRequest := &apiV2.ReportRequestViewBased{
		Type: apiV2.ReportRequestViewBased_VULNERABILITY,
		Filter: &apiV2.ReportRequestViewBased_ViewBasedVulnReportFilters{
			ViewBasedVulnReportFilters: &apiV2.ViewBasedVulnerabilityReportFilters{
				Query: "CVE Severity:CRITICAL",
			},
		},
		AreaOfConcern: "User Workloads",
	}

	testCases := []struct {
		desc    string
		req     *apiV2.ReportRequestViewBased
		ctx     context.Context
		mockGen func()
		isError bool
		resp    *apiV2.RunReportResponseViewBased
	}{
		{
			desc:    "Nil request",
			req:     nil,
			ctx:     userContext,
			mockGen: func() {},
			isError: true,
		},
		{
			desc:    "User info not present in context",
			req:     validRequest,
			ctx:     s.ctx,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Unsupported report type",
			req: &apiV2.ReportRequestViewBased{
				Type: 1,
				Filter: &apiV2.ReportRequestViewBased_ViewBasedVulnReportFilters{
					ViewBasedVulnReportFilters: &apiV2.ViewBasedVulnerabilityReportFilters{
						Query: "",
					},
				},
			},
			ctx:     userContext,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Missing view-based vulnerability report filters",
			req: &apiV2.ReportRequestViewBased{
				Type:   apiV2.ReportRequestViewBased_VULNERABILITY,
				Filter: nil,
			},
			ctx:     userContext,
			mockGen: func() {},
			isError: true,
		},
		{
			desc: "Scheduler error",
			req:  validRequest,
			ctx:  userContext,
			mockGen: func() {
				s.scheduler.EXPECT().SubmitReportRequest(gomock.Any(), gomock.Any(), false).
					Return("", errors.New("scheduler error")).Times(1)
			},
			isError: true,
		},
		{
			desc: "Successful submission with all fields",
			req:  validRequest,
			ctx:  userContext,
			mockGen: func() {
				s.scheduler.EXPECT().SubmitReportRequest(gomock.Any(), gomock.Any(), false).
					Return("reportID123", nil).Times(1)
			},
			isError: false,
			resp: &apiV2.RunReportResponseViewBased{
				ReportID: "reportID123",
			},
		},
		{
			desc: "Successful submission with only deployed images",
			req: &apiV2.ReportRequestViewBased{
				Type: apiV2.ReportRequestViewBased_VULNERABILITY,
				Filter: &apiV2.ReportRequestViewBased_ViewBasedVulnReportFilters{
					ViewBasedVulnReportFilters: &apiV2.ViewBasedVulnerabilityReportFilters{
						Query: "CVE Severity:CRITICAL,IMPORTANT",
					},
				},
				AreaOfConcern: "High severity vulnerabilities",
			},
			ctx: userContext,
			mockGen: func() {
				s.scheduler.EXPECT().SubmitReportRequest(gomock.Any(), gomock.Any(), false).
					Return("reportID789", nil).Times(1)
			},
			isError: false,
			resp: &apiV2.RunReportResponseViewBased{
				ReportID: "reportID789",
			},
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				s.Run(name, func() {
					if acmAccessControlDelegationEnabled {
						s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					tc.mockGen()
					ctx := tc.ctx
					if acmAccessControlDelegationEnabled {
						identity := authn.IdentityFromContextOrNil(ctx)
						if identity != nil {
							ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
						}
					}
					response, err := s.service.PostViewBasedReport(ctx, tc.req)
					if tc.isError {
						s.Error(err)
					} else {
						s.NoError(err)
						s.Equal(response.GetReportID(), tc.resp.GetReportID())
					}
				})
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestGetViewBasedReportHistory() {
	testCases := []struct {
		desc    string
		req     *apiV2.GetViewBasedReportHistoryRequest
		mockGen func()
		isError bool
	}{
		{
			desc: "Datastore error",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: ""},
			},
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return(nil, errors.New("datastore error")).Times(1)
			},
			isError: true,
		},
		{
			desc: "Successful request with empty query",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: ""},
			},
			mockGen: func() {
				reportSnapshot := &storage.ReportSnapshot{
					ReportId:              "test-report-id",
					ReportConfigurationId: "test-config-id",
					Name:                  "View Based Report",
					ReportStatus: &storage.ReportStatus{
						ErrorMsg:                 "",
						ReportNotificationMethod: storage.ReportStatus_DOWNLOAD,
						RunState:                 storage.ReportStatus_GENERATED,
						ReportRequestType:        storage.ReportStatus_VIEW_BASED,
					},
				}
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return([]*storage.ReportSnapshot{reportSnapshot}, nil).Times(1)
				s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
			},
			isError: false,
		},
		{
			desc: "Successful request with custom query",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: "Report Name:test"},
			},
			mockGen: func() {
				reportSnapshot := &storage.ReportSnapshot{
					ReportId:              "test-report-id",
					ReportConfigurationId: "test-config-id",
					Name:                  "View Based Test Report",
					ReportStatus: &storage.ReportStatus{
						ErrorMsg:                 "",
						ReportNotificationMethod: storage.ReportStatus_DOWNLOAD,
						RunState:                 storage.ReportStatus_GENERATED,
						ReportRequestType:        storage.ReportStatus_VIEW_BASED,
					},
				}
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return([]*storage.ReportSnapshot{reportSnapshot}, nil).Times(1)
				s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
			},
			isError: false,
		},
		{
			desc: "Successful request with pagination",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{
					Query: "",
					Pagination: &apiV2.Pagination{
						Limit:  10,
						Offset: 0,
					},
				},
			},
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return([]*storage.ReportSnapshot{}, nil).Times(1)
				s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
			},
			isError: false,
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			if tc.mockGen != nil {
				tc.mockGen()
			}
			response, err := s.service.GetViewBasedReportHistory(s.ctx, tc.req)
			if tc.isError {
				s.Error(err)
				s.Nil(response)
			} else {
				s.NoError(err)
				s.NotNil(response)
				s.NotNil(response.GetReportSnapshots())
			}
		})
	}
}

func (s *ReportServiceTestSuite) TestGetViewBasedMyReportHistory() {
	userA := &storage.SlimUser{
		Id:   "user-a",
		Name: "user-a",
	}
	userContext := s.getContextForUser(userA)

	testCases := []struct {
		desc    string
		req     *apiV2.GetViewBasedReportHistoryRequest
		ctx     context.Context
		mockGen func()
		isError bool
	}{
		{
			desc: "User info not present in context",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: ""},
			},
			ctx:     s.ctx,
			isError: true,
		},
		{
			desc: "Datastore error",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: ""},
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return(nil, errors.New("datastore error")).Times(1)
			},
			isError: true,
		},
		{
			desc: "Successful request with empty query",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{Query: ""},
			},
			ctx: userContext,
			mockGen: func() {
				reportSnapshot := &storage.ReportSnapshot{
					ReportId:              "test-report-id",
					ReportConfigurationId: "test-config-id",
					Name:                  "My View Based Report",
					ReportStatus: &storage.ReportStatus{
						ErrorMsg:                 "",
						ReportNotificationMethod: storage.ReportStatus_DOWNLOAD,
						RunState:                 storage.ReportStatus_GENERATED,
						ReportRequestType:        storage.ReportStatus_VIEW_BASED,
					},
					Requester: userA,
				}
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return([]*storage.ReportSnapshot{reportSnapshot}, nil).Times(1)
				s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
			},
			isError: false,
		},
		{
			desc: "Successful request with pagination",
			req: &apiV2.GetViewBasedReportHistoryRequest{
				ReportParamQuery: &apiV2.RawQuery{
					Query: "",
					Pagination: &apiV2.Pagination{
						Limit:  5,
						Offset: 10,
					},
				},
			},
			ctx: userContext,
			mockGen: func() {
				s.reportSnapshotDataStore.EXPECT().SearchReportSnapshots(gomock.Any(), gomock.Any()).
					Return([]*storage.ReportSnapshot{}, nil).Times(1)
				s.blobStore.EXPECT().Search(gomock.Any(), gomock.Any()).Return([]search.Result{}, nil).AnyTimes()
			},
			isError: false,
		},
	}

	for _, tc := range testCases {
		s.T().Run(tc.desc, func(t *testing.T) {
			if tc.mockGen != nil {
				tc.mockGen()
			}
			response, err := s.service.(*serviceImpl).GetViewBasedMyReportHistory(tc.ctx, tc.req)
			if tc.isError {
				s.Error(err)
				s.Nil(response)
			} else {
				s.NoError(err)
				s.NotNil(response)
				s.NotNil(response.GetReportSnapshots())
			}
		})
	}
}

func (s *ReportServiceTestSuite) getContextForUser(user *storage.SlimUser) context.Context {
	mockID := mockIdentity.NewMockIdentity(s.mockCtrl)
	mockID.EXPECT().UID().Return(user.GetId()).AnyTimes()
	mockID.EXPECT().FullName().Return(user.GetName()).AnyTimes()
	mockID.EXPECT().FriendlyName().Return(user.GetName()).AnyTimes()

	// Create a mock role with a default access scope for testing
	accessScope := &storage.SimpleAccessScope{
		Rules: &storage.SimpleAccessScope_Rules{
			IncludedClusters: []string{"cluster-1"},
			IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{
				{ClusterName: "cluster-2", NamespaceName: "namespace-2"},
			},
		},
	}
	mockRole := permissionsMocks.NewMockResolvedRole(s.mockCtrl)
	mockRole.EXPECT().GetAccessScope().Return(accessScope).AnyTimes()
	mockID.EXPECT().Roles().Return([]permissions.ResolvedRole{mockRole}).AnyTimes()

	return authn.ContextWithIdentity(s.ctx, mockID, s.T())
}

func queryHasFieldValue(q *v1.Query, field search.FieldLabel, want string) bool {
	found := false
	search.ApplyFnToAllBaseQueries(q, func(bq *v1.BaseQuery) {
		mfQ, ok := bq.GetQuery().(*v1.BaseQuery_MatchFieldQuery)
		if !ok {
			return
		}
		if mfQ.MatchFieldQuery.GetField() == field.String() && strings.Contains(mfQ.MatchFieldQuery.GetValue(), want) {
			found = true
		}
	})
	return found
}
