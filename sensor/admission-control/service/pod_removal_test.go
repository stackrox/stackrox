package service

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stackrox/rox/generated/internalapi/central"
	"github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/generated/storage"
	policiesTesting "github.com/stackrox/rox/pkg/defaults/policies/testing"
	"github.com/stackrox/rox/sensor/admission-control/manager"
	managerTesting "github.com/stackrox/rox/sensor/admission-control/manager/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExecIntoRemovedPodEventPolicy serves the same exec review twice, once
// while the pod is in the store and once after Sensor has reported it removed.
// The first half pins down that the review does reach detection and is
// attributed to the deployment, so the second half cannot pass merely because
// the event never got that far.
func TestExecIntoRemovedPodEventPolicy(t *testing.T) {
	policy, err := policiesTesting.GetDefaultPolicy(t, ExecIntoPodPolicyName)
	require.NoError(t, err)

	mgr := managerTesting.NewTestManager(t, managerTesting.TestManagerOptions{Policy: policy})
	mgr.Start()
	defer mgr.Stop()

	const deploymentID = "f3237faf-8350-4c39-b045-ff4c493ddb71"
	managerTesting.ProcessDeploymentEvent(t, mgr, &storage.Deployment{
		Id:        deploymentID,
		Name:      "sensor",
		Type:      "Deployment",
		Namespace: "stackrox",
	})

	pod := &storage.Pod{
		Id:           "64a1d6ee-2425-5f19-990e-a2d8b18c1e4c",
		Name:         "sensor-74f6965874-qckz6",
		DeploymentId: deploymentID,
		Namespace:    "stackrox",
	}
	managerTesting.ProcessPodEvent(t, mgr, pod)

	alerts := execReview(t, mgr)
	require.Len(t, alerts, 1)
	assert.Equal(t, "sensor", alerts[0].GetDeployment().GetName())

	mgr.ResourceUpdatesC() <- &sensor.AdmCtrlUpdateResourceRequest{
		Resource: &sensor.AdmCtrlUpdateResourceRequest_Pod{Pod: pod},
		Action:   central.ResourceAction_REMOVE_RESOURCE,
	}

	assert.Empty(t, execReview(t, mgr),
		"exec into a pod Sensor already reported as removed was attributed to its old deployment")
}

// execReview waits for the manager to catch up on the resource events queued so
// far, posts the exec admission review to the /events handler, and returns the
// alerts the manager forwards to Sensor, if any.
func execReview(t *testing.T, mgr manager.Manager) []*storage.Alert {
	syncCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, mgr.Sync(syncCtx))

	body, err := os.ReadFile("testdata/review_requests/pod_exec_event_review.json")
	require.NoError(t, err)

	s := service{mgr: mgr}
	req := httptest.NewRequest(http.MethodPost, "https://some-admission-url.stackrox:443", bytes.NewBuffer(body))
	resp := httptest.NewRecorder()
	s.handleK8sEvents(resp, req)

	require.Equal(t, http.StatusOK, resp.Code)
	assert.True(t, readV1AdmissionReview(t, resp.Result()).Response.Allowed)

	select {
	case alerts := <-mgr.Alerts():
		return alerts
	case <-time.After(2 * time.Second):
		return nil
	}
}
