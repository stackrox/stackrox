package service

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pkg/errors"
	clusterMocks "github.com/stackrox/rox/central/cluster/datastore/mocks"
	configMocks "github.com/stackrox/rox/central/config/datastore/mocks"
	deleRegMocks "github.com/stackrox/rox/central/delegatedregistryconfig/datastore/mocks"
	"github.com/stackrox/rox/central/globaldb"
	groupMocks "github.com/stackrox/rox/central/group/datastore/mocks"
	logMocks "github.com/stackrox/rox/central/logimbue/store/mocks"
	notifierMocks "github.com/stackrox/rox/central/notifier/datastore/mocks"
	roleMocks "github.com/stackrox/rox/central/role/datastore/mocks"
	"github.com/stackrox/rox/generated/storage"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	pkgmocks "github.com/stackrox/rox/pkg/mocks/github.com/jackc/pgx/v5/mocks"
	"github.com/stackrox/rox/pkg/postgres/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/scanners"
	"github.com/stackrox/rox/pkg/version/testutils"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

func TestDebugService(t *testing.T) {
	suite.Run(t, new(debugServiceTestSuite))
}

type debugServiceTestSuite struct {
	suite.Suite

	mockCtrl *gomock.Controller
	noneCtx  context.Context

	groupsMock        *groupMocks.MockDataStore
	rolesMock         *roleMocks.MockDataStore
	notifiersMock     *notifierMocks.MockDataStore
	configMock        *configMocks.MockDataStore
	deleRegConfigMock *deleRegMocks.MockDataStore
	clustersMock      *clusterMocks.MockDataStore
	dbStatusProvider  *fakeDBStatusProvider
	service           *serviceImpl
}

// fakeDBStatusProvider stands in for the Scanner V4 database status provider, which has
// no generated mock; the tests only need it to hand back a canned answer.
type fakeDBStatusProvider struct {
	status *storage.ScannerV4DatabaseStatus
	err    error
}

func (f *fakeDBStatusProvider) GetDatabaseStatus(_ context.Context) (*storage.ScannerV4DatabaseStatus, error) {
	return f.status, f.err
}

func (s *debugServiceTestSuite) SetupTest() {
	s.mockCtrl = gomock.NewController(s.T())
	s.noneCtx = sac.WithGlobalAccessScopeChecker(context.Background(), sac.DenyAllAccessScopeChecker())

	s.groupsMock = groupMocks.NewMockDataStore(s.mockCtrl)
	s.rolesMock = roleMocks.NewMockDataStore(s.mockCtrl)
	s.notifiersMock = notifierMocks.NewMockDataStore(s.mockCtrl)
	s.configMock = configMocks.NewMockDataStore(s.mockCtrl)
	s.deleRegConfigMock = deleRegMocks.NewMockDataStore(s.mockCtrl)
	s.clustersMock = clusterMocks.NewMockDataStore(s.mockCtrl)
	s.dbStatusProvider = &fakeDBStatusProvider{}

	s.service = &serviceImpl{
		clusters:             s.clustersMock,
		sensorConnMgr:        nil,
		telemetryGatherer:    nil,
		store:                nil,
		authzTraceSink:       nil,
		authProviderRegistry: nil,
		groupDataStore:       s.groupsMock,
		roleDataStore:        s.rolesMock,
		configDataStore:      s.configMock,
		notifierDataStore:    s.notifiersMock,
		deleRegConfigDS:      s.deleRegConfigMock,
		dbStatusProvider:     s.dbStatusProvider,
	}
}

func (s *debugServiceTestSuite) TearDownTest() {
	s.mockCtrl.Finish()
}

func (s *debugServiceTestSuite) TestGetGroups() {
	s.groupsMock.EXPECT().ForEach(gomock.Any(), gomock.Any()).Return(errors.New("Test"))
	_, err := s.service.getGroups(s.noneCtx)
	s.Error(err, "expected error propagation")

	expectedGroups := []*storage.Group{
		{
			RoleName: "test",
			Props: &storage.GroupProperties{
				AuthProviderId: "1",
				Key:            "test",
				Value:          "1",
			},
		},
	}
	s.groupsMock.EXPECT().ForEach(gomock.Any(), gomock.Any()).Do(
		func(ctx context.Context, fn func(group *storage.Group) error) error {
			return fn(expectedGroups[0])
		})
	actualGroups, err := s.service.getGroups(s.noneCtx)
	ag, ok := actualGroups.([]*storage.Group)
	s.Require().True(ok)
	s.NoError(err)
	protoassert.SlicesEqual(s.T(), expectedGroups, ag)
}

func (s *debugServiceTestSuite) TestGetRoles() {
	s.rolesMock.EXPECT().GetAllRoles(gomock.Any()).Return(nil, errors.New("Test"))
	_, err := s.service.getRoles(s.noneCtx)
	s.Error(err, "expected error propagation")

	allRoles := []*storage.Role{
		{
			Name: "Test",
		},
	}
	s.rolesMock.EXPECT().GetAllRoles(gomock.Any()).Return(allRoles, nil)

	resolvedRole := permissionsMocks.NewMockResolvedRole(s.mockCtrl)
	s.rolesMock.EXPECT().GetAndResolveRole(gomock.Any(), allRoles[0].GetName()).Return(resolvedRole, nil)
	resolvedRole.EXPECT().GetPermissions().Return(map[string]storage.Access{
		"TestNone":      0,
		"TestRead":      1,
		"TestReadWrite": 2,
	})
	expectedAccessScope := storage.SimpleAccessScope{
		Name: "TestScope",
	}
	resolvedRole.EXPECT().GetAccessScope().Return(&expectedAccessScope)
	actualRoles, err := s.service.getRoles(s.noneCtx)

	expectedRoles := []*diagResolvedRole{
		{
			Role: allRoles[0],
			PermissionSet: map[string]string{
				"TestNone":      storage.Access_NO_ACCESS.String(),
				"TestRead":      storage.Access_READ_ACCESS.String(),
				"TestReadWrite": storage.Access_READ_WRITE_ACCESS.String(),
			},
			AccessScope: &expectedAccessScope,
		},
	}

	s.NoError(err)
	actual := actualRoles.([]*diagResolvedRole)
	for i, e := range expectedRoles {
		a := actual[i]
		protoassert.Equal(s.T(), e.Role, a.Role)
		protoassert.Equal(s.T(), e.AccessScope, a.AccessScope)
		s.Equal(e.PermissionSet, a.PermissionSet)
	}
}

func (s *debugServiceTestSuite) TestGetNotifiers() {
	s.notifiersMock.EXPECT().ForEachScrubbedNotifier(gomock.Any(), gomock.Any()).Return(errors.New("Test"))
	_, err := s.service.getNotifiers(s.noneCtx)
	s.Error(err, "expected error propagation")

	expectedNotifiers := []*storage.Notifier{
		{
			Name: "test",
			Config: &storage.Notifier_Pagerduty{
				Pagerduty: &storage.PagerDuty{
					ApiKey: "******",
				},
			},
		},
	}
	s.notifiersMock.EXPECT().ForEachScrubbedNotifier(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, fn func(obj *storage.Notifier) error) error {
			return fn(expectedNotifiers[0])
		},
	)
	actualNotifiers, err := s.service.getNotifiers(s.noneCtx)

	s.NoError(err)
	protoassert.SlicesEqual(s.T(), expectedNotifiers, actualNotifiers.([]*storage.Notifier))
}

func (s *debugServiceTestSuite) TestGetConfig() {
	s.configMock.EXPECT().GetConfig(gomock.Any()).Return(nil, errors.New("Test"))
	_, err := s.service.getConfig(s.noneCtx)
	s.Error(err, "expected error propagation")

	expectedConfig := &storage.Config{
		PublicConfig: &storage.PublicConfig{
			LoginNotice: &storage.LoginNotice{
				Text: "test",
			},
		},
		PrivateConfig: &storage.PrivateConfig{
			ImageRetentionDurationDays: 1,
		},
	}
	s.configMock.EXPECT().GetConfig(gomock.Any()).Return(expectedConfig, nil)
	actualConfig, err := s.service.getConfig(s.noneCtx)
	ac, ok := actualConfig.(*storage.Config)
	s.Require().True(ok)

	s.NoError(err)
	protoassert.Equal(s.T(), expectedConfig, ac)
}

func (s *debugServiceTestSuite) TestGetBundle() {
	stubTime := time.Date(2023, 03, 14, 0, 0, 0, 0, time.UTC)
	now = func() time.Time {
		return stubTime
	}

	w := httptest.NewRecorder()
	testutils.SetVersion(s.T(), testutils.GetExampleVersion(s.T()))
	db := mocks.NewMockDB(s.mockCtrl)
	pgxRows := pkgmocks.NewRows([]string{"server_version"}).AddRow("15.1").ToPgxRows()
	db.EXPECT().QueryRow(gomock.Any(), "SHOW server_version;").Return(pgxRows)
	globaldb.SetPostgresTest(s.T(), db)

	s.configMock.EXPECT().GetConfig(gomock.Any()).Return(&storage.Config{}, nil)
	s.deleRegConfigMock.EXPECT().GetConfig(gomock.Any()).Return(&storage.DelegatedRegistryConfig{}, true, nil)
	s.clustersMock.EXPECT().GetClusters(gomock.Any()).Return(nil, nil)
	s.service.writeZippedDebugDump(context.Background(), w, "debug.zip", debugDumpOptions{
		logs:              0,
		telemetryMode:     noTelemetry,
		withCPUProfile:    false,
		withLogImbue:      false,
		withAccessControl: false,
		withNotifiers:     false,
		withCentral:       false,
		clusters:          nil,
		since:             time.Now(),
	})

	s.Equal(http.StatusOK, w.Code)

	body := w.Body.Bytes()
	zipReader, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	s.Require().NoError(err)

	s.Assert().Len(zipReader.File, 4)
	for _, zipFile := range zipReader.File {
		s.T().Log("Reading file:", zipFile.Name)
		s.Assert().Equal(stubTime, zipFile.Modified.UTC())
	}
}

func (s *debugServiceTestSuite) TestGetScannerV4DBStatuses() {
	fallback := &storage.ScannerV4DatabaseStatus{
		Mode:                    storage.ScannerV4DatabaseStatus_MODE_FALLBACK,
		RunningPostgresVersion:  "15.17",
		ExpectedPostgresVersion: "16",
	}
	// A database that did not say, which the bundle has to state rather than omit.
	unknown := &storage.ScannerV4DatabaseStatus{
		Mode: storage.ScannerV4DatabaseStatus_MODE_INVALID,
	}
	clusterWithStatus := &storage.Cluster{
		Name: "secured",
		HealthStatus: &storage.ClusterHealthStatus{
			ScannerHealthInfo: &storage.ScannerHealthInfo{DatabaseStatus: unknown},
		},
	}
	// A cluster that runs no local Scanner V4, or one too old to report.
	clusterWithoutStatus := &storage.Cluster{Name: "quiet"}

	cases := map[string]struct {
		status      *storage.ScannerV4DatabaseStatus
		statusErr   error
		clusters    []*storage.Cluster
		clustersErr error
		// expectCentralMode is the mode the rendered Central entry must state; empty
		// means there must be no Central entry at all.
		expectCentralMode  string
		expectCentralError bool
		expectSecured      map[string]string
		expectError        bool
	}{
		"no Scanner V4 in the Central cluster": {
			statusErr:     scanners.ErrNoScannerV4,
			expectSecured: map[string]string{},
		},
		"central database fell back": {
			status:            fallback,
			expectCentralMode: storage.ScannerV4DatabaseStatus_MODE_FALLBACK.String(),
			expectSecured:     map[string]string{},
		},
		"central database did not say": {
			status:            unknown,
			expectCentralMode: storage.ScannerV4DatabaseStatus_MODE_INVALID.String(),
			expectSecured:     map[string]string{},
		},
		"central indexer unreachable is recorded, not dropped": {
			statusErr:          errors.New("boom"),
			expectCentralError: true,
			expectSecured:      map[string]string{},
		},
		"secured clusters that reported are included": {
			status:            fallback,
			clusters:          []*storage.Cluster{clusterWithStatus, clusterWithoutStatus},
			expectCentralMode: storage.ScannerV4DatabaseStatus_MODE_FALLBACK.String(),
			expectSecured: map[string]string{
				"secured": storage.ScannerV4DatabaseStatus_MODE_INVALID.String(),
			},
		},
		"cluster listing failure": {
			status:      fallback,
			clustersErr: errors.New("boom"),
			expectError: true,
		},
	}

	for name, c := range cases {
		s.Run(name, func() {
			s.dbStatusProvider.status = c.status
			s.dbStatusProvider.err = c.statusErr
			s.clustersMock.EXPECT().GetClusters(gomock.Any()).Return(c.clusters, c.clustersErr)

			actual, err := s.service.getScannerV4DBStatuses(context.Background())
			if c.expectError {
				s.Error(err)
				return
			}
			s.Require().NoError(err)

			switch {
			case c.expectCentralError:
				s.Require().NotNil(actual.Central)
				s.NotEmpty(actual.Central.Error, "the reason must reach the bundle")
			case c.expectCentralMode == "":
				s.Nil(actual.Central)
			default:
				s.Equal(c.expectCentralMode, s.renderedMode(actual.Central))
			}

			s.Require().Len(actual.SecuredClusters, len(c.expectSecured))
			for clusterName, expectedMode := range c.expectSecured {
				s.Equal(expectedMode, s.renderedMode(actual.SecuredClusters[clusterName]))
			}
		})
	}
}

// renderedMode reads the mode back out of a rendered status.
func (s *debugServiceTestSuite) renderedMode(status *scannerV4DBStatus) string {
	s.Require().NotNil(status)
	s.Empty(status.Error)

	var rendered struct {
		Mode string `json:"mode"`
	}
	s.Require().NoError(json.Unmarshal(status.Status, &rendered))
	return rendered.Mode
}

func (s *debugServiceTestSuite) TestGetLogs() {
	logs := []*storage.LogImbue{
		{
			Log: []byte("not a json"),
		},
		{
			Log: []byte(`{"json": "object"}`),
		},
		{
			Log: []byte(`{"weirdstring" : "**&&^^%%$$"}`),
		},
		{
			Log: []byte(`[{},{"hey": "hehehehey"}]`),
		},
	}

	logStore := logMocks.NewMockStore(s.mockCtrl)
	logStore.EXPECT().Walk(gomock.Any(), gomock.Any()).Do(
		func(_ context.Context, fn func(*storage.LogImbue) error) {
			for _, l := range logs {
				err := fn(l)
				s.Require().NoError(err)
			}
		}).Return(nil)
	s.service.store = logStore

	buf := &bytes.Buffer{}
	writer := newZipWriter(buf)
	err := s.service.getLogImbue(context.Background(), writer)
	s.Require().NoError(err)

	s.Require().NoError(writer.Close())
	zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	s.Require().NoError(err)

	s.Assert().Len(zipReader.File, 1)
	file := zipReader.File[0]
	s.Assert().Equal(file.Name, "logimbue-data.json")
	open, err := file.Open()
	s.Require().NoError(err)
	all, err := io.ReadAll(open)
	s.Require().NoError(err)
	s.Assert().JSONEq(`[
	  {
		"encodingError":"json: error calling MarshalJSON for type json.RawMessage: invalid character 'o' in literal null (expecting 'u')",
		"raw":"not a json"
	  },
	  {
		"json":"object"
	  },
	  {
		"weirdstring":"**\u0026\u0026^^%%$$"
	  },
	  [
		{},
		{
		  "hey":"hehehehey"
		}
	  ]
	]`, string(all))
}

func (s *debugServiceTestSuite) TestGetLogsWhenThereAreNoLogs() {
	logStore := logMocks.NewMockStore(s.mockCtrl)
	logStore.EXPECT().Walk(gomock.Any(), gomock.Any()).Return(nil)
	s.service.store = logStore

	buf := &bytes.Buffer{}
	writer := newZipWriter(buf)
	err := s.service.getLogImbue(context.Background(), writer)
	s.Require().NoError(err)

	s.Require().NoError(writer.Close())
	zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	s.Require().NoError(err)

	s.Assert().Len(zipReader.File, 1)
	file := zipReader.File[0]
	s.Assert().Equal(file.Name, "logimbue-data.json")
	open, err := file.Open()
	s.Require().NoError(err)
	all, err := io.ReadAll(open)
	s.Require().NoError(err)
	s.Assert().JSONEq(`[]`, string(all))
}

func (s *debugServiceTestSuite) TestGetLogsWhenThereAreWriteErrors() {
	logStore := logMocks.NewMockStore(s.mockCtrl)
	logStore.EXPECT().Walk(gomock.Any(), gomock.Any()).Return(errors.New("some error"))
	s.service.store = logStore

	buf := &bytes.Buffer{}
	writer := newZipWriter(buf)
	err := s.service.getLogImbue(context.Background(), writer)
	s.Assert().Error(err)
	s.Require().NoError(writer.Close())

	zipReader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	s.Require().NoError(err)

	s.Assert().Len(zipReader.File, 1)
	file := zipReader.File[0]
	s.Assert().Equal(file.Name, "logimbue-data.json")
	open, err := file.Open()
	s.Require().NoError(err)
	all, err := io.ReadAll(open)
	s.Require().NoError(err)
	s.Assert().Equal(`[`, string(all))
}
