package alertmanager

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	alertMocks "github.com/stackrox/rox/central/alert/datastore/mocks"
	alertviews "github.com/stackrox/rox/central/alert/views"
	"github.com/stackrox/rox/central/detection"
	runtimeDetectorMocks "github.com/stackrox/rox/central/detection/runtime/mocks"
	policyMocks "github.com/stackrox/rox/central/policy/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/booleanpolicy/fieldnames"
	"github.com/stackrox/rox/pkg/booleanpolicy/violationmessages/printer"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/fixtures"
	notifierMocks "github.com/stackrox/rox/pkg/notifier/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/protoconv"
	"github.com/stackrox/rox/pkg/protomock"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

var (
	now        = time.Now()
	yesterday  = now.Add(-24 * time.Hour)
	twoDaysAgo = now.Add(-2 * 24 * time.Hour)

	nowProcess        = getProcessIndicator(now)
	yesterdayProcess  = getProcessIndicator(yesterday)
	twoDaysAgoProcess = getProcessIndicator(twoDaysAgo)

	firstKubeEventViolation  = getKubeEventViolation("1", yesterday)
	secondKubeEventViolation = getKubeEventViolation("2", now)

	firstNetworkFlowViolation  = getNetworkFlowViolation("1", yesterday)
	secondNetworkFlowViolation = getNetworkFlowViolation("2", now)

	nowFileAccessViolation        = getFileAccess(now)
	yesterdayFileAccessViolation  = getFileAccess(yesterday)
	twoDaysAgoFileAccessViolation = getFileAccess(twoDaysAgo)
)

// alertToMatchKey converts a *storage.Alert to an *alertviews.AlertMatchKey,
// extracting the fields the same way the alertAdapter does in the impl file.
func alertToMatchKey(a *storage.Alert) *alertviews.AlertMatchKey {
	key := &alertviews.AlertMatchKey{
		ID:             a.GetId(),
		PolicyID:       a.GetPolicy().GetId(),
		State:          int(a.GetState()),
		LifecycleStage: int(a.GetLifecycleStage()),
	}

	// Deployment fields
	if dep := a.GetDeployment(); dep != nil {
		key.DeploymentID = new(dep.GetId())
		key.DeploymentInactive = new(dep.GetInactive())
	}

	// Resource fields
	if res := a.GetResource(); res != nil {
		key.ResourceType = new(int(res.GetResourceType()))
		key.ResourceName = new(res.GetName())
		key.ClusterID = new(res.GetClusterId())
		key.Namespace = new(res.GetNamespace())
	}

	// Node fields
	if node := a.GetNode(); node != nil {
		key.NodeID = new(node.GetId())
		key.NodeName = new(node.GetName())
		if key.ClusterID == nil || *key.ClusterID == "" {
			key.ClusterID = new(node.GetClusterId())
		}
	}

	// Top-level cluster ID fallback (for deployment alerts)
	if key.ClusterID == nil || *key.ClusterID == "" {
		key.ClusterID = new(a.GetClusterId())
	}

	// Top-level namespace fallback (for deployment alerts)
	if key.Namespace == nil || *key.Namespace == "" {
		key.Namespace = new(a.GetNamespace())
	}

	return key
}

// alertsToMatchKeys converts a slice of *storage.Alert to a slice of *alertviews.AlertMatchKey.
func alertsToMatchKeys(alerts []*storage.Alert) []*alertviews.AlertMatchKey {
	keys := make([]*alertviews.AlertMatchKey, len(alerts))
	for i, alert := range alerts {
		keys[i] = alertToMatchKey(alert)
	}
	return keys
}

func getKubeEventViolation(msg string, violationTime time.Time) *storage.Alert_Violation {
	return &storage.Alert_Violation{
		Message: msg,
		Type:    storage.Alert_Violation_K8S_EVENT,
		Time:    protocompat.ConvertTimeToTimestampOrNil(&violationTime),
	}
}

func getNetworkFlowViolation(msg string, networkFlowTimestamp time.Time) *storage.Alert_Violation {
	return &storage.Alert_Violation{
		Message: msg,
		MessageAttributes: &storage.Alert_Violation_KeyValueAttrs_{
			KeyValueAttrs: &storage.Alert_Violation_KeyValueAttrs{
				Attrs: []*storage.Alert_Violation_KeyValueAttrs_KeyValueAttr{
					{
						Key:   "NetworkFlowTimestamp",
						Value: networkFlowTimestamp.Format("2006-01-02 15:04:05 UTC"),
					},
				},
			},
		},
		Type: storage.Alert_Violation_NETWORK_FLOW,
	}
}

func getProcessIndicator(processTime time.Time) *storage.ProcessIndicator {
	return &storage.ProcessIndicator{
		Signal: &storage.ProcessSignal{
			Name: "apt-get",
			Time: protocompat.ConvertTimeToTimestampOrNil(&processTime),
		},
	}
}

func getFileAccess(accessTime time.Time) *storage.FileAccess {
	return &storage.FileAccess{
		File: &storage.FileAccess_File{
			ActualPath:    "/etc/passwd",
			EffectivePath: "/etc/passwd",
		},
		Operation: storage.FileAccess_OPEN,
		Timestamp: protocompat.ConvertTimeToTimestampOrNil(&accessTime),
		Process:   getProcessIndicator(accessTime),
	}
}

func getFakeFileAccessAlert(accesses ...*storage.FileAccess) *storage.Alert {
	violations := make([]*storage.Alert_Violation, 0, len(accesses))
	for _, access := range accesses {
		violations = append(violations, printer.GenerateFileAccessViolation(access))
	}
	return &storage.Alert{
		LifecycleStage: storage.LifecycleStage_RUNTIME,
		Violations:     violations,
	}
}

func getFakeRuntimeAlert(indicators ...*storage.ProcessIndicator) *storage.Alert {
	v := &storage.Alert_ProcessViolation{Processes: indicators}
	printer.UpdateProcessAlertViolationMessage(v)
	return &storage.Alert{
		LifecycleStage:   storage.LifecycleStage_RUNTIME,
		ProcessViolation: v,
	}
}

func runtimeDeploymentAlert(id, depID string, inactive bool, process *storage.ProcessIndicator) *storage.Alert {
	v := &storage.Alert_ProcessViolation{Processes: []*storage.ProcessIndicator{process}}
	printer.UpdateProcessAlertViolationMessage(v)
	return &storage.Alert{
		Id:     id,
		Policy: getPolicies()[0],
		Entity: &storage.Alert_Deployment_{
			Deployment: &storage.Alert_Deployment{
				Id:       depID,
				Name:     depID,
				Inactive: inactive,
			},
		},
		LifecycleStage:   storage.LifecycleStage_RUNTIME,
		State:            storage.ViolationState_ACTIVE,
		Time:             protocompat.GetProtoTimestampFromSeconds(100),
		ProcessViolation: v,
	}
}

func getFakeResourceRuntimeAlert(resourceType storage.Alert_Resource_ResourceType, resourceName, clusterID, namespaceID, namespace string) *storage.Alert {
	return &storage.Alert{
		LifecycleStage: storage.LifecycleStage_RUNTIME,
		Entity: &storage.Alert_Resource_{
			Resource: &storage.Alert_Resource{
				ResourceType: resourceType,
				Name:         resourceName,
				ClusterId:    clusterID,
				ClusterName:  "prod cluster",
				Namespace:    namespace,
				NamespaceId:  namespaceID,
			},
		},
	}
}

func appendViolations(alert *storage.Alert, violations ...*storage.Alert_Violation) *storage.Alert {
	alert.Violations = append(alert.Violations, violations...)
	return alert
}

func TestAlertManager(t *testing.T) {
	suite.Run(t, new(AlertManagerTestSuite))
}

type AlertManagerTestSuite struct {
	suite.Suite

	alertsMock          *alertMocks.MockDataStore
	notifierMock        *notifierMocks.MockProcessor
	runtimeDetectorMock *runtimeDetectorMocks.MockDetector
	policySet           detection.PolicySet

	alertManager AlertManager

	mockCtrl *gomock.Controller
	ctx      context.Context
}

func (suite *AlertManagerTestSuite) SetupTest() {
	suite.ctx = context.Background()
	suite.mockCtrl = gomock.NewController(suite.T())
	suite.alertsMock = alertMocks.NewMockDataStore(suite.mockCtrl)
	suite.notifierMock = notifierMocks.NewMockProcessor(suite.mockCtrl)
	suite.runtimeDetectorMock = runtimeDetectorMocks.NewMockDetector(suite.mockCtrl)
	suite.policySet = detection.NewPolicySet(policyMocks.NewMockDataStore(suite.mockCtrl), nil, nil)

	suite.alertManager = New(suite.notifierMock, suite.alertsMock, suite.runtimeDetectorMock)
}

func (suite *AlertManagerTestSuite) TearDownTest() {
	suite.mockCtrl.Finish()
}

// Returns a function that can be used to match *v1.Query,
// which ensure that the query specifies all the fields.
func queryHasFields(fields ...search.FieldLabel) func(interface{}) bool {
	return func(in interface{}) bool {
		q := in.(*v1.Query)

		fieldsFound := make([]bool, len(fields))
		search.ApplyFnToAllBaseQueries(q, func(bq *v1.BaseQuery) {
			mfQ, ok := bq.GetQuery().(*v1.BaseQuery_MatchFieldQuery)
			if !ok {
				return
			}
			for i, field := range fields {
				if mfQ.MatchFieldQuery.GetField() == field.String() {
					fieldsFound[i] = true
				}
			}
		})

		for _, found := range fieldsFound {
			if !found {
				return false
			}
		}
		return true
	}
}

func (suite *AlertManagerTestSuite) TestNotifyAndUpdateBatch() {
	alerts := []*storage.Alert{fixtures.GetAlert(), fixtures.GetAlert()}
	alerts[0].GetPolicy().Id = "Pol1"
	alerts[0].GetDeployment().Id = "Dep1"
	alerts[1].GetPolicy().Id = "Pol2"
	alerts[1].GetDeployment().Id = "Dep2"

	suite.T().Setenv(env.AlertRenotifDebounceDuration.EnvVar(), "5m")

	resolvedAlerts := []*storage.Alert{alerts[0].CloneVT(), alerts[1].CloneVT()}
	resolvedAlerts[0].ResolvedAt = protoconv.MustConvertTimeToTimestamp(time.Now().Add(-10 * time.Minute))
	resolvedAlerts[1].ResolvedAt = protoconv.MustConvertTimeToTimestamp(time.Now().Add(-2 * time.Minute))

	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx,
		testutils.PredMatcher("query for dep 1", func(q *v1.Query) bool {
			return strings.Contains(protocompat.MarshalTextString(q), "Dep1")
		}), false).Return([]*storage.Alert{resolvedAlerts[0]}, nil)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx,
		testutils.PredMatcher("query for dep 2", func(q *v1.Query) bool {
			return strings.Contains(protocompat.MarshalTextString(q), "Dep2")
		}), false).Return([]*storage.Alert{resolvedAlerts[1]}, nil)

	// Only the first alert will get notified
	suite.notifierMock.EXPECT().ProcessAlert(suite.ctx, alerts[0])
	// All alerts will still get inserted
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, alerts)
	suite.NoError(suite.alertManager.(*alertManagerImpl).notifyAndUpdateBatch(suite.ctx, alerts))
}

func (suite *AlertManagerTestSuite) TestGetAlertsByPolicy() {
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, testutils.PredMatcher("query for violation state, policy", queryHasFields(search.ViolationState, search.PolicyID)), true).Return(([]*alertviews.AlertMatchKey)(nil), nil)

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, nil, WithPolicyID("pid"))
	suite.False(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestGetAlertsByDeployment() {
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, testutils.PredMatcher("query for violation state, deployment", queryHasFields(search.ViolationState, search.DeploymentID)), true).Return(([]*alertviews.AlertMatchKey)(nil), nil)

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, nil, WithDeploymentID("did", false))
	suite.False(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestGetAlertsByClusterAndResource() {
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx,
		testutils.PredMatcher("query for violation state, cluster id and resource type", queryHasFields(search.ViolationState, search.ClusterID, search.ResourceType)), true,
	).Return(([]*alertviews.AlertMatchKey)(nil), nil)

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, nil, WithLifecycleStage(storage.LifecycleStage_RUNTIME), WithClusterID("cid"), WithNamespace("nn"), WithResource("rn", storage.Alert_Resource_SECRETS))
	suite.False(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestOnUpdatesWhenAlertsDoNotChange() {
	alerts := getAlerts()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Phase 2 batch-fetches all matching alerts (they match exactly so mergeAlerts returns the old alert unchanged)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return(alerts, nil)
	// No updates should be attempted because the merged alerts equal the old alerts

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, alerts)
	suite.False(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMarksOldAlertsResolved() {
	alerts := getAlerts()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Phase 2 batch-fetches the matched alerts (alerts[1] and alerts[2])
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return(alerts[1:], nil)

	// Unchanged alerts should not be updated (they match exactly so mergeAlerts returns old == new).

	// Alert 0 should be marked as resolved and we should get a notification for it.
	suite.alertsMock.EXPECT().MarkAlertsResolvedBatch(suite.ctx, alerts[0].GetId()).Return([]*storage.Alert{alerts[0]}, nil)
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), alerts[0]).Return()

	// Make one of the alerts not appear in the current alerts.
	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, alerts[1:])
	suite.True(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestSendsNotificationsForNewAlerts() {
	alerts := getAlerts()

	// Make one of the alerts not appear in the previous alerts.
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts[1:]), nil)

	// Phase 2 batch-fetches the matched alerts (alerts[1] and alerts[2])
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return(alerts[1:], nil)

	// Only the new alert (alerts[0]) will be notified and upserted.
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), alerts[0]).Return()
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, []*storage.Alert{alerts[0]}).Return(nil)

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, alerts)
	suite.True(modified.Cardinality() > 0)
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestNewResourceAlertIsAdded() {
	alerts := getResourceAlerts()
	newAlert := fixtures.GetResourceAlert()

	// Only the new alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, []*storage.Alert{newAlert}).Return(nil)

	// We should get a notification for the new alert.
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlerts() {
	alerts := getResourceAlerts()
	newAlert := alerts[0].CloneVT()
	newAlert.Violations[0].Message = "new-violation"

	expectedMergedAlert := newAlert.CloneVT()
	expectedMergedAlert.Violations = append(expectedMergedAlert.Violations, alerts[0].GetViolations()...)

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should notify
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlertsNoNotify() {
	suite.T().Setenv("NOTIFY_EVERY_RUNTIME_EVENT", "false")
	alerts := getResourceAlerts()
	newAlert := alerts[0].CloneVT()
	newAlert.Violations[0].Message = "new-violation"

	expectedMergedAlert := newAlert.CloneVT()
	expectedMergedAlert.Violations = append(expectedMergedAlert.Violations, alerts[0].GetViolations()...)

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should not notify

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeMultipleResourceAlerts() {
	alerts := getResourceAlerts()
	newAlert := alerts[0].CloneVT()
	newAlert.Violations[0].Message = "new-violation"
	newAlert2 := alerts[0].CloneVT()
	newAlert2.Violations[0].Message = "new-violation-2"

	// Phase 2 batch-fetches the matched alert for merging (one unique ID)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// There will be one batched call to UpsertAlerts with both alerts
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Len(2)).Return(nil)

	// Updated alert should notify
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert2).Return()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert, newAlert2})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlertsKeepsNewViolationsIfMoreThanMax() {
	alerts := getResourceAlerts()
	newAlert := alerts[0].CloneVT()
	newAlert.Violations = make([]*storage.Alert_Violation, maxRunTimeViolationsPerAlert)
	for i := range maxRunTimeViolationsPerAlert {
		newAlert.Violations[i] = &storage.Alert_Violation{Message: fmt.Sprintf("new-violation-%d", i), Type: storage.Alert_Violation_K8S_EVENT}
	}

	expectedMergedAlert := newAlert.CloneVT()
	expectedMergedAlert.Violations = append(expectedMergedAlert.Violations, alerts[0].GetViolations()...)
	expectedMergedAlert.Violations = expectedMergedAlert.GetViolations()[:maxRunTimeViolationsPerAlert]

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should notify if set to
	if env.NotifyOnEveryRuntimeEvent() {
		suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()
	}

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlertsKeepsNewViolationsIfMoreThanMaxNoNotify() {
	suite.T().Setenv("NOTIFY_EVERY_RUNTIME_EVENT", "false")
	alerts := getResourceAlerts()
	newAlert := alerts[0].CloneVT()
	newAlert.Violations = make([]*storage.Alert_Violation, maxRunTimeViolationsPerAlert)
	for i := range maxRunTimeViolationsPerAlert {
		newAlert.Violations[i] = &storage.Alert_Violation{Message: fmt.Sprintf("new-violation-%d", i), Type: storage.Alert_Violation_K8S_EVENT}
	}

	expectedMergedAlert := newAlert.CloneVT()
	expectedMergedAlert.Violations = append(expectedMergedAlert.Violations, alerts[0].GetViolations()...)
	expectedMergedAlert.Violations = expectedMergedAlert.GetViolations()[:maxRunTimeViolationsPerAlert]

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should not notify

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlertsOnlyKeepsMaxViolations() {
	alerts := getResourceAlerts()
	alerts[0].Violations = make([]*storage.Alert_Violation, maxRunTimeViolationsPerAlert)
	for i := range maxRunTimeViolationsPerAlert {
		alerts[0].Violations[i] = &storage.Alert_Violation{Message: fmt.Sprintf("old-violation-%d", i), Type: storage.Alert_Violation_K8S_EVENT}
	}
	newAlert := alerts[0].CloneVT()
	newAlert.Violations[0].Message = "new-violation"

	expectedMergedAlert := newAlert.CloneVT()

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should notify if set to
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestMergeResourceAlertsOnlyKeepsMaxViolationsNoNotify() {
	suite.T().Setenv("NOTIFY_EVERY_RUNTIME_EVENT", "false")
	alerts := getResourceAlerts()
	alerts[0].Violations = make([]*storage.Alert_Violation, maxRunTimeViolationsPerAlert)
	for i := range maxRunTimeViolationsPerAlert {
		alerts[0].Violations[i] = &storage.Alert_Violation{Message: fmt.Sprintf("old-violation-%d", i), Type: storage.Alert_Violation_K8S_EVENT}
	}
	newAlert := alerts[0].CloneVT()
	newAlert.Violations[0].Message = "new-violation"

	expectedMergedAlert := newAlert.CloneVT()

	// Phase 2 batch-fetches the matched alert for merging
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{alerts[0]}, nil)

	// Only the merged alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		suite.True(protomock.GoMockMatcherEqualMessage(expectedMergedAlert).Matches(got[0]))
		return nil
	})

	// Updated alert should not notify

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Add all the policies from the old alerts so that they aren't marked as stale
	for _, a := range alerts {
		suite.NoError(suite.policySet.UpsertPolicy(a.GetPolicy()))
	}
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestOldResourceAlertAreMarkedAsResolvedWhenPolicyIsRemoved() {
	alerts := getResourceAlerts()
	newAlert := fixtures.GetResourceAlert()

	// Only the new alert will be updated.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, []*storage.Alert{newAlert}).Return(nil)

	// We should get a notifications for new alert
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), newAlert).Return()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts), nil)

	// Don't add any policies to simulate policies being deleted
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	ids := make([]string, 0, len(alerts))
	for _, alert := range alerts {
		ids = append(ids, alert.GetId())
	}

	// Verify that the other alerts get marked as stale and that the notifier sends a notification for them
	suite.alertsMock.EXPECT().MarkAlertsResolvedBatch(suite.ctx, ids).Return(alerts, nil)

	for _, a := range alerts {
		suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), a).Return()
	}

	modifiedDeployments, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{newAlert})
	suite.Equal(0, modifiedDeployments.Cardinality(), "no deployments should be modified when only resource alerts are provided")
	suite.NoError(err, "update should succeed")
}

func (suite *AlertManagerTestSuite) TestAlertDeletedBetweenPhases() {
	alerts := getAlerts()
	incoming := []*storage.Alert{alerts[0]}

	// Phase 1 returns a key that matches the incoming alert.
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(alertsToMatchKeys(alerts[:1]), nil)

	// Phase 2: the alert was deleted between phases — SearchRawAlerts returns empty.
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return(nil, nil)

	// Since the alert is gone, it should be treated as new.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		a := got[0]
		suite.Equal(alerts[0].GetId(), a.GetId())
		suite.NotNil(a.GetFirstOccurred(), "FirstOccurred should be set for new alerts")
		return nil
	})
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, incoming)
	suite.NoError(err)
	suite.True(modified.Cardinality() > 0)
}

func (suite *AlertManagerTestSuite) TestDeploymentMarkedInactiveOnRemoval() {
	dep := &storage.Alert_Deployment{
		Id:   "dep-to-remove",
		Name: "dep-to-remove",
	}
	previousAlert := &storage.Alert{
		Id:             "runtime-alert-1",
		Policy:         getPolicies()[0],
		Entity:         &storage.Alert_Deployment_{Deployment: dep},
		LifecycleStage: storage.LifecycleStage_RUNTIME,
		State:          storage.ViolationState_ACTIVE,
		Time:           protocompat.GetProtoTimestampFromSeconds(100),
	}

	// Phase 1 returns the key for the previous runtime alert.
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).
		Return(alertsToMatchKeys([]*storage.Alert{previousAlert}), nil)

	// The runtime detector says the deployment is being removed.
	suite.runtimeDetectorMock.EXPECT().DeploymentInactive("dep-to-remove").Return(true).AnyTimes()
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	// Batch-fetch full alert for inactive marking.
	fullAlert := previousAlert.CloneVT()
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{fullAlert}, nil)

	// The alert should be updated with deployment.Inactive = true.
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		a := got[0]
		suite.True(a.GetDeployment().GetInactive(), "deployment should be marked inactive")
		return nil
	})

	// The alert should also be resolved (no incoming alerts match it).
	suite.alertsMock.EXPECT().MarkAlertsResolvedBatch(suite.ctx, "runtime-alert-1").Return([]*storage.Alert{previousAlert}, nil)
	// Two notifications: one for the resolved alert, one from notifyUpdatedRuntimeAlerts.
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return().Times(2)

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, nil,
		WithDeploymentID("dep-to-remove", true))
	suite.NoError(err)
	suite.True(modified.Contains("dep-to-remove"), "removed deployment should appear in modified set")
}

func (suite *AlertManagerTestSuite) TestRepeatedDeploymentRemovalPreservesRuntimeAlert() {
	stored := &storage.Alert{
		Id:             "runtime-alert-1",
		Policy:         fixtures.GetNetworkFlowPolicy(),
		Entity:         &storage.Alert_Deployment_{Deployment: &storage.Alert_Deployment{Id: "dep-to-remove"}},
		LifecycleStage: storage.LifecycleStage_RUNTIME,
		State:          storage.ViolationState_ACTIVE,
		Time:           protocompat.GetProtoTimestampFromSeconds(100),
	}
	suite.Require().NoError(suite.policySet.UpsertPolicy(stored.GetPolicy()))
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	// Each removal reads the current persisted state. Only the first should write.
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).
		DoAndReturn(func(context.Context, *v1.Query, bool) ([]*alertviews.AlertMatchKey, error) {
			return alertsToMatchKeys([]*storage.Alert{stored}), nil
		}).Times(2)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).
		Return([]*storage.Alert{stored.CloneVT()}, nil)
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).
		DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
			suite.Require().Len(got, 1)
			a := got[0]
			suite.True(a.GetDeployment().GetInactive())
			suite.Equal(storage.ViolationState_ACTIVE, a.GetState())
			stored = a.CloneVT()
			return nil
		})
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, nil,
		WithDeploymentID("dep-to-remove", true))
	suite.Require().NoError(err)
	suite.True(modified.Contains("dep-to-remove"))

	modified, err = suite.alertManager.AlertAndNotify(suite.ctx, nil,
		WithDeploymentID("dep-to-remove", true))
	suite.Require().NoError(err)
	suite.Empty(modified.AsSlice())
	suite.True(stored.GetDeployment().GetInactive())
	suite.Equal(storage.ViolationState_ACTIVE, stored.GetState())
}

// TestNewRuntimeAlertMarkedInactiveWhenDeploymentGone covers a first runtime
// alert arriving after the deployment is already gone.
func (suite *AlertManagerTestSuite) TestNewRuntimeAlertMarkedInactiveWhenDeploymentGone() {
	incoming := runtimeDeploymentAlert("runtime-alert-new", "dep-gone", false, nowProcess)

	suite.runtimeDetectorMock.EXPECT().DeploymentInactive("dep-gone").Return(true).AnyTimes()
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).Return(nil, nil)
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		a := got[0]
		suite.True(a.GetDeployment().GetInactive(), "new runtime alert should be marked inactive")
		return nil
	})
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{incoming})
	suite.NoError(err)
	suite.True(modified.Contains("dep-gone"))
}

// TestMergedRuntimeAlertMarkedInactiveWhenDeploymentGone covers a later runtime
// alert merging into a stored one after the deployment is already gone.
func (suite *AlertManagerTestSuite) TestMergedRuntimeAlertMarkedInactiveWhenDeploymentGone() {
	previous := runtimeDeploymentAlert("runtime-alert-1", "dep-gone", false, yesterdayProcess)
	incoming := runtimeDeploymentAlert("runtime-alert-incoming", "dep-gone", false, nowProcess)

	suite.runtimeDetectorMock.EXPECT().DeploymentInactive("dep-gone").Return(true).AnyTimes()
	suite.runtimeDetectorMock.EXPECT().PolicySet().Return(suite.policySet).AnyTimes()

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).
		Return(alertsToMatchKeys([]*storage.Alert{previous}), nil)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return([]*storage.Alert{previous.CloneVT()}, nil)

	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		a := got[0]
		suite.True(a.GetDeployment().GetInactive(), "merged runtime alert should be marked inactive")
		suite.Len(a.GetProcessViolation().GetProcesses(), 2, "inactive stamp must not replace the merged processes")
		return nil
	})
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{incoming})
	suite.NoError(err)
	suite.True(modified.Contains("dep-gone"))
}

func (suite *AlertManagerTestSuite) TestUnchangedRuntimeAlertMarkedInactiveWhenDeploymentGone() {
	previous := runtimeDeploymentAlert("runtime-alert-1", "dep-gone", false, yesterdayProcess)
	incoming := runtimeDeploymentAlert("runtime-alert-incoming", "dep-gone", false, yesterdayProcess)

	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).
		Return(alertsToMatchKeys([]*storage.Alert{previous}), nil)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).
		Return([]*storage.Alert{previous.CloneVT()}, nil)
	suite.runtimeDetectorMock.EXPECT().DeploymentInactive("dep-gone").Return(true)
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).
		Return([]*storage.Alert{previous.CloneVT()}, nil)
	suite.alertsMock.EXPECT().UpsertAlerts(suite.ctx, gomock.Any()).DoAndReturn(func(_ context.Context, got []*storage.Alert) error {
		suite.Require().Len(got, 1)
		stored := got[0]
		suite.Equal(previous.GetId(), stored.GetId())
		suite.True(stored.GetDeployment().GetInactive(), "stored runtime alert should be marked inactive")
		return nil
	})
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), gomock.Any()).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, []*storage.Alert{incoming})
	suite.NoError(err)
	suite.True(modified.Contains("dep-gone"))
}

func (suite *AlertManagerTestSuite) TestResolvedDeploymentAlertReturnsDeploymentID() {
	alerts := getAlerts()

	// Phase 1: return all 3 deployment alerts.
	suite.alertsMock.EXPECT().SearchAlertMatchKeys(suite.ctx, gomock.Any(), true).
		Return(alertsToMatchKeys(alerts), nil)

	// Incoming has alerts[1] and alerts[2] but not alerts[0].
	// alerts[1] and alerts[2] match their keys, so Phase 2 batch-fetches them.
	suite.alertsMock.EXPECT().SearchRawAlerts(suite.ctx, gomock.Any(), false).Return(alerts[1:], nil)

	// alerts[0] should be resolved.
	suite.alertsMock.EXPECT().MarkAlertsResolvedBatch(suite.ctx, alerts[0].GetId()).Return([]*storage.Alert{alerts[0]}, nil)
	suite.notifierMock.EXPECT().ProcessAlert(gomock.Any(), alerts[0]).Return()

	modified, err := suite.alertManager.AlertAndNotify(suite.ctx, alerts[1:])
	suite.NoError(err)
	suite.True(modified.Contains(alerts[0].GetDeployment().GetId()),
		"resolved deployment alert's deployment ID should appear in modified set")
}

func TestMergeAlertsPreservesDeploymentInactive(t *testing.T) {
	cases := map[string]struct {
		oldInactive bool
		newInactive bool
		want        bool
	}{
		"stored inactive is kept when Sensor sends a new process": {
			oldInactive: true,
			newInactive: false,
			want:        true,
		},
		"active stays active when both sides are active": {
			oldInactive: false,
			newInactive: false,
			want:        false,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			old := runtimeDeploymentAlert("alert-1", "dep", c.oldInactive, yesterdayProcess)
			newAlert := runtimeDeploymentAlert("alert-incoming", "dep", c.newInactive, nowProcess)
			merged := mergeAlerts(old, newAlert)
			assert.Equal(t, c.want, merged.GetDeployment().GetInactive())
		})
	}
}

func TestMergeProcessesFromOldIntoNew(t *testing.T) {
	for _, c := range []struct {
		desc           string
		old            *storage.Alert
		new            *storage.Alert
		expectedNew    *storage.Alert
		expectedOutput bool
	}{
		{
			desc:           "Equal",
			old:            getFakeRuntimeAlert(yesterdayProcess),
			new:            getFakeRuntimeAlert(yesterdayProcess),
			expectedNew:    nil,
			expectedOutput: false,
		},
		{
			desc:           "Equal with two",
			old:            getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			new:            getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			expectedOutput: false,
		},
		{
			desc:           "New has new",
			old:            getFakeRuntimeAlert(yesterdayProcess),
			new:            getFakeRuntimeAlert(nowProcess),
			expectedNew:    getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			expectedOutput: true,
		},
		{
			desc:           "New has many new",
			old:            getFakeRuntimeAlert(twoDaysAgoProcess, yesterdayProcess),
			new:            getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			expectedNew:    getFakeRuntimeAlert(twoDaysAgoProcess, yesterdayProcess, nowProcess),
			expectedOutput: true,
		},
	} {
		t.Run(c.desc, func(t *testing.T) {
			out := mergeProcessesFromOldIntoNew(c.old, c.new)
			assert.Equal(t, c.expectedOutput, out)
			if c.expectedNew != nil {
				protoassert.Equal(t, c.expectedNew, c.new)
			}
		})
	}
}

func TestMergeFileAccessAlerts(t *testing.T) {
	for _, c := range []struct {
		desc           string
		old            *storage.Alert
		new            *storage.Alert
		expectedNew    *storage.Alert
		expectedOutput bool
	}{
		{
			desc:           "Equal",
			old:            getFakeFileAccessAlert(yesterdayFileAccessViolation),
			new:            getFakeFileAccessAlert(yesterdayFileAccessViolation),
			expectedNew:    nil,
			expectedOutput: false,
		},
		{
			desc:           "Equal with two",
			old:            getFakeFileAccessAlert(yesterdayFileAccessViolation, nowFileAccessViolation),
			new:            getFakeFileAccessAlert(yesterdayFileAccessViolation, nowFileAccessViolation),
			expectedOutput: false,
		},
		{
			desc:           "New has new",
			old:            getFakeFileAccessAlert(yesterdayFileAccessViolation),
			new:            getFakeFileAccessAlert(nowFileAccessViolation),
			expectedNew:    getFakeFileAccessAlert(yesterdayFileAccessViolation, nowFileAccessViolation),
			expectedOutput: true,
		},
		{
			desc:           "New has many new",
			old:            getFakeFileAccessAlert(twoDaysAgoFileAccessViolation, yesterdayFileAccessViolation),
			new:            getFakeFileAccessAlert(yesterdayFileAccessViolation, nowFileAccessViolation),
			expectedNew:    getFakeFileAccessAlert(twoDaysAgoFileAccessViolation, yesterdayFileAccessViolation, nowFileAccessViolation),
			expectedOutput: true,
		},
		{
			desc:           "Empty old alert; non-empty new alert",
			old:            getFakeFileAccessAlert(),
			new:            getFakeFileAccessAlert(yesterdayFileAccessViolation),
			expectedOutput: true,
		},
		{
			desc:           "Empty old alert; non-empty new alert; again",
			old:            getFakeFileAccessAlert(),
			new:            getFakeFileAccessAlert(yesterdayFileAccessViolation, nowFileAccessViolation),
			expectedOutput: true,
		},
		{
			desc: "New has many that exceed max",
			old: func() *storage.Alert {
				accesses := make([]*storage.FileAccess, 30)
				for i := range 30 {
					accesses[i] = getFileAccess(twoDaysAgo.Add(time.Duration(i) * time.Minute))
				}
				return getFakeFileAccessAlert(accesses...)
			}(),
			new: func() *storage.Alert {
				accesses := make([]*storage.FileAccess, 20)
				for i := range 20 {
					accesses[i] = getFileAccess(yesterday.Add(time.Duration(i) * time.Minute))
				}
				return getFakeFileAccessAlert(accesses...)
			}(),
			expectedNew: func() *storage.Alert {
				// Should keep only the newest 40 (prioritize new over old)
				// After merging: 30 old + 20 new = 50 total
				// Slice keeps last 40: indices [10:50]
				// This is old[10:30] (20 old accesses) + new[0:20] (20 new accesses)
				accesses := make([]*storage.FileAccess, maxRunTimeViolationsPerAlert)
				// 20 from old (indices 10-29, the most recent old ones)
				for i := range 20 {
					accesses[i] = getFileAccess(twoDaysAgo.Add(time.Duration(10+i) * time.Minute))
				}
				// All 20 from new
				for i := range 20 {
					accesses[20+i] = getFileAccess(yesterday.Add(time.Duration(i) * time.Minute))
				}
				return getFakeFileAccessAlert(accesses...)
			}(),
			expectedOutput: true,
		},
		{
			desc: "Old at max; new access",
			old: func() *storage.Alert {
				accesses := make([]*storage.FileAccess, maxRunTimeViolationsPerAlert)
				for i := range maxRunTimeViolationsPerAlert {
					accesses[i] = getFileAccess(twoDaysAgo.Add(time.Duration(i) * time.Minute))
				}
				return getFakeFileAccessAlert(accesses...)
			}(),
			new:            getFakeFileAccessAlert(nowFileAccessViolation),
			expectedOutput: false,
		},
	} {
		t.Run(c.desc, func(t *testing.T) {
			out := mergeFileAccessViolations(c.old, c.new)
			assert.Equal(t, c.expectedOutput, out)
			if c.expectedNew != nil {
				protoassert.Equal(t, c.expectedNew, c.new)
			}
		})
	}
}

func TestMergeRunTimeAlerts(t *testing.T) {
	for _, c := range []struct {
		desc           string
		old            *storage.Alert
		new            *storage.Alert
		expectedNew    *storage.Alert
		expectedOutput bool
	}{
		{
			desc: "dfdf",
			old: appendViolations(
				getFakeResourceRuntimeAlert(storage.Alert_Resource_SECRETS, "rn", "cid", "nid", "nn"),
				firstKubeEventViolation,
			),
			new: appendViolations(
				getFakeResourceRuntimeAlert(storage.Alert_Resource_SECRETS, "rn", "cid", "nid", "nn"),
				secondKubeEventViolation,
			),
			expectedNew: appendViolations(
				getFakeResourceRuntimeAlert(storage.Alert_Resource_SECRETS, "rn", "cid", "nid", "nn"),
				secondKubeEventViolation,
				firstKubeEventViolation,
			),
			expectedOutput: true,
		},
		{
			desc:           "Empty old alert; non-empty new alert",
			old:            getFakeRuntimeAlert(),
			new:            getFakeRuntimeAlert(yesterdayProcess),
			expectedNew:    appendViolations(getFakeRuntimeAlert(yesterdayProcess)),
			expectedOutput: true,
		},
		{
			desc:           "Empty old alert; non-empty new alert; again",
			old:            getFakeRuntimeAlert(),
			new:            getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			expectedNew:    appendViolations(getFakeRuntimeAlert(yesterdayProcess, nowProcess)),
			expectedOutput: true,
		},
		{
			desc:           "No process; no event",
			old:            getFakeRuntimeAlert(),
			new:            getFakeRuntimeAlert(),
			expectedOutput: false,
		},
		{
			desc:           "No new process; no event",
			old:            getFakeRuntimeAlert(yesterdayProcess),
			new:            getFakeRuntimeAlert(),
			expectedOutput: false,
		},
		{
			desc:           "No process; no new event",
			old:            appendViolations(getFakeRuntimeAlert(), firstKubeEventViolation),
			new:            getFakeRuntimeAlert(),
			expectedOutput: false,
		},
		{
			desc:           "No process; new event",
			old:            getFakeRuntimeAlert(),
			new:            appendViolations(getFakeRuntimeAlert(), firstKubeEventViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(), firstKubeEventViolation),
			expectedOutput: true,
		},
		{
			desc:           "Equal process; no new event",
			old:            appendViolations(getFakeRuntimeAlert(yesterdayProcess), firstKubeEventViolation),
			new:            appendViolations(getFakeRuntimeAlert(yesterdayProcess)),
			expectedOutput: false,
		},
		{
			desc:           "Equal process; new event",
			old:            appendViolations(getFakeRuntimeAlert(yesterdayProcess), firstKubeEventViolation),
			new:            appendViolations(getFakeRuntimeAlert(yesterdayProcess), secondKubeEventViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(yesterdayProcess), secondKubeEventViolation, firstKubeEventViolation),
			expectedOutput: true,
		},
		{
			desc:           "New process; new event ",
			old:            appendViolations(getFakeRuntimeAlert(yesterdayProcess), firstKubeEventViolation),
			new:            appendViolations(getFakeRuntimeAlert(nowProcess), secondKubeEventViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(yesterdayProcess, nowProcess), secondKubeEventViolation, firstKubeEventViolation),
			expectedOutput: true,
		},
		{
			desc:           "New process; no new event ",
			old:            appendViolations(getFakeRuntimeAlert(yesterdayProcess), firstKubeEventViolation),
			new:            getFakeRuntimeAlert(nowProcess),
			expectedNew:    getFakeRuntimeAlert(yesterdayProcess, nowProcess),
			expectedOutput: true,
		},
		{
			desc:           "Many new process; many new events",
			old:            getFakeRuntimeAlert(twoDaysAgoProcess, yesterdayProcess),
			new:            appendViolations(getFakeRuntimeAlert(yesterdayProcess, nowProcess), firstKubeEventViolation, secondKubeEventViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(twoDaysAgoProcess, yesterdayProcess, nowProcess), firstKubeEventViolation, secondKubeEventViolation),
			expectedOutput: true,
		},
		{
			desc:           "No process; new network flow",
			old:            getFakeRuntimeAlert(),
			new:            appendViolations(getFakeRuntimeAlert(), firstNetworkFlowViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(), firstNetworkFlowViolation),
			expectedOutput: true,
		},
		{
			desc:           "Old process with old flow; new network flow",
			old:            appendViolations(getFakeRuntimeAlert(nowProcess), firstNetworkFlowViolation),
			new:            appendViolations(getFakeRuntimeAlert(nowProcess), secondNetworkFlowViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(nowProcess), secondNetworkFlowViolation, firstNetworkFlowViolation),
			expectedOutput: true,
		},
		{
			desc:           "Many new process; many new flow",
			old:            appendViolations(getFakeRuntimeAlert(twoDaysAgoProcess)),
			new:            appendViolations(getFakeRuntimeAlert(yesterdayProcess, nowProcess), firstNetworkFlowViolation, secondNetworkFlowViolation),
			expectedNew:    appendViolations(getFakeRuntimeAlert(twoDaysAgoProcess, yesterdayProcess, nowProcess), firstNetworkFlowViolation, secondNetworkFlowViolation),
			expectedOutput: true,
		},
	} {
		t.Run(c.desc, func(t *testing.T) {
			out := mergeRunTimeAlerts(c.old, c.new)
			assert.Equal(t, c.expectedOutput, out)
			if c.expectedNew != nil {
				protoassert.Equal(t, c.expectedNew, c.new)
			}
		})
	}
}

func TestFindAlert(t *testing.T) {
	resourceAlerts := []*storage.Alert{getResourceAlerts()[0], fixtures.GetResourceAlert()}

	resourceAlertWithAltPolicy := getResourceAlerts()[0].CloneVT()
	resourceAlertWithAltPolicy.Policy = getPolicies()[0].CloneVT()

	resourceAlertWithAltPolicyAndResource := getResourceAlerts()[1].CloneVT()
	resourceAlertWithAltPolicyAndResource.Policy = getPolicies()[0].CloneVT()

	for _, c := range []struct {
		desc     string
		toFind   *storage.Alert
		alerts   []*storage.Alert
		expected *storage.Alert
	}{
		// ------ Deployment alerts
		{
			desc:     "Same policy, same deploy, Same state, Alert found",
			toFind:   getAlerts()[0],
			alerts:   getAlerts(),
			expected: getAlerts()[0],
		},
		{
			desc:     "Diff policy, Diff deploy, Same state, No alert found",
			toFind:   fixtures.GetAlert(),
			alerts:   getAlerts(),
			expected: nil,
		},
		// ------ Resource alerts
		{
			desc:     "Same policy, Same resource, Same state, Alert found",
			toFind:   getResourceAlerts()[0],
			alerts:   resourceAlerts,
			expected: getResourceAlerts()[0],
		},
		{
			desc:     "Diff policy, Same resource, Same state, No alert found",
			toFind:   resourceAlertWithAltPolicy,
			alerts:   resourceAlerts,
			expected: nil,
		},
		{
			desc:     "Diff policy, Diff resource, Same state, No alert found",
			toFind:   resourceAlertWithAltPolicyAndResource,
			alerts:   resourceAlerts,
			expected: nil,
		},
		{
			desc:     "Same policy, Diff resource (resource type), Same state, No alert found",
			toFind:   getResourceAlerts()[1],
			alerts:   resourceAlerts,
			expected: nil,
		},
		{
			desc:     "Same policy, Diff resource (resource name), Same state, No alert found",
			toFind:   getResourceAlerts()[2],
			alerts:   resourceAlerts,
			expected: nil,
		},
		{
			desc:     "Same policy, Diff resource (cluster), Same state, No alert found",
			toFind:   getResourceAlerts()[3],
			alerts:   resourceAlerts,
			expected: nil,
		},
		{
			desc:     "Same policy, Diff resource (namespace), Same state, No alert found",
			toFind:   getResourceAlerts()[4],
			alerts:   resourceAlerts,
			expected: nil,
		},
		// ------ Mixed case
		{
			desc:     "Deployment alert in a list of mixed alerts, Alert found",
			toFind:   getAlerts()[0],
			alerts:   append(getAlerts(), getResourceAlerts()...),
			expected: getAlerts()[0],
		},
		{
			desc:     "Resource alert in a list of mixed alerts, Alert found",
			toFind:   getResourceAlerts()[0],
			alerts:   append(getAlerts(), getResourceAlerts()...),
			expected: getResourceAlerts()[0],
		},
		{
			desc:     "Deployment alert in a list of resource alerts, No alert found",
			toFind:   getAlerts()[0],
			alerts:   getResourceAlerts(),
			expected: nil,
		},
		{
			desc:     "Resource alert in a list of deployment alerts, No alert found",
			toFind:   getResourceAlerts()[0],
			alerts:   getAlerts(),
			expected: nil,
		},
		{
			desc:     "Resource alert in a list of mixed alerts that share same policy, No alert found",
			toFind:   resourceAlertWithAltPolicy,
			alerts:   append(getAlerts(), resourceAlertWithAltPolicy),
			expected: resourceAlertWithAltPolicy,
		},
		// ------ Node alerts
		{
			desc:     "Same policy, same node, Same state, Alert found",
			toFind:   getNodeAlerts()[0],
			alerts:   getNodeAlerts(),
			expected: getNodeAlerts()[0],
		},
		{
			desc:     "Same policy, Diff node (node ID), Same state, No alert found",
			toFind:   getNodeAlerts()[1],
			alerts:   []*storage.Alert{getNodeAlerts()[0]},
			expected: nil,
		},
		{
			desc:     "Same policy, Diff node (node name), Same state, No alert found",
			toFind:   getNodeAlerts()[2],
			alerts:   []*storage.Alert{getNodeAlerts()[0]},
			expected: nil,
		},
		{
			desc:     "Same policy, Diff node (cluster), Same state, No alert found",
			toFind:   getNodeAlerts()[3],
			alerts:   []*storage.Alert{getNodeAlerts()[0]},
			expected: nil,
		},
		{
			desc:     "Node alert in a list of resource alerts, No alert found",
			toFind:   getNodeAlerts()[0],
			alerts:   getResourceAlerts(),
			expected: nil,
		},
		{
			desc:     "Node alert in a list of deployment alerts, No alert found",
			toFind:   getNodeAlerts()[0],
			alerts:   getAlerts(),
			expected: nil,
		},
	} {
		t.Run(c.desc, func(t *testing.T) {
			found := findMatchingAlert(alertAdapter{c.toFind}, c.alerts)
			protoassert.Equal(t, c.expected, found)
		})
	}
}

//////////////////////////////////////
// TEST DATA
///////////////////////////////////////

// Policies are set up so that policy one is violated by deployment 1, 2 is violated by 2, etc.
func getAlerts() []*storage.Alert {
	return []*storage.Alert{
		{
			Id:     "alert1",
			Policy: getPolicies()[0],
			Entity: &storage.Alert_Deployment_{Deployment: getDeployments()[0]},
			Time:   protocompat.GetProtoTimestampFromSeconds(100),
		},
		{
			Id:     "alert2",
			Policy: getPolicies()[1],
			Entity: &storage.Alert_Deployment_{Deployment: getDeployments()[1]},
			Time:   protocompat.GetProtoTimestampFromSeconds(200),
		},
		{
			Id:     "alert3",
			Policy: getPolicies()[2],
			Entity: &storage.Alert_Deployment_{Deployment: getDeployments()[2]},
			Time:   protocompat.GetProtoTimestampFromSeconds(300),
		},
	}
}

// Policies are set up so that policy one is violated by deployment 1, 2 is violated by 2, etc.
func getDeployments() []*storage.Alert_Deployment {
	return []*storage.Alert_Deployment{
		{
			Id:   "deployment1",
			Name: "deployment1",
			Containers: []*storage.Alert_Deployment_Container{
				{
					Image: &storage.ContainerImage{
						Name: &storage.ImageName{
							Tag:    "latest1",
							Remote: "stackrox/health",
						},
					},
				},
			},
		},
		{
			Id:   "deployment2",
			Name: "deployment2",
			Containers: []*storage.Alert_Deployment_Container{
				{
					Image: &storage.ContainerImage{
						Name: &storage.ImageName{
							Tag:    "latest2",
							Remote: "stackrox/health",
						},
					},
				},
			},
		},
		{
			Id:   "deployment3",
			Name: "deployment3",
			Containers: []*storage.Alert_Deployment_Container{
				{
					Image: &storage.ContainerImage{
						Name: &storage.ImageName{
							Tag:    "latest3",
							Remote: "stackrox/health",
						},
					},
				},
			},
		},
	}
}

// Policies are set up so that policy one is violated by deployment 1, 2 is violated by 2, etc.
func getPolicies() []*storage.Policy {
	return []*storage.Policy{
		{
			Id:         "policy1",
			Name:       "latest1",
			Severity:   storage.Severity_LOW_SEVERITY,
			Categories: []string{"Image Assurance", "Privileges Capabilities"},
			PolicySections: []*storage.PolicySection{
				{
					SectionName: "section-1",
					PolicyGroups: []*storage.PolicyGroup{
						{
							FieldName: fieldnames.ImageTag,
							Values: []*storage.PolicyValue{
								{
									Value: "latest1",
								},
							},
						},
					},
				},
			},
			PolicyVersion: "1.1",
		},
		{
			Id:         "policy2",
			Name:       "latest2",
			Severity:   storage.Severity_LOW_SEVERITY,
			Categories: []string{"Image Assurance", "Privileges Capabilities"},
			PolicySections: []*storage.PolicySection{
				{
					SectionName: "section-1",
					PolicyGroups: []*storage.PolicyGroup{
						{
							FieldName: fieldnames.ImageTag,
							Values: []*storage.PolicyValue{
								{
									Value: "latest2",
								},
							},
						},
					},
				},
			},
		},
		{
			Id:         "policy3",
			Name:       "latest3",
			Severity:   storage.Severity_LOW_SEVERITY,
			Categories: []string{"Image Assurance", "Privileges Capabilities"},
			PolicySections: []*storage.PolicySection{
				{
					SectionName: "section-1",
					PolicyGroups: []*storage.PolicyGroup{
						{
							FieldName: fieldnames.ImageTag,
							Values: []*storage.PolicyValue{
								{
									Value: "latest3",
								},
							},
						},
					},
				},
			},
			PolicyVersion: "1.1",
		},
	}
}

// Each alert is for a different resource where each resource after the 0th one is different in one property:
// type, name, cluster & namespace in that order. Everything else is the same
func getResourceAlerts() []*storage.Alert {
	return []*storage.Alert{
		{
			Id:             "alert1",
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Resource_{Resource: getResources()[0]},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(100),
			Violations:     []*storage.Alert_Violation{{Message: "violation-alert-1", Type: storage.Alert_Violation_K8S_EVENT}},
		},
		{
			Id:             "alert2",
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Resource_{Resource: getResources()[1]},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(200),
			Violations:     []*storage.Alert_Violation{{Message: "violation-alert-2", Type: storage.Alert_Violation_K8S_EVENT}},
		},
		{
			Id:             "alert3",
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Resource_{Resource: getResources()[2]},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(300),
			Violations:     []*storage.Alert_Violation{{Message: "violation-alert-3", Type: storage.Alert_Violation_K8S_EVENT}},
		},
		{
			Id:             "alert4",
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Resource_{Resource: getResources()[3]},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(400),
			Violations:     []*storage.Alert_Violation{{Message: "violation-alert-4", Type: storage.Alert_Violation_K8S_EVENT}},
		},
		{
			Id:             "alert5",
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Resource_{Resource: getResources()[4]},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(500),
			Violations:     []*storage.Alert_Violation{{Message: "violation-alert-5", Type: storage.Alert_Violation_K8S_EVENT}},
		},
	}
}

// Each resource after the 0th one is different in one property: type, name, cluster & namespace in that order
func getResources() []*storage.Alert_Resource {
	return []*storage.Alert_Resource{
		{
			ResourceType: storage.Alert_Resource_SECRETS,
			Name:         "rez-name",
			ClusterId:    "cluster-id",
			ClusterName:  "prod cluster",
			Namespace:    "stackrox",
			NamespaceId:  "namespace-id",
		},
		{
			ResourceType: storage.Alert_Resource_CONFIGMAPS,
			Name:         "rez-name",
			ClusterId:    "cluster-id",
			ClusterName:  "prod cluster",
			Namespace:    "stackrox",
			NamespaceId:  "namespace-id",
		},
		{
			ResourceType: storage.Alert_Resource_SECRETS,
			Name:         "rez-name-alt",
			ClusterId:    "cluster-id",
			ClusterName:  "prod cluster",
			Namespace:    "stackrox",
			NamespaceId:  "namespace-id",
		},
		{
			ResourceType: storage.Alert_Resource_SECRETS,
			Name:         "rez-name",
			ClusterId:    "cluster-id-alt",
			ClusterName:  "prod cluster-alt",
			Namespace:    "stackrox",
			NamespaceId:  "namespace-id",
		},
		{
			ResourceType: storage.Alert_Resource_SECRETS,
			Name:         "rez-name",
			ClusterId:    "cluster-id",
			ClusterName:  "prod cluster",
			Namespace:    "stackrox-alt",
			NamespaceId:  "namespace-id-alt",
		},
	}
}

// Each node after the 0th one is different in one property: id, name, or cluster
func getNodes() []*storage.Alert_Node {
	return []*storage.Alert_Node{
		{
			Id:          "node-id",
			Name:        "node-name",
			ClusterId:   "cluster-id",
			ClusterName: "prod cluster",
		},
		{
			Id:          "node-id-alt",
			Name:        "node-name",
			ClusterId:   "cluster-id",
			ClusterName: "prod cluster",
		},
		{
			Id:          "node-id",
			Name:        "node-name-alt",
			ClusterId:   "cluster-id",
			ClusterName: "prod cluster",
		},
		{
			Id:          "node-id",
			Name:        "node-name",
			ClusterId:   "cluster-id-alt",
			ClusterName: "prod cluster-alt",
		},
	}
}

// Each alert is for a different node where each node after the 0th one is different in one property:
// id, name, or cluster
func getNodeAlerts() []*storage.Alert {
	nodes := getNodes()
	alerts := make([]*storage.Alert, 0, len(nodes))
	for i, node := range nodes {
		alerts = append(alerts, &storage.Alert{
			Id:             fmt.Sprintf("node-alert%d", i+1),
			Policy:         fixtures.GetAuditLogEventSourcePolicy(),
			Entity:         &storage.Alert_Node_{Node: node},
			LifecycleStage: storage.LifecycleStage_RUNTIME,
			Time:           protocompat.GetProtoTimestampFromSeconds(int64((i + 1) * 100)),
		})
	}
	return alerts
}
