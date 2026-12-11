//go:build sql_integration

package datastore

import (
	"context"
	"fmt"
	"testing"
	"time"

	reportStorage "github.com/stackrox/rox/central/complianceoperator/v2/report/store/postgres"
	scanConfigDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/timestamp"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	uuidStub1           = "933cf32f-d387-4787-8835-65857b5fdbfd"
	uuidStub2           = "8f9850a8-b615-4a12-a3da-7b057bf3aeba"
	uuidNonExisting     = "1e52b778-63f2-4eab-aa81-c9b6381ceb02"
	uuidScanConfigStub1 = "001cf32f-d387-4787-8835-65857b5fdbfd"
	uuidScanConfigStub2 = "002cf32f-d387-4787-8835-65857b5fdbfd"
)

func TestComplianceReportSnapshotDataStore(t *testing.T) {
	suite.Run(t, new(complianceReportSnapshotDataStoreSuite))
}

type complianceReportSnapshotDataStoreSuite struct {
	suite.Suite

	hasReadCtx  context.Context
	hasWriteCtx context.Context
	noAccessCtx context.Context

	datastore    DataStore
	storage      reportStorage.Store
	db           *pgtest.TestPostgres
	scanConfigDB scanConfigDS.DataStore
}

func (s *complianceReportSnapshotDataStoreSuite) SetupSuite() {
	s.T().Setenv(features.ComplianceEnhancements.EnvVar(), "true")
	if !features.ComplianceEnhancements.Enabled() {
		s.T().Skipf("Skip test when %s is disabled", features.ComplianceEnhancements.EnvVar())
		s.T().SkipNow()
	}
}

func (s *complianceReportSnapshotDataStoreSuite) SetupTest() {
	s.hasReadCtx = sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
			sac.ResourceScopeKeys(resources.Compliance)))
	s.hasWriteCtx = sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Compliance)))
	s.noAccessCtx = sac.WithGlobalAccessScopeChecker(context.Background(), sac.DenyAllAccessScopeChecker())

	s.db = pgtest.ForT(s.T())
	s.storage = reportStorage.New(s.db)
	s.datastore = New(s.storage)

	s.scanConfigDB = scanConfigDS.GetTestPostgresDataStore(s.T(), s.db)
	require.NoError(s.T(), s.scanConfigDB.UpsertScanConfiguration(s.hasWriteCtx, &storage.ComplianceOperatorScanConfigurationV2{Id: uuidScanConfigStub1, ScanConfigName: uuidScanConfigStub1}))
	require.NoError(s.T(), s.scanConfigDB.UpsertScanConfiguration(s.hasWriteCtx, &storage.ComplianceOperatorScanConfigurationV2{Id: uuidScanConfigStub2, ScanConfigName: uuidScanConfigStub2}))
}

func (s *complianceReportSnapshotDataStoreSuite) TestUpsertReport() {
	// make sure we have nothing
	reportIDs, err := s.storage.GetIDs(s.hasReadCtx)
	s.Require().NoError(err)
	s.Require().Empty(reportIDs)

	status := getStatus(storage.ComplianceOperatorReportStatus_PREPARING, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	user := getUser("u-1", "user-1")
	r1 := getTestReport(uuidStub1, uuidScanConfigStub1, status, user)
	r2 := getTestReport(uuidStub2, uuidScanConfigStub2, status, user)

	s.Require().NoError(s.datastore.UpsertSnapshot(s.hasWriteCtx, r1))
	s.Require().NoError(s.datastore.UpsertSnapshot(s.hasWriteCtx, r2))

	count, err := s.storage.Count(s.hasReadCtx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Require().Equal(2, count)

	s.Require().Error(s.datastore.UpsertSnapshot(s.hasReadCtx, r1))

	retR1, found, err := s.storage.Get(s.hasReadCtx, r1.GetReportId())
	s.Require().NoError(err)
	s.Require().True(found)
	assertReports(s.T(), r1, retR1)

	retR2, found, err := s.storage.Get(s.hasReadCtx, r2.GetReportId())
	s.Require().NoError(err)
	s.Require().True(found)
	assertReports(s.T(), r2, retR2)
}

func (s *complianceReportSnapshotDataStoreSuite) TestDeleteReport() {
	// make sure we have nothing
	reportIDs, err := s.storage.GetIDs(s.hasReadCtx)
	s.Require().NoError(err)
	s.Require().Empty(reportIDs)

	status := getStatus(storage.ComplianceOperatorReportStatus_PREPARING, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	user := getUser("u-1", "user-1")
	r1 := getTestReport(uuidStub1, uuidScanConfigStub1, status, user)
	r2 := getTestReport(uuidStub2, uuidScanConfigStub2, status, user)

	s.Require().NoError(s.storage.Upsert(s.hasWriteCtx, r1))
	s.Require().NoError(s.storage.Upsert(s.hasWriteCtx, r2))

	count, err := s.storage.Count(s.hasReadCtx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Require().Equal(2, count)

	s.Require().NoError(s.datastore.DeleteSnapshot(s.hasWriteCtx, r1.GetReportId()))

	count, err = s.storage.Count(s.hasReadCtx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Require().Equal(1, count)

	s.Require().NoError(s.datastore.DeleteSnapshot(s.noAccessCtx, r2.GetReportId()))

	count, err = s.storage.Count(s.hasReadCtx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Require().Equal(1, count)

	s.Require().NoError(s.datastore.DeleteSnapshot(s.hasWriteCtx, r2.GetReportId()))

	count, err = s.storage.Count(s.hasReadCtx, search.EmptyQuery())
	s.Require().NoError(err)
	s.Require().Equal(0, count)
}
func (s *complianceReportSnapshotDataStoreSuite) TestGetReports() {
	// make sure we have nothing
	reportIDs, err := s.storage.GetIDs(s.hasReadCtx)
	s.Require().NoError(err)
	s.Require().Empty(reportIDs)

	status := getStatus(storage.ComplianceOperatorReportStatus_PREPARING, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	user := getUser("u-1", "user-1")
	reports := []*storage.ComplianceOperatorReportSnapshotV2{
		getTestReport(uuidStub1, uuidScanConfigStub1, status, user),
		getTestReport(uuidStub2, uuidScanConfigStub2, status, user),
	}

	for _, r := range reports {
		s.Require().NoError(s.storage.Upsert(s.hasWriteCtx, r))
	}

	for _, r := range reports {
		retR, found, err := s.datastore.GetSnapshot(s.hasReadCtx, r.GetReportId())
		s.Require().NoError(err)
		s.Require().True(found)
		assertReports(s.T(), r, retR)
	}

	_, found, err := s.datastore.GetSnapshot(s.noAccessCtx, reports[0].GetReportId())
	s.Require().NoError(err)
	s.Require().False(found)

	_, found, err = s.datastore.GetSnapshot(s.hasReadCtx, uuidNonExisting)
	s.Require().NoError(err)
	s.Require().False(found)
}

func (s *complianceReportSnapshotDataStoreSuite) TestDeleteOrphaned() {
	// make sure we have nothing
	reportIDs, err := s.storage.GetIDs(s.hasReadCtx)
	s.Require().NoError(err)
	s.Require().Empty(reportIDs)

	user := getUser("u-1", "user-1")
	runStates := []storage.ComplianceOperatorReportStatus_RunState{
		storage.ComplianceOperatorReportStatus_WAITING,
		storage.ComplianceOperatorReportStatus_PREPARING,
		storage.ComplianceOperatorReportStatus_GENERATED,
		storage.ComplianceOperatorReportStatus_DELIVERED,
		storage.ComplianceOperatorReportStatus_FAILURE,
		storage.ComplianceOperatorReportStatus_PARTIAL_ERROR,
	}
	reports := make([]*storage.ComplianceOperatorReportSnapshotV2, 0, len(runStates)*2+2)
	for _, state := range runStates {
		id := uuid.NewV4()
		reports = append(reports, getTestReport(id.String(),
			uuidScanConfigStub1,
			getStatus(state, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL),
			user))
		id = uuid.NewV4()
		reports = append(reports, getTestReport(id.String(),
			uuidScanConfigStub1,
			getStatus(state, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_DOWNLOAD),
			user))
	}
	id := uuid.NewV4()
	reports = append(reports, getTestReport(id.String(),
		uuidScanConfigStub1,
		getStatus(storage.ComplianceOperatorReportStatus_PARTIAL_SCAN_ERROR_EMAIL, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL),
		user))
	id = uuid.NewV4()
	reports = append(reports, getTestReport(id.String(),
		uuidScanConfigStub1,
		getStatus(storage.ComplianceOperatorReportStatus_PARTIAL_SCAN_ERROR_DOWNLOAD, timestamp.Now().Protobuf(), nil, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_DOWNLOAD),
		user))

	for _, r := range reports {
		s.Require().NoError(s.storage.Upsert(s.hasWriteCtx, r))
	}
	s.Assert().NoError(DeleteOrphanedReportSnapshots(s.hasWriteCtx, s.datastore))

	expectedEmailStates := set.NewSet[storage.ComplianceOperatorReportStatus_RunState](
		storage.ComplianceOperatorReportStatus_PARTIAL_SCAN_ERROR_EMAIL,
		storage.ComplianceOperatorReportStatus_PARTIAL_ERROR,
		storage.ComplianceOperatorReportStatus_FAILURE,
		storage.ComplianceOperatorReportStatus_DELIVERED,
	)
	query := search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorReportNotificationMethod, storage.ComplianceOperatorReportStatus_EMAIL.String()).
		ProtoQuery()
	searchResults, err := s.datastore.SearchSnapshots(s.hasReadCtx, query)
	s.Require().NoError(err)
	s.Assert().Len(searchResults, len(expectedEmailStates))
	for _, report := range searchResults {
		s.Assert().True(expectedEmailStates.Contains(report.GetReportStatus().GetRunState()))
	}

	expectedDownloadStates := set.NewSet[storage.ComplianceOperatorReportStatus_RunState](
		storage.ComplianceOperatorReportStatus_PARTIAL_SCAN_ERROR_DOWNLOAD,
		storage.ComplianceOperatorReportStatus_PARTIAL_ERROR,
		storage.ComplianceOperatorReportStatus_FAILURE,
		storage.ComplianceOperatorReportStatus_DELIVERED,
		storage.ComplianceOperatorReportStatus_GENERATED,
	)
	query = search.NewQueryBuilder().
		AddExactMatches(search.ComplianceOperatorReportNotificationMethod, storage.ComplianceOperatorReportStatus_DOWNLOAD.String()).
		ProtoQuery()
	searchResults, err = s.datastore.SearchSnapshots(s.hasReadCtx, query)
	s.Require().NoError(err)
	s.Assert().Len(searchResults, len(expectedDownloadStates))
	for _, report := range searchResults {
		s.Assert().True(expectedDownloadStates.Contains(report.GetReportStatus().GetRunState()))
	}
}

func (s *complianceReportSnapshotDataStoreSuite) TestGetLastSnapshot() {
	// make sure we have nothing
	reportIDs, err := s.storage.GetIDs(s.hasReadCtx)
	s.Require().NoError(err)
	s.Require().Empty(reportIDs)

	timeNow := time.Now()
	oldTime := timeNow.Add(-time.Hour)
	timestampNow, err := protocompat.ConvertTimeToTimestampOrError(timeNow)
	s.Require().NoError(err)
	oldTimestamp, err := protocompat.ConvertTimeToTimestampOrError(oldTime)
	s.Require().NoError(err)

	status1 := getStatus(storage.ComplianceOperatorReportStatus_PREPARING, oldTimestamp, timestampNow, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	status2 := getStatus(storage.ComplianceOperatorReportStatus_PREPARING, oldTimestamp, oldTimestamp, "", storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	user := getUser("u-1", "user-1")
	reports := []*storage.ComplianceOperatorReportSnapshotV2{
		getTestReport(uuidStub1, uuidScanConfigStub1, status1, user),
		getTestReport(uuidStub2, uuidScanConfigStub1, status2, user),
	}
	for _, r := range reports {
		s.Require().NoError(s.storage.Upsert(s.hasWriteCtx, r))
	}
	snapshot, err := s.datastore.GetLastSnapshotFromScanConfig(s.hasReadCtx, uuidScanConfigStub1)
	s.Assert().NoError(err)
	s.Assert().Equal(uuidStub1, snapshot.GetReportId())
}

// TestSearchSnapshotsByNestedScanPredicates checks that SearchSnapshots can query into a
// snapshot's nested scans (Scan Ref ID / Compliance Scan Last Started Time field labels)
// and, critically, that a conjunction of the two nested predicates matches on the SAME
// nested scan row. ScanRunAlreadyReported relies on exactly this semantics
// (a run is already reported only if one nested scan has both the matching ref and a
// start time at-or-after the probe); if pgsearch joined the two predicates separately,
// a snapshot could match the ref on one nested scan and the time on another.
func (s *complianceReportSnapshotDataStoreSuite) TestSearchSnapshotsByNestedScanPredicates() {
	ctx := s.hasWriteCtx

	const (
		matchingRef = "aabbcc01-0000-4000-8000-000000000001"
		otherRef    = "aabbcc02-0000-4000-8000-000000000002"
		trueSnapID  = "31a00000-0000-4000-8000-000000000001"
		trapSnapID  = "31a00000-0000-4000-8000-000000000002"
		controlID   = "31a00000-0000-4000-8000-000000000003"
	)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	older := base.Add(-time.Hour)
	status := getStatus(storage.ComplianceOperatorReportStatus_GENERATED,
		mustTimestamp(s.T(), older), mustTimestamp(s.T(), base), "",
		storage.ComplianceOperatorReportStatus_SCHEDULED, storage.ComplianceOperatorReportStatus_EMAIL)
	user := getUser("u-nested", "user-nested")

	snapshots := []*storage.ComplianceOperatorReportSnapshotV2{
		// The ref and time both occur on one and the same nested scan: a correct
		// conjunction matches this snapshot.
		{
			ReportId:            trueSnapID,
			ScanConfigurationId: uuidScanConfigStub1,
			Name:                "true-match",
			ReportStatus:        status,
			User:                user,
			Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
				{ScanRefId: matchingRef, LastStartedTime: mustTimestamp(s.T(), base)},
			},
		},
		// The matching ref carries the OLDER start time and a different ref carries the
		// matching time: only depending on which nested row satisfies which predicate.
		// Same-row semantics must NOT match this snapshot; separate joins would.
		{
			ReportId:            trapSnapID,
			ScanConfigurationId: uuidScanConfigStub1,
			Name:                "cross-row-trap",
			ReportStatus:        status,
			User:                user,
			Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
				{ScanRefId: matchingRef, LastStartedTime: mustTimestamp(s.T(), older)},
				{ScanRefId: otherRef, LastStartedTime: mustTimestamp(s.T(), base)},
			},
		},
		// Neither predicate matches this snapshot in any arrangement.
		{
			ReportId:            controlID,
			ScanConfigurationId: uuidScanConfigStub1,
			Name:                "control",
			ReportStatus:        status,
			User:                user,
			Scans: []*storage.ComplianceOperatorReportSnapshotV2_Scan{
				{ScanRefId: otherRef, LastStartedTime: mustTimestamp(s.T(), older)},
			},
		},
	}
	for _, snap := range snapshots {
		s.Require().NoError(s.datastore.UpsertSnapshot(ctx, snap))
	}

	reportIDs := func(snaps []*storage.ComplianceOperatorReportSnapshotV2) set.StringSet {
		ids := set.NewStringSet()
		for _, snap := range snaps {
			ids.Add(snap.GetReportId())
		}
		return ids
	}

	s.Run("exact match on nested scan ref", func() {
		query := search.NewQueryBuilder().
			AddExactMatches(search.ComplianceOperatorScanRef, matchingRef).ProtoQuery()
		results, err := s.datastore.SearchSnapshots(s.hasReadCtx, query)
		s.Require().NoError(err, "query: %s", query)
		s.Assert().Equal(set.NewStringSet(trueSnapID, trapSnapID), reportIDs(results),
			"expected both snapshots containing a nested scan with the matching ref")
	})

	s.Run("time range on nested scan start time", func() {
		query := search.NewQueryBuilder().
			AddTimeRangeField(search.ComplianceOperatorScanLastStartedTime, base, base.Add(time.Minute)).ProtoQuery()
		results, err := s.datastore.SearchSnapshots(s.hasReadCtx, query)
		s.Require().NoError(err, "query: %s", query)
		s.Assert().Equal(set.NewStringSet(trueSnapID, trapSnapID), reportIDs(results),
			"expected both snapshots containing a nested scan started at the probe time")
	})

	s.Run("ref and start time must match on the same nested scan row", func() {
		// This mirrors the query ScanRunAlreadyReported builds: a run counts as reported
		// only when one nested scan carries both the ref and a start time at-or-after
		// the probe time. The trap snapshot has the ref on an older scan and the probe
		// time on another scan, so it must not be returned.
		query := search.NewQueryBuilder().
			AddExactMatches(search.ComplianceOperatorScanConfig, uuidScanConfigStub1).
			AddExactMatches(search.ComplianceOperatorScanRef, matchingRef).
			AddTimeRangeField(search.ComplianceOperatorScanLastStartedTime, base, base.Add(time.Minute)).
			ProtoQuery()
		results, err := s.datastore.SearchSnapshots(s.hasReadCtx, query)
		s.Require().NoError(err, "query: %s", query)
		s.Assert().Equal(set.NewStringSet(trueSnapID), reportIDs(results),
			"the trap snapshot matches the ref on one nested scan and the start time on another; "+
				"returning it means nested predicates are joined on different child rows")
	})
}

func mustTimestamp(t testing.TB, ts time.Time) *timestamppb.Timestamp {
	timestamp, err := protocompat.ConvertTimeToTimestampOrError(ts)
	require.NoError(t, err)
	return timestamp
}

func getTestReport(id string, scanConfigID string, status *storage.ComplianceOperatorReportStatus, user *storage.SlimUser) *storage.ComplianceOperatorReportSnapshotV2 {
	return &storage.ComplianceOperatorReportSnapshotV2{
		ReportId:            id,
		ScanConfigurationId: scanConfigID,
		Name:                fmt.Sprintf("name-%s", scanConfigID),
		Description:         fmt.Sprintf("description-%s", scanConfigID),
		ReportStatus:        status,
		User:                user,
	}
}

func getStatus(state storage.ComplianceOperatorReportStatus_RunState, started *timestamppb.Timestamp, completed *timestamppb.Timestamp, errorMsg string, reportType storage.ComplianceOperatorReportStatus_RunMethod, notification storage.ComplianceOperatorReportStatus_NotificationMethod) *storage.ComplianceOperatorReportStatus {
	return &storage.ComplianceOperatorReportStatus{
		RunState:                 state,
		StartedAt:                started,
		CompletedAt:              completed,
		ErrorMsg:                 errorMsg,
		ReportRequestType:        reportType,
		ReportNotificationMethod: notification,
	}
}

func getUser(id, name string) *storage.SlimUser {
	return &storage.SlimUser{
		Id:   id,
		Name: name,
	}
}

func assertReports(t *testing.T, expected *storage.ComplianceOperatorReportSnapshotV2, actual *storage.ComplianceOperatorReportSnapshotV2) {
	assert.Equal(t, expected.GetReportId(), actual.GetReportId())
	assert.Equal(t, expected.GetName(), actual.GetName())
	assert.Equal(t, expected.GetDescription(), actual.GetDescription())
	assert.Equal(t, expected.GetReportStatus().GetRunState(), actual.GetReportStatus().GetRunState())
	assert.Equal(t, expected.GetReportStatus().GetStartedAt(), actual.GetReportStatus().GetStartedAt())
	assert.Equal(t, expected.GetReportStatus().GetCompletedAt(), actual.GetReportStatus().GetCompletedAt())
	assert.Equal(t, expected.GetReportStatus().GetErrorMsg(), actual.GetReportStatus().GetErrorMsg())
	assert.Equal(t, expected.GetReportStatus().GetReportRequestType(), actual.GetReportStatus().GetReportRequestType())
	assert.Equal(t, expected.GetReportStatus().GetReportNotificationMethod(), actual.GetReportStatus().GetReportNotificationMethod())
	assert.Equal(t, expected.GetUser().GetId(), actual.GetUser().GetId())
	assert.Equal(t, expected.GetUser().GetName(), actual.GetUser().GetName())
}
