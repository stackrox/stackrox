package validation

import (
	"testing"

	notifierDSMocks "github.com/stackrox/rox/central/notifier/datastore/mocks"
	reportConfigDSMocks "github.com/stackrox/rox/central/reports/config/datastore/mocks"
	snapshotDSMocks "github.com/stackrox/rox/central/reports/snapshot/datastore/mocks"
	collectionDSMocks "github.com/stackrox/rox/central/resourcecollection/datastore/mocks"
	rolePkg "github.com/stackrox/rox/central/role"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/grpc/authn"
	authnMocks "github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

var (
	noStdFilter  = &storage.VulnerabilityReportFilters{}
	noNodeFilter = &storage.NodeVulnerabilityReportFilters{}

	testCreator = &storage.SlimUser{Id: "creator-1", Name: "Config Creator"}

	testCustomScope = &storage.SimpleAccessScope{
		Id: "custom-access-scope",
		Rules: &storage.SimpleAccessScope_Rules{
			IncludedClusterIds: []string{"cluster-a"},
		},
	}

	notifierConfigs = []*storage.NotifierConfiguration{emailNotifierConf("notifier-1")}
)

func emailNotifierConf(id string) *storage.NotifierConfiguration {
	return &storage.NotifierConfiguration{
		NotifierConfig: &storage.NotifierConfiguration_EmailConfig{
			EmailConfig: &storage.EmailNotifierConfiguration{
				NotifierId:   id,
				MailingLists: []string{"user@example.com"},
			},
		},
		Ref: &storage.NotifierConfiguration_Id{Id: id},
	}
}

func reportConfigForTests(
	filters *storage.VulnerabilityReportFilters,
	notifiers []*storage.NotifierConfiguration,
	creator *storage.SlimUser,
) *storage.ReportConfiguration {
	return &storage.ReportConfiguration{
		Id:   "vuln-report-config-1",
		Name: "Vulnerability Report",
		Type: storage.ReportConfiguration_VULNERABILITY,
		ResourceScope: &storage.ResourceScope{
			ScopeReference: &storage.ResourceScope_CollectionId{CollectionId: "collection-1"},
		},
		Filter: &storage.ReportConfiguration_VulnReportFilters{
			VulnReportFilters: filters,
		},
		Notifiers: notifiers,
		Creator:   creator,
	}
}

func nodeReportConfigForTests(
	filters *storage.NodeVulnerabilityReportFilters,
	notifiers []*storage.NotifierConfiguration,
	creator *storage.SlimUser,
) *storage.ReportConfiguration {
	return &storage.ReportConfiguration{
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
			NodeVulnReportFilters: filters,
		},
		Notifiers: notifiers,
		Creator:   creator,
	}
}

func baseOnDemandRequesterIdentity(ctrl *gomock.Controller) *authnMocks.MockIdentity {
	identity := authnMocks.NewMockIdentity(ctrl)
	identity.EXPECT().UID().Return("on-demand-user").AnyTimes()
	identity.EXPECT().FullName().Return("On Demand User").AnyTimes()
	identity.EXPECT().FriendlyName().Return("on-demand-user").AnyTimes()
	return identity
}

func onDemandRequesterIdentityWithoutRole(ctrl *gomock.Controller) authn.Identity {
	identity := baseOnDemandRequesterIdentity(ctrl)
	identity.EXPECT().Roles().Times(1).Return(nil)
	return identity
}

// onDemandRequesterIdentityWithScopeLessRole returns an identity mock for on-demand requests. Roles must
// be expected separately since not all request types consult them.
func onDemandRequesterIdentityWithScopeLessRole(ctrl *gomock.Controller) authn.Identity {
	role := permissionsMocks.NewMockResolvedRole(ctrl)
	role.EXPECT().GetAccessScope().Return(nil).Times(1)
	identity := baseOnDemandRequesterIdentity(ctrl)
	identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)
	return identity
}

// onDemandRequesterIdentityWithCustomScopedRole returns an identity mock for on-demand requests. Roles must
// be expected separately since not all request types consult them.
func onDemandRequesterIdentityWithCustomScopedRole(ctrl *gomock.Controller) authn.Identity {
	role := permissionsMocks.NewMockResolvedRole(ctrl)
	role.EXPECT().GetAccessScope().Return(testCustomScope).Times(1)
	identity := baseOnDemandRequesterIdentity(ctrl)
	identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)
	return identity
}

// onDemandRequesterIdentityWithFullScopeRole returns an identity mock for on-demand requests. Roles must
// be expected separately since not all request types consult them.
func onDemandRequesterIdentityWithFullScopeRole(ctrl *gomock.Controller) authn.Identity {
	role := permissionsMocks.NewMockResolvedRole(ctrl)
	role.EXPECT().GetAccessScope().Return(rolePkg.AccessScopeIncludeAll).Times(1)
	identity := baseOnDemandRequesterIdentity(ctrl)
	identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)
	return identity
}

// onDemandRequesterIdentityNoRoleRequest returns an identity mock for on-demand requests. Roles must
// be expected separately since not all request types consult them.
func onDemandRequesterIdentityNoRoleRequest(ctrl *gomock.Controller) authn.Identity {
	return baseOnDemandRequesterIdentity(ctrl)
}

func rawIdentity(ctrl *gomock.Controller) authn.Identity {
	return authnMocks.NewMockIdentity(ctrl)
}

func standardSnapshotScopeRuleExtractor(snapshot *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules {
	return snapshot.GetVulnReportFilters().GetAccessScopeRules()
}

func nodeSnapshotScopeRuleExtractor(snapshot *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules {
	return snapshot.GetNodeVulnReportFilters().GetAccessScopeRules()
}

func standardConfigScopeRuleExtractor(config *storage.ReportConfiguration) []*storage.SimpleAccessScope_Rules {
	return config.GetVulnReportFilters().GetAccessScopeRules()
}

func nodeConfigScopeRuleExtractor(config *storage.ReportConfiguration) []*storage.SimpleAccessScope_Rules {
	return config.GetNodeVulnReportFilters().GetAccessScopeRules()
}

type reportValidatorAndMocks struct {
	mockCtrl *gomock.Controller

	reportConfigDS *reportConfigDSMocks.MockDataStore
	snapshotDS     *snapshotDSMocks.MockDataStore
	collectionDS   *collectionDSMocks.MockDataStore
	notifierDS     *notifierDSMocks.MockDataStore

	validator *Validator
}

func getValidatorAndMocks(t *testing.T) *reportValidatorAndMocks {
	result := &reportValidatorAndMocks{}

	result.mockCtrl = gomock.NewController(t)
	result.reportConfigDS = reportConfigDSMocks.NewMockDataStore(result.mockCtrl)
	result.snapshotDS = snapshotDSMocks.NewMockDataStore(result.mockCtrl)
	result.collectionDS = collectionDSMocks.NewMockDataStore(result.mockCtrl)
	result.notifierDS = notifierDSMocks.NewMockDataStore(result.mockCtrl)

	result.validator = New(result.reportConfigDS, result.snapshotDS, result.collectionDS, result.notifierDS)

	return result
}

func (m *reportValidatorAndMocks) setupMocks(config *storage.ReportConfiguration, collectionID string) {
	m.reportConfigDS.EXPECT().
		GetReportConfiguration(gomock.Any(), config.GetId()).
		Return(config, true, nil)
	if collectionID != "" {
		m.collectionDS.EXPECT().
			Get(gomock.Any(), collectionID).
			Return(&storage.ResourceCollection{Id: collectionID, Name: "Collection One"}, true, nil)
	}
	m.notifierDS.EXPECT().
		GetManyNotifiers(gomock.Any(), []string{"notifier-1"}).
		Return([]*storage.Notifier{{Id: "notifier-1", Name: "Email Notifier"}}, nil)
}

// TestValidateAndGenerateReportRequestOnDemandExtractsAccessScopeRules covers
// the ON_DEMAND branches of generateReportSnapshot for both report types: the
// generated snapshot must carry the access scope rules extracted from the
// requesting identity's roles via common.ExtractAccessScopeRules.
func TestValidateAndGenerateReportRequestOnDemandExtractsAccessScopeRules(t *testing.T) {
	tests := map[string]struct {
		config *storage.ReportConfiguration
		// snapshotRules returns the access scope rules carried by the generated snapshot's report filters.
		snapshotRules func(snap *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules
		// configRules returns the access scope rules of the stored configuration's filters.
		configRules func(config *storage.ReportConfiguration) []*storage.SimpleAccessScope_Rules
	}{
		"vulnerability report": {
			config:        reportConfigForTests(noStdFilter, notifierConfigs, testCreator),
			snapshotRules: standardSnapshotScopeRuleExtractor,
			configRules:   standardConfigScopeRuleExtractor,
		},
		"node vulnerability report": {
			config:        nodeReportConfigForTests(noNodeFilter, notifierConfigs, testCreator),
			snapshotRules: nodeSnapshotScopeRuleExtractor,
			configRules:   nodeConfigScopeRuleExtractor,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(it *testing.T) {
			validatorAndMocks := getValidatorAndMocks(it)
			validatorAndMocks.setupMocks(tc.config, tc.config.GetResourceScope().GetCollectionId())

			identity := onDemandRequesterIdentityWithCustomScopedRole(validatorAndMocks.mockCtrl)

			reportReq, err := validatorAndMocks.validator.ValidateAndGenerateReportRequest(it.Context(),
				tc.config.GetId(), storage.ReportStatus_EMAIL, storage.ReportStatus_ON_DEMAND, identity)
			require.NoError(it, err)

			snapshot := reportReq.ReportSnapshot
			require.NotNil(it, snapshot)

			// On-demand reports are attributed to the requesting identity...
			assert.Equal(it, "on-demand-user", snapshot.GetRequester().GetId())
			assert.Equal(it, "On Demand User", snapshot.GetRequester().GetName())
			assert.Equal(it, storage.ReportStatus_ON_DEMAND, snapshot.GetReportStatus().GetReportRequestType())
			assert.Equal(it, storage.ReportStatus_WAITING, snapshot.GetReportStatus().GetRunState())
			// ...and carry the access scope rules extracted from that identity's roles.
			protoassert.SlicesEqual(it, []*storage.SimpleAccessScope_Rules{testCustomScope.GetRules()}, tc.snapshotRules(snapshot))
			// The snapshot works on a clone: the stored configuration's filters must stay untouched.
			assert.Empty(it, tc.configRules(tc.config))
		})
	}
}

// TestValidateAndGenerateReportRequestScheduledSkipsAccessScopeExtraction covers
// the SCHEDULED branches of generateReportSnapshot: the requester falls back to
// the report configuration creator and the identity's roles are never consulted,
// so no access scope rules are extracted.
func TestValidateAndGenerateReportRequestScheduledSkipsAccessScopeExtraction(t *testing.T) {
	tests := map[string]struct {
		config *storage.ReportConfiguration
		// snapshotRules returns the access scope rules carried by the generated snapshot's report filters.
		snapshotRules func(snap *storage.ReportSnapshot) []*storage.SimpleAccessScope_Rules
	}{
		"vulnerability report": {
			config:        reportConfigForTests(noStdFilter, notifierConfigs, testCreator),
			snapshotRules: standardSnapshotScopeRuleExtractor,
		},
		"node vulnerability report": {
			config:        nodeReportConfigForTests(noNodeFilter, notifierConfigs, testCreator),
			snapshotRules: nodeSnapshotScopeRuleExtractor,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(it *testing.T) {
			validatorAndMocks := getValidatorAndMocks(it)

			validatorAndMocks.setupMocks(tc.config, tc.config.GetResourceScope().GetCollectionId())

			// No expectations are set on the identity: scheduled reports must not
			// consult the requester's roles, so any call fails the test.
			identity := authnMocks.NewMockIdentity(validatorAndMocks.mockCtrl)

			reportReq, err := validatorAndMocks.validator.ValidateAndGenerateReportRequest(it.Context(),
				tc.config.GetId(), storage.ReportStatus_EMAIL, storage.ReportStatus_SCHEDULED, identity)
			require.NoError(it, err)

			snapshot := reportReq.ReportSnapshot
			require.NotNil(it, snapshot)

			assert.Equal(it, storage.ReportStatus_SCHEDULED, snapshot.GetReportStatus().GetReportRequestType())
			// Scheduled reports are attributed to the configuration creator...
			protoassert.Equal(it, tc.config.GetCreator(), snapshot.GetRequester())
			// ...and carry no access scope rules.
			assert.Empty(it, tc.snapshotRules(snapshot))
		})
	}
}

// TestGenerateReportSnapshotAccessScopeRules exercises generateReportSnapshot
// directly, covering the identity shapes that ExtractAccessScopeRules resolves
// at its call sites: custom scopes, the unrestricted scope, and the exclude-all
// fallbacks, plus the request types and nil-filter configurations that skip the
// extraction entirely.
func TestGenerateReportSnapshotAccessScopeRules(t *testing.T) {
	excludeAllRules := rolePkg.AccessScopeExcludeAll.GetRules()

	tests := map[string]struct {
		config          *storage.ReportConfiguration
		requestType     storage.ReportStatus_RunMethod
		verify          func(t *testing.T, snapshot *storage.ReportSnapshot)
		identityCreator func(ctrl *gomock.Controller) authn.Identity
	}{
		"on demand vulnerability report extracts access scope rules from the requester's roles": {
			config:      reportConfigForTests(&storage.VulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				protoassert.SlicesEqual(t, []*storage.SimpleAccessScope_Rules{testCustomScope.GetRules()},
					snapshot.GetVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: onDemandRequesterIdentityWithCustomScopedRole,
		},
		"on demand node vulnerability report extracts access scope rules from the requester's roles": {
			config:      nodeReportConfigForTests(&storage.NodeVulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				protoassert.SlicesEqual(t, []*storage.SimpleAccessScope_Rules{testCustomScope.GetRules()},
					snapshot.GetNodeVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: onDemandRequesterIdentityWithCustomScopedRole,
		},
		"on demand report for an unrestricted role extracts no rules": {
			config:      reportConfigForTests(&storage.VulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				// Nil rules mean unrestricted access to all clusters/namespaces.
				assert.Nil(t, snapshot.GetVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: onDemandRequesterIdentityWithFullScopeRole,
		},
		"on demand report for a roleless identity falls back to the exclude-all scope": {
			config:      reportConfigForTests(&storage.VulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				protoassert.SlicesEqual(t, []*storage.SimpleAccessScope_Rules{excludeAllRules},
					snapshot.GetVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: onDemandRequesterIdentityWithoutRole,
		},
		"on demand report for a role without an access scope falls back to the exclude-all scope": {
			config:      reportConfigForTests(&storage.VulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				protoassert.SlicesEqual(t, []*storage.SimpleAccessScope_Rules{excludeAllRules},
					snapshot.GetVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: onDemandRequesterIdentityWithScopeLessRole,
		},
		"scheduled vulnerability report does not extract access scope rules": {
			config:      reportConfigForTests(&storage.VulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_SCHEDULED,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.Empty(t, snapshot.GetVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: rawIdentity,
		},
		"scheduled node vulnerability report does not extract access scope rules": {
			config:      nodeReportConfigForTests(&storage.NodeVulnerabilityReportFilters{}, nil, nil),
			requestType: storage.ReportStatus_SCHEDULED,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.Empty(t, snapshot.GetNodeVulnReportFilters().GetAccessScopeRules())
			},
			identityCreator: rawIdentity,
		},
		"on demand vulnerability report without filters skips the extraction": {
			config:      reportConfigForTests(nil, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.Nil(t, snapshot.GetFilter())
			},
			identityCreator: onDemandRequesterIdentityNoRoleRequest,
		},
		"on demand node vulnerability report without filters skips the extraction": {
			config:      nodeReportConfigForTests(nil, nil, nil),
			requestType: storage.ReportStatus_ON_DEMAND,
			verify: func(t *testing.T, snapshot *storage.ReportSnapshot) {
				assert.Nil(t, snapshot.GetFilter())
			},
			identityCreator: onDemandRequesterIdentityNoRoleRequest,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(it *testing.T) {
			ctrl := gomock.NewController(it)
			defer ctrl.Finish()

			identity := tc.identityCreator(ctrl)
			// For the remaining cases no Roles expectation is set: any call
			// would fail the test, proving the extraction is skipped.

			snapshot := generateReportSnapshot(
				it.Context(),
				tc.config,
				nil,
				nil,
				storage.ReportStatus_DOWNLOAD,
				tc.requestType,
				identity,
			)
			require.NotNil(it, snapshot)

			if tc.requestType == storage.ReportStatus_ON_DEMAND {
				assert.Equal(it, "on-demand-user", snapshot.GetRequester().GetId())
				assert.Equal(it, "On Demand User", snapshot.GetRequester().GetName())
			} else {
				// Scheduled snapshots are attributed to the configuration creator.
				protoassert.Equal(it, tc.config.GetCreator(), snapshot.GetRequester())
			}
			assert.Equal(it, tc.requestType, snapshot.GetReportStatus().GetReportRequestType())

			tc.verify(it, snapshot)
		})
	}
}
