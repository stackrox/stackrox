package results

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pkg/errors"
	checkResultsMocks "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/datastore/mocks"
	profileMocks "github.com/stackrox/rox/central/complianceoperator/v2/profiles/datastore/mocks"
	remediationMocks "github.com/stackrox/rox/central/complianceoperator/v2/remediations/datastore/mocks"
	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/central/complianceoperator/v2/rules/datastore"
	ruleMocks "github.com/stackrox/rox/central/complianceoperator/v2/rules/datastore/mocks"
	scanMocks "github.com/stackrox/rox/central/complianceoperator/v2/scans/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	scanConfigID               = "scan-config-id"
	expectedFormattedTimestamp = "Wed, 07 May 2025 12:00:00 UTC"
)

func TestComplianceReportingDataGenerator(t *testing.T) {
	suite.Run(t, new(ComplianceResultsAggregatorSuite))
}

type ComplianceResultsAggregatorSuite struct {
	suite.Suite
	ctrl           *gomock.Controller
	checkResultsDS *checkResultsMocks.MockDataStore
	scanDS         *scanMocks.MockDataStore
	profileDS      *profileMocks.MockDataStore
	remediationDS  *remediationMocks.MockDataStore
	ruleDS         *ruleMocks.MockDataStore

	aggregator *Aggregator
}

type getReportDataTestCase struct {
	numClusters               int
	numProfiles               int
	numPassedChecksPerCluster int
	numFailedChecksPerCluster int
	numMixedChecksPerCluster  int
	numFailedClusters         int
	numFullyFailedClusters    int
	expectedWalkByErr         error
}

func (s *ComplianceResultsAggregatorSuite) Test_GetReportDataResultsGeneration() {
	cases := map[string]getReportDataTestCase{
		"generate report data no error": {
			numClusters:               2,
			numProfiles:               2,
			numPassedChecksPerCluster: 2,
			numFailedChecksPerCluster: 1,
			numMixedChecksPerCluster:  3,
		},
		"generate report data with failed cluster": {
			numClusters:               2,
			numProfiles:               2,
			numPassedChecksPerCluster: 2,
			numFailedChecksPerCluster: 1,
			numMixedChecksPerCluster:  3,
			numFailedClusters:         1,
		},
		"generate report data with fully failed cluster excludes stale results": {
			numClusters:               2,
			numProfiles:               2,
			numPassedChecksPerCluster: 2,
			numFailedChecksPerCluster: 1,
			numMixedChecksPerCluster:  3,
			numFullyFailedClusters:    1,
		},
		"generate report walk by error": {
			numClusters:       3,
			numProfiles:       4,
			expectedWalkByErr: errors.New("error"),
		},
	}
	for tname, tcase := range cases {
		s.Run(tname, func() {
			ctx := context.Background()
			req := getRequest(ctx, tcase.numClusters, tcase.numProfiles, tcase.numFailedClusters, tcase.numFullyFailedClusters)
			// Both failure fixtures exclude all scans: one lists every failed
			// scan by name, the other is a whole-cluster failure.
			walkByTimes := tcase.numClusters
			s.checkResultsDS.EXPECT().WalkByQuery(gomock.Eq(ctx), gomock.Any(), gomock.Any()).
				Times(walkByTimes).
				DoAndReturn(fakeWalkByResponse(
					req.ClusterData,
					tcase.expectedWalkByErr,
					tcase.numPassedChecksPerCluster,
					tcase.numFailedChecksPerCluster,
					tcase.numMixedChecksPerCluster))
			s.aggregator.aggreateResults = mockWalkByQueryWrapper
			res := s.aggregator.GetReportData(req)
			assertResults(s.T(), tcase, res)
		})
	}
}

func fakeWalkByResponse(
	clusterData map[string]*report.ClusterData,
	expectedErr error,
	numPassedChecksPerCluster int,
	numFailedChecksPerCluster int,
	numMixedChecksPerCluster int,
) func(context.Context, *v1.Query, checkResultWalkByQuery) error {
	return func(_ context.Context, query *v1.Query, fn checkResultWalkByQuery) error {
		for _, q := range query.GetConjunction().GetQueries() {
			if q.GetBaseQuery().GetMatchFieldQuery().GetField() == search.ClusterID.String() {
				val := strings.Trim(q.GetBaseQuery().GetMatchFieldQuery().GetValue(), "\"")
				if cluster, ok := clusterData[val]; ok {
					if cluster.FailedInfo != nil {
						return expectedErr
					}
				}
			}
		}
		for i := range numPassedChecksPerCluster {
			_ = fn(&storage.ComplianceOperatorCheckResultV2{
				CheckName: fmt.Sprintf("pass-check-%d", i),
				Status:    storage.ComplianceOperatorCheckResultV2_PASS,
			})
		}
		for i := range numFailedChecksPerCluster {
			_ = fn(&storage.ComplianceOperatorCheckResultV2{
				CheckName: fmt.Sprintf("fail-check-%d", i),
				Status:    storage.ComplianceOperatorCheckResultV2_FAIL,
			})
		}
		for i := range numMixedChecksPerCluster {
			_ = fn(&storage.ComplianceOperatorCheckResultV2{
				CheckName: fmt.Sprintf("mixed-check-%d", i),
				Status:    storage.ComplianceOperatorCheckResultV2_INCONSISTENT,
			})
		}
		return expectedErr
	}
}

var (
	profiles = []*storage.ComplianceOperatorProfileV2{
		{
			Name:           "ocp4-cis",
			ProfileVersion: "1.7.0",
			OperatorKind:   storage.ComplianceOperatorProfileV2_PROFILE,
		},
	}
	remediations = []*storage.ComplianceOperatorRemediationV2{
		{
			Name: "remediation-1",
		},
	}
	rules = []*storage.ComplianceOperatorRuleV2{
		{
			Name: "rule-1",
		},
	}
	benchmarks = []*storage.ComplianceOperatorBenchmarkV2{
		{
			ShortName: "CIS-OCP",
		},
	}
	controls = []*datastore.ControlResult{
		{
			Standard: "standard-1",
			Control:  "control-1",
		},
	}
)

type walkByQueryTestCase struct {
	check                  *storage.ComplianceOperatorCheckResultV2
	expectedProfiles       func() ([]*storage.ComplianceOperatorProfileV2, error)
	expectedRemediations   func() ([]*storage.ComplianceOperatorRemediationV2, error)
	expectedRules          func() ([]*storage.ComplianceOperatorRuleV2, error)
	expectedBenchmarks     func() ([]*storage.ComplianceOperatorBenchmarkV2, error)
	expectedControls       func() ([]*datastore.ControlResult, error)
	expectedAssessmentTime string
	expectError            bool
}

func (s *ComplianceResultsAggregatorSuite) Test_GetReportDataTimestampFiltering() {
	scanStartTime := timestamppb.New(time.Date(2025, 5, 7, 10, 0, 0, 0, time.UTC))
	cases := map[string]struct {
		scanStartTimes map[string]*timestamppb.Timestamp
		checkResults   []*storage.ComplianceOperatorCheckResultV2
		expectedPass   int
		expectedFail   int
		expectedMixed  int
		expectedTotal  int
	}{
		"results after scan start are included": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-current",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
				},
			},
			expectedPass:  1,
			expectedTotal: 1,
		},
		"results at exact scan start time are included": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-exact",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: scanStartTime,
				},
			},
			expectedPass:  1,
			expectedTotal: 1,
		},
		"stale results before scan start are excluded": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-stale",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_FAIL,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 6, 10, 0, 0, 0, time.UTC)),
				},
			},
			expectedTotal: 0,
		},
		"results with nil LastStartedTime are excluded when scan has start time": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName: "check-nil-time",
					ScanName:  "scan-a",
					Status:    storage.ComplianceOperatorCheckResultV2_FAIL,
				},
			},
			expectedTotal: 0,
		},
		"mixed: stale and current results are filtered correctly": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-current",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
				},
				{
					CheckName:       "check-stale",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_FAIL,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 6, 10, 0, 0, 0, time.UTC)),
				},
				{
					CheckName: "check-nil-time",
					ScanName:  "scan-a",
					Status:    storage.ComplianceOperatorCheckResultV2_FAIL,
				},
				{
					CheckName:       "check-exact",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: scanStartTime,
				},
			},
			expectedPass:  2,
			expectedTotal: 2,
		},
		"no ScanStartTimes passes all results through": {
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-1",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 6, 10, 0, 0, 0, time.UTC)),
				},
				{
					CheckName: "check-2",
					ScanName:  "scan-a",
					Status:    storage.ComplianceOperatorCheckResultV2_FAIL,
				},
			},
			expectedPass:  1,
			expectedFail:  1,
			expectedTotal: 2,
		},
		"results from a newer scan cycle are not excluded": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-current",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
				},
				{
					CheckName:       "check-newer-cycle",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 8, 10, 0, 0, 0, time.UTC)),
				},
			},
			expectedPass:  2,
			expectedTotal: 2,
		},
		"multiple scans filter independently": {
			scanStartTimes: map[string]*timestamppb.Timestamp{
				"scan-a": scanStartTime,
				"scan-b": timestamppb.New(time.Date(2025, 5, 7, 11, 0, 0, 0, time.UTC)),
			},
			checkResults: []*storage.ComplianceOperatorCheckResultV2{
				{
					CheckName:       "check-a-current",
					ScanName:        "scan-a",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
				},
				{
					CheckName:       "check-b-stale",
					ScanName:        "scan-b",
					Status:          storage.ComplianceOperatorCheckResultV2_FAIL,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 30, 0, 0, time.UTC)),
				},
				{
					CheckName:       "check-b-current",
					ScanName:        "scan-b",
					Status:          storage.ComplianceOperatorCheckResultV2_PASS,
					LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 11, 5, 0, 0, time.UTC)),
				},
			},
			expectedPass:  2,
			expectedTotal: 2,
		},
	}
	for tname, tc := range cases {
		s.Run(tname, func() {
			ctx := context.Background()
			clusterID := "cluster-0"
			scanNames := make([]string, 0)
			for name := range tc.scanStartTimes {
				scanNames = append(scanNames, name)
			}
			if len(scanNames) == 0 {
				scanNames = []string{"scan-a"}
			}
			req := &report.Request{
				Ctx:          ctx,
				ScanConfigID: scanConfigID,
				ClusterIDs:   []string{clusterID},
				Profiles:     []string{"profile-0"},
				ClusterData: map[string]*report.ClusterData{
					clusterID: {
						ClusterId:      clusterID,
						ClusterName:    clusterID,
						ScanNames:      scanNames,
						ScanStartTimes: tc.scanStartTimes,
					},
				},
			}
			s.checkResultsDS.EXPECT().WalkByQuery(gomock.Eq(ctx), gomock.Any(), gomock.Any()).
				Times(1).
				DoAndReturn(func(_ context.Context, _ *v1.Query, fn checkResultWalkByQuery) error {
					for _, cr := range tc.checkResults {
						_ = fn(cr)
					}
					return nil
				})
			s.aggregator.aggreateResults = mockWalkByQueryWrapper
			res := s.aggregator.GetReportData(req)
			assert.Equal(s.T(), tc.expectedPass, res.TotalPass)
			assert.Equal(s.T(), tc.expectedFail, res.TotalFail)
			assert.Equal(s.T(), tc.expectedMixed, res.TotalMixed)
			assert.Len(s.T(), res.ResultCSVs[clusterID], tc.expectedTotal)
		})
	}
}

func (s *ComplianceResultsAggregatorSuite) Test_GetReportDataRunningScan() {
	// Check results as they would be returned by the datastore once both scans of the
	// configuration have completed.
	checkResults := []*storage.ComplianceOperatorCheckResultV2{
		{
			CheckName:       "check-a",
			ScanName:        "scan-a",
			Status:          storage.ComplianceOperatorCheckResultV2_PASS,
			LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
		},
		{
			CheckName:       "check-b",
			ScanName:        "scan-b",
			Status:          storage.ComplianceOperatorCheckResultV2_FAIL,
			LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 10, 5, 0, 0, time.UTC)),
		},
	}
	cases := map[string]struct {
		hasRunningScan  bool
		failedInfo      *report.FailedCluster
		expectWalk      bool
		expectedScans   []string
		expectedNumRows int
	}{
		"running scan returns no rows without querying the datastore": {
			hasRunningScan: true,
		},
		"every scan failed the audit": {
			failedInfo: &report.FailedCluster{
				FailedScans: []*storage.ComplianceOperatorScanV2{{ScanName: "scan-a"}, {ScanName: "scan-b"}},
			},
		},
		"running scan with failed scans still reports successful scans": {
			hasRunningScan: true,
			failedInfo: &report.FailedCluster{
				ClusterId:   "cluster-0",
				ClusterName: "cluster-0",
				Reasons:     []string{"timeout"},
				FailedScans: []*storage.ComplianceOperatorScanV2{{ScanName: "scan-b"}},
			},
			expectWalk:      true,
			expectedScans:   []string{"scan-a"},
			expectedNumRows: 1,
		},
		"no running scan queries the datastore": {
			expectWalk:      true,
			expectedScans:   []string{"scan-a", "scan-b"},
			expectedNumRows: 2,
		},
	}
	for tname, tc := range cases {
		s.Run(tname, func() {
			ctx := context.Background()
			clusterID := "cluster-0"
			req := &report.Request{
				Ctx:          ctx,
				ScanConfigID: scanConfigID,
				ClusterIDs:   []string{clusterID},
				Profiles:     []string{"profile-0"},
				ClusterData: map[string]*report.ClusterData{
					clusterID: {
						ClusterId:      clusterID,
						ClusterName:    clusterID,
						ScanNames:      []string{"scan-a", "scan-b"},
						FailedInfo:     tc.failedInfo,
						HasRunningScan: tc.hasRunningScan,
					},
				},
			}
			if tc.expectWalk {
				s.checkResultsDS.EXPECT().WalkByQuery(gomock.Eq(ctx), gomock.Any(), gomock.Any()).
					Times(1).
					DoAndReturn(func(_ context.Context, query *v1.Query, fn checkResultWalkByQuery) error {
						queriedScans := scanNamesFromQuery(s.T(), query)
						assert.ElementsMatch(s.T(), tc.expectedScans, queriedScans)
						// Only results matching the queried scan names reach the walk function.
						for _, cr := range checkResults {
							if slices.Contains(queriedScans, cr.GetScanName()) {
								_ = fn(cr)
							}
						}
						return nil
					})
			}
			s.aggregator.aggreateResults = mockWalkByQueryWrapper
			res := s.aggregator.GetReportData(req)
			assert.Len(s.T(), res.ResultCSVs[clusterID], tc.expectedNumRows)
		})
	}
}

// scanNamesFromQuery extracts the values of the ComplianceOperatorScanName matches from a
// query built with AddExactMatches(search.ComplianceOperatorScanName, ...): a single value
// is a MatchFieldQuery directly in the top-level conjunction, multiple values are wrapped
// in a disjunction.
func scanNamesFromQuery(t *testing.T, query *v1.Query) []string {
	t.Helper()
	names := make([]string, 0, 2)
	collect := func(q *v1.Query) {
		if mfq := q.GetBaseQuery().GetMatchFieldQuery(); mfq.GetField() == search.ComplianceOperatorScanName.String() {
			names = append(names, strings.Trim(mfq.GetValue(), "\""))
		}
	}
	for _, q := range query.GetConjunction().GetQueries() {
		if disjunction := q.GetDisjunction(); disjunction != nil {
			for _, dq := range disjunction.GetQueries() {
				collect(dq)
			}
			continue
		}
		collect(q)
	}
	return names
}

func (s *ComplianceResultsAggregatorSuite) Test_WalkByQuery() {
	clusterID := "cluster-1"
	cases := map[string]walkByQueryTestCase{
		"pass check no error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"fail check no error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_FAIL),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"mixed check no error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_INCONSISTENT),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"profile search error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return nil, errors.New("error")
			},
			expectError: true,
		},
		"profile not found": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return []*storage.ComplianceOperatorProfileV2{}, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"remediation search error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return nil, errors.New("error")
			},
			expectError: true,
		},
		"remediation not found": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return []*storage.ComplianceOperatorRemediationV2{}, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"rule search error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return nil, errors.New("error")
			},
			expectError: true,
		},
		"rule not found": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return []*storage.ComplianceOperatorRuleV2{}, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"benchmark not found": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return []*storage.ComplianceOperatorProfileV2{
					{
						Name:           "not-found",
						ProfileVersion: "1.0.1",
					},
				}, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return []*storage.ComplianceOperatorBenchmarkV2{}, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"control search error": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return nil, errors.New("error")
			},
			expectError: true,
		},
		"control not found": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return []*datastore.ControlResult{}, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"profile without benchmark mapping renders control reference as N/A": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return []*storage.ComplianceOperatorProfileV2{
					{
						Name:           "my-custom-tailored-profile",
						ProfileVersion: "1.0.0",
						OperatorKind:   storage.ComplianceOperatorProfileV2_TAILORED_PROFILE,
					},
				}, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return []*storage.ComplianceOperatorBenchmarkV2{}, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"profile with benchmark but no matching controls renders control reference as N/A": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return []*storage.ComplianceOperatorProfileV2{
					{
						Name:           "ocp4-e8",
						ProfileVersion: "1.0.0",
						OperatorKind:   storage.ComplianceOperatorProfileV2_PROFILE,
					},
				}, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return []*datastore.ControlResult{}, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		// getCheckResult not used here to test nil LastStartedTime
		"nil last started time renders assessment time as N/A": {
			check: &storage.ComplianceOperatorCheckResultV2{
				ClusterName:  "cluster-1",
				CheckName:    "check",
				Description:  "description",
				Status:       storage.ComplianceOperatorCheckResultV2_PASS,
				Rationale:    "rationale",
				Instructions: "instructions",
			},
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: "N/A",
		},
		"scan name with role suffix resolves node role": {
			check: getCheckResultWithScanName(storage.ComplianceOperatorCheckResultV2_PASS, "ocp4-cis-infra"),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"scan name without role suffix renders node role as N/A": {
			check: getCheckResultWithScanName(storage.ComplianceOperatorCheckResultV2_PASS, "ocp4-cis"),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return profiles, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
		"profile matching benchmark regex resolves controls": {
			check: getCheckResult(storage.ComplianceOperatorCheckResultV2_PASS),
			expectedProfiles: func() ([]*storage.ComplianceOperatorProfileV2, error) {
				return []*storage.ComplianceOperatorProfileV2{
					{
						Name:           "ocp4-cis",
						ProfileVersion: "1.4.0",
						OperatorKind:   storage.ComplianceOperatorProfileV2_PROFILE,
					},
				}, nil
			},
			expectedRemediations: func() ([]*storage.ComplianceOperatorRemediationV2, error) {
				return remediations, nil
			},
			expectedRules: func() ([]*storage.ComplianceOperatorRuleV2, error) {
				return rules, nil
			},
			expectedBenchmarks: func() ([]*storage.ComplianceOperatorBenchmarkV2, error) {
				return benchmarks, nil
			},
			expectedControls: func() ([]*datastore.ControlResult, error) {
				return controls, nil
			},
			expectedAssessmentTime: expectedFormattedTimestamp,
		},
	}
	for tname, tcase := range cases {
		s.Run(tname, func() {
			if tcase.expectedProfiles != nil {
				s.profileDS.EXPECT().SearchProfiles(gomock.Any(), gomock.Any()).Times(1).Return(tcase.expectedProfiles())
			}
			if tcase.expectedRemediations != nil {
				s.remediationDS.EXPECT().SearchRemediations(gomock.Any(), gomock.Any()).Times(1).Return(tcase.expectedRemediations())
			}
			if tcase.expectedRules != nil {
				s.ruleDS.EXPECT().SearchRules(gomock.Any(), gomock.Any()).Times(1).Return(tcase.expectedRules())
			}
			if tcase.expectedControls != nil {
				s.ruleDS.EXPECT().GetControlsByRulesAndBenchmarks(gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(tcase.expectedControls())
			}
			var results []*report.ResultRow
			status := &checkStatus{}
			err := s.aggregator.AggregateResults(context.Background(), clusterID, &results, status)(tcase.check)
			if tcase.expectError {
				assert.Error(s.T(), err)
			} else {
				assert.NoError(s.T(), err)
				assertStatus(s.T(), tcase.check.GetStatus(), status)
				require.Len(s.T(), results, 1)
				assertResult(s.T(), tcase, results[0])
			}
		})
	}
}

func (s *ComplianceResultsAggregatorSuite) SetupTest() {
	s.ctrl = gomock.NewController(s.T())
	s.checkResultsDS = checkResultsMocks.NewMockDataStore(s.ctrl)
	s.scanDS = scanMocks.NewMockDataStore(s.ctrl)
	s.profileDS = profileMocks.NewMockDataStore(s.ctrl)
	s.remediationDS = remediationMocks.NewMockDataStore(s.ctrl)
	s.ruleDS = ruleMocks.NewMockDataStore(s.ctrl)

	s.aggregator = NewAggregator(s.checkResultsDS, s.scanDS, s.profileDS, s.remediationDS, s.ruleDS)
}

func getRequest(ctx context.Context, numClusters, numProfiles, numFailedClusters, numFullyFailedClusters int) *report.Request {
	ret := &report.Request{
		Ctx:          ctx,
		ScanConfigID: scanConfigID,
		ClusterIDs:   getNames("cluster", numClusters),
		Profiles:     getNames("profile", numProfiles),
	}
	clusterData := make(map[string]*report.ClusterData)
	totalExtra := numFailedClusters + numFullyFailedClusters
	for i := 0; i < numClusters+totalExtra; i++ {
		id := fmt.Sprintf("cluster-%d", i)
		var profileNames []string
		for j := range numProfiles {
			profileNames = append(profileNames, fmt.Sprintf("profile-%d", j))
		}
		clusterData[id] = &report.ClusterData{
			ClusterId:   id,
			ClusterName: id,
			ScanNames:   profileNames,
		}
	}
	if numFailedClusters > 0 {
		for i := numClusters; i < numFailedClusters+numClusters; i++ {
			id := fmt.Sprintf("cluster-%d", i)
			ret.ClusterIDs = append(ret.ClusterIDs, id)
			failedInfo := &report.FailedCluster{
				ClusterId:       id,
				ClusterName:     id,
				Reasons:         []string{"timeout"},
				OperatorVersion: "v1.6.0",
				FailedScans: func() []*storage.ComplianceOperatorScanV2 {
					var scans []*storage.ComplianceOperatorScanV2
					for _, scanName := range clusterData[id].ScanNames {
						scans = append(scans, &storage.ComplianceOperatorScanV2{
							ScanName: scanName,
						})
					}
					return scans
				}(),
			}
			clusterData[id].FailedInfo = failedInfo
		}
		ret.NumFailedClusters = numFailedClusters
	}
	// Fully-failed clusters: FailedInfo set but FailedScans empty (e.g. sensor
	// disconnected, cluster never reported). Results aggregator should skip these
	// entirely to avoid including stale data.
	if numFullyFailedClusters > 0 {
		offset := numClusters + numFailedClusters
		for i := offset; i < offset+numFullyFailedClusters; i++ {
			id := fmt.Sprintf("cluster-%d", i)
			ret.ClusterIDs = append(ret.ClusterIDs, id)
			clusterData[id].FailedInfo = &report.FailedCluster{
				ClusterId:   id,
				ClusterName: id,
				Reasons:     []string{"cluster did not report any results"},
			}
		}
		ret.NumFailedClusters += numFullyFailedClusters
	}
	ret.ClusterData = clusterData
	return ret
}

func getNames(prefix string, num int) []string {
	ret := make([]string, 0, 2)
	for i := range num {
		ret = append(ret, fmt.Sprintf("%s-%d", prefix, i))
	}
	return ret
}

func mockWalkByQueryWrapper(_ context.Context, clusterID string, clusterResults *[]*report.ResultRow, status *checkStatus) checkResultWalkByQuery {
	return func(check *storage.ComplianceOperatorCheckResultV2) error {
		status.aggregateCheckResultStatus(check.GetStatus())
		*clusterResults = append(*clusterResults, getRowFromCluster(check.GetCheckName(), clusterID))
		return nil
	}
}

func getRowFromCluster(check, clusterID string) *report.ResultRow {
	return &report.ResultRow{
		ClusterName:    clusterID,
		CheckName:      fmt.Sprintf("check-%s-%s", clusterID, check),
		Description:    fmt.Sprintf("description-%s-%s", clusterID, check),
		Status:         fmt.Sprintf("status-%s-%s", clusterID, check),
		Rationale:      fmt.Sprintf("rationale-%s-%s", clusterID, check),
		Instructions:   fmt.Sprintf("instructions-%s-%s", clusterID, check),
		Profile:        fmt.Sprintf("profile-%s-%s", clusterID, check),
		ProfileType:    fmt.Sprintf("profiletype-%s-%s", clusterID, check),
		ControlRef:     fmt.Sprintf("control-%s-%s", clusterID, check),
		Remediation:    fmt.Sprintf("remediation=%s-%s", clusterID, check),
		AssessmentTime: "N/A",
	}
}

func assertResults(t *testing.T, tcase getReportDataTestCase, res *report.Results) {
	assert.Equal(t, tcase.numClusters+tcase.numFailedClusters+tcase.numFullyFailedClusters, res.Clusters)
	assert.Equal(t, tcase.numProfiles, len(res.Profiles))
	if tcase.expectedWalkByErr != nil {
		assert.Equal(t, 0, res.TotalPass)
		assert.Equal(t, 0, res.TotalFail)
		assert.Equal(t, 0, res.TotalMixed)
		assert.Len(t, res.ResultCSVs, 0)
		return
	}
	assert.Equal(t, tcase.numPassedChecksPerCluster*tcase.numClusters, res.TotalPass)
	assert.Equal(t, tcase.numFailedChecksPerCluster*tcase.numClusters, res.TotalFail)
	assert.Equal(t, tcase.numMixedChecksPerCluster*tcase.numClusters, res.TotalMixed)
	for i := 0; i < tcase.numClusters; i++ {
		clusterID := fmt.Sprintf("cluster-%d", i)
		var expResults []*report.ResultRow
		for j := 0; j < tcase.numPassedChecksPerCluster; j++ {
			row := getRowFromCluster(fmt.Sprintf("pass-check-%d", j), clusterID)
			expResults = append(expResults, row)
		}
		for j := 0; j < tcase.numFailedChecksPerCluster; j++ {
			row := getRowFromCluster(fmt.Sprintf("fail-check-%d", j), clusterID)
			expResults = append(expResults, row)
		}
		for j := 0; j < tcase.numMixedChecksPerCluster; j++ {
			row := getRowFromCluster(fmt.Sprintf("mixed-check-%d", j), clusterID)
			expResults = append(expResults, row)
		}
		assert.Equal(t, expResults, res.ResultCSVs[clusterID])
	}
}

func getCheckResult(status storage.ComplianceOperatorCheckResultV2_CheckStatus) *storage.ComplianceOperatorCheckResultV2 {
	return &storage.ComplianceOperatorCheckResultV2{
		ClusterName:     "cluster-1",
		CheckName:       "check",
		Description:     "description",
		Status:          status,
		Rationale:       "rationale",
		Instructions:    "instructions",
		LastStartedTime: timestamppb.New(time.Date(2025, 5, 7, 12, 0, 0, 0, time.UTC)),
	}
}

func TestGetNodeRole(t *testing.T) {
	cases := map[string]struct {
		scanName    string
		profileName string
		expected    string
	}{
		"role suffix is extracted": {
			scanName:    "ocp4-cis-node-infra",
			profileName: "ocp4-cis-node",
			expected:    "infra",
		},
		"role suffix with hyphens is extracted in full": {
			scanName:    "ocp4-cis-node-control-plane",
			profileName: "ocp4-cis-node",
			expected:    "control-plane",
		},
		"master role suffix is extracted": {
			scanName:    "ocp4-cis-node-master",
			profileName: "ocp4-cis-node",
			expected:    "master",
		},
		"no suffix means no specific role (platform scan or Compliance Operator's @all selector)": {
			scanName:    "ocp4-cis-node",
			profileName: "ocp4-cis-node",
			expected:    NODE_ROLE_NOT_APPLICABLE,
		},
		"scan name unrelated to profile name yields not applicable": {
			scanName:    "some-other-scan",
			profileName: "ocp4-cis-node",
			expected:    NODE_ROLE_NOT_APPLICABLE,
		},
		"empty scan name yields not applicable": {
			scanName:    "",
			profileName: "ocp4-cis-node",
			expected:    NODE_ROLE_NOT_APPLICABLE,
		},
		"unknown profile name yields data not available": {
			scanName:    "ocp4-cis-node-infra",
			profileName: "",
			expected:    DATA_NOT_AVAILABLE,
		},
	}
	for tname, tcase := range cases {
		t.Run(tname, func(t *testing.T) {
			check := &storage.ComplianceOperatorCheckResultV2{ScanName: tcase.scanName}
			assert.Equal(t, tcase.expected, getNodeRole(check, tcase.profileName))
		})
	}
}

func getCheckResultWithScanName(status storage.ComplianceOperatorCheckResultV2_CheckStatus, scanName string) *storage.ComplianceOperatorCheckResultV2 {
	check := getCheckResult(status)
	check.ScanName = scanName
	return check
}

func assertStatus(t *testing.T, expected storage.ComplianceOperatorCheckResultV2_CheckStatus, actual *checkStatus) {
	switch expected {
	case storage.ComplianceOperatorCheckResultV2_PASS:
		assert.Equal(t, 1, actual.totalPass)
		assert.Equal(t, 0, actual.totalFail)
		assert.Equal(t, 0, actual.totalMixed)
	case storage.ComplianceOperatorCheckResultV2_FAIL:
		assert.Equal(t, 0, actual.totalPass)
		assert.Equal(t, 1, actual.totalFail)
		assert.Equal(t, 0, actual.totalMixed)
	default:
		assert.Equal(t, 0, actual.totalPass)
		assert.Equal(t, 0, actual.totalFail)
		assert.Equal(t, 1, actual.totalMixed)
	}
}

func assertResult(t *testing.T, tcase walkByQueryTestCase, row *report.ResultRow) {
	assert.Equal(t, tcase.check.GetClusterName(), row.ClusterName)
	assert.Equal(t, tcase.check.GetCheckName(), row.CheckName)
	assert.Equal(t, tcase.check.GetDescription(), row.Description)
	assert.Equal(t, tcase.check.GetStatus().String(), row.Status)
	assert.Equal(t, tcase.check.GetRationale(), row.Rationale)
	assert.Equal(t, tcase.check.GetInstructions(), row.Instructions)
	assert.Equal(t, tcase.expectedAssessmentTime, row.AssessmentTime)
	if tcase.expectedProfiles != nil {
		expProfiles, _ := tcase.expectedProfiles()
		profileName := ""
		if len(expProfiles) < 1 {
			assert.Equal(t, DATA_NOT_AVAILABLE, row.Profile)
			assert.Equal(t, DATA_NOT_AVAILABLE, row.ProfileType)
		} else {
			require.Len(t, expProfiles, 1)
			assert.Equal(t, fmt.Sprintf("%s %s", expProfiles[0].GetName(), expProfiles[0].GetProfileVersion()), row.Profile)
			assert.Equal(t, operatorKindToHumanReadable(expProfiles[0].GetOperatorKind()), row.ProfileType)
			profileName = expProfiles[0].GetName()
		}
		assert.Equal(t, getNodeRole(tcase.check, profileName), row.NodeRole)
	}
	if tcase.expectedRemediations != nil {
		expRemediations, _ := tcase.expectedRemediations()
		if len(expRemediations) == 0 {
			assert.Equal(t, NO_REMEDIATION, row.Remediation)
		} else {
			expRemediationNames := make([]string, 0, len(remediations))
			for _, remediation := range expRemediations {
				expRemediationNames = append(expRemediationNames, remediation.GetName())
			}
			assert.Equal(t, strings.Join(expRemediationNames, ","), row.Remediation)
		}
	}
	if tcase.expectedRules == nil {
		return
	}
	expRules, _ := tcase.expectedRules()
	if len(expRules) != 1 {
		assert.Equal(t, DATA_NOT_AVAILABLE, row.ControlRef)
		return
	}
	if tcase.expectedBenchmarks == nil {
		assert.Equal(t, DATA_NOT_AVAILABLE, row.ControlRef)
		return
	}
	expBench, _ := tcase.expectedBenchmarks()
	if len(expBench) == 0 {
		assert.Equal(t, CONTROL_NOT_APPLICABLE, row.ControlRef)
		return
	}
	if tcase.expectedControls == nil {
		return
	}
	expControls, _ := tcase.expectedControls()
	if len(expControls) == 0 {
		assert.Equal(t, CONTROL_NOT_APPLICABLE, row.ControlRef)
		return
	}
	expControlInfos := make([]string, 0, len(expControls))
	for _, c := range expControls {
		expControlInfos = append(expControlInfos, fmt.Sprintf("%s %s", c.Standard, c.Control))
	}
	assert.Equal(t, strings.Join(expControlInfos, ","), row.ControlRef)
}
