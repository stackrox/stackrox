package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	deploymentMocks "github.com/stackrox/rox/central/deployment/datastore/mocks"
	olsClient "github.com/stackrox/rox/central/lightspeed/client"
	processViews "github.com/stackrox/rox/central/processindicator/views"
	riskMocks "github.com/stackrox/rox/central/risk/datastore/mocks"
	deployment "github.com/stackrox/rox/central/risk/multipliers/deployment"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/expiringcache"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type mockOLSClient struct {
	response *olsClient.QueryResponse
	err      error
	captured *olsClient.QueryRequest
	calls    atomic.Int32
}

func (m *mockOLSClient) Query(_ context.Context, req *olsClient.QueryRequest) (*olsClient.QueryResponse, error) {
	m.calls.Add(1)
	m.captured = req
	return m.response, m.err
}

func (m *mockOLSClient) TestConnectivity() error {
	return m.err
}

func newAISummaryCache() expiringcache.Cache[string, string] {
	return expiringcache.NewExpiringCache[string, string](aiSummaryCacheTTL)
}

func TestGetDeploymentRiskAISummary_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:                            "dep-1",
		Name:                          "nginx-frontend",
		Namespace:                     "production",
		ClusterName:                   "cluster-east",
		Type:                          "Deployment",
		Created:                       timestamppb.Now(),
		ServiceAccount:                "default",
		ServiceAccountPermissionLevel: storage.PermissionLevel_CLUSTER_ADMIN,
		AutomountServiceAccountToken:  true,
		HostNetwork:                   false,
		Containers: []*storage.Container{
			{
				Name: "nginx",
				Image: &storage.ContainerImage{
					Name: &storage.ImageName{FullName: "docker.io/nginx:1.25"},
				},
				SecurityContext: &storage.SecurityContext{
					Privileged:               true,
					AllowPrivilegeEscalation: true,
				},
				Resources: &storage.Resources{
					CpuCoresRequest: 0.5,
					CpuCoresLimit:   1.0,
					MemoryMbRequest: 256,
					MemoryMbLimit:   512,
				},
				Config: &storage.ContainerConfig{
					Uid: 0,
					Env: []*storage.ContainerConfig_EnvironmentConfig{
						{Key: "SECRET_KEY", Value: "super-secret-123"},
						{Key: "DB_URL", Value: "postgres://db.internal:5432/mydb"}, // #nosec G101
					},
				},
				LivenessProbe:  &storage.LivenessProbe{Defined: true},
				ReadinessProbe: &storage.ReadinessProbe{Defined: false},
				Secrets: []*storage.EmbeddedSecret{
					{Name: "db-creds", Path: "/var/run/secrets/db"},
				},
			},
		},
	}

	risk := &storage.Risk{
		Id:    "risk-1",
		Score: 8.5,
		Subject: &storage.RiskSubject{
			Id:        "dep-1",
			Namespace: "production",
			ClusterId: "cluster-1",
			Type:      storage.RiskSubjectType_DEPLOYMENT,
		},
		Results: []*storage.Risk_Result{
			{
				Name:  "Service Configuration",
				Score: 3.5,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Service account is cluster-admin"},
					{Message: "Automount SA token enabled"},
				},
			},
			{
				Name:  "Image Vulnerabilities",
				Score: 2.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Image has 42 CVEs", Url: "https://example.com/cves"},
				},
			},
		},
	}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-1").Return(deployment, true, nil)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(risk, true, nil)

	olsMock := &mockOLSClient{
		response: &olsClient.QueryResponse{
			Response: "SUMMARY\nThis deployment runs as cluster-admin with a privileged container.",
		},
	}

	svc := &serviceImpl{
		datastore:        mockDS,
		risks:            mockRisks,
		lightspeedClient: olsMock,
		aiSummaryCache:   newAISummaryCache(),
	}

	resp, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "dep-1"})
	require.NoError(t, err)
	assert.Equal(t, "SUMMARY\nThis deployment runs as cluster-admin with a privileged container.", resp.GetSummary())

	// Verify prompt is in the query and context is in attachments.
	assert.Contains(t, olsMock.captured.Query, aiSummaryPrompt)
	require.Len(t, olsMock.captured.Attachments, 1)
	attachment := olsMock.captured.Attachments[0]
	assert.Equal(t, olsClient.AttachmentTypeConfiguration, attachment.AttachmentType)
	assert.Equal(t, olsClient.AttachmentContentTypeJSON, attachment.ContentType)
	assert.Contains(t, attachment.Content, "nginx-frontend")
}

func TestGetDeploymentRiskAISummary_SensitiveFieldsStripped(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-2",
		Name:        "mid-server",
		Namespace:   "operations",
		ClusterName: "cluster-west",
		Type:        "Deployment",
		Containers: []*storage.Container{
			{
				Name: "app",
				Image: &storage.ContainerImage{
					Id:   "sha256:abc123",
					IdV2: "img-v2-id",
					Name: &storage.ImageName{FullName: "registry.example.com/app:v2"},
				},
				Config: &storage.ContainerConfig{
					Uid: 1000,
					Env: []*storage.ContainerConfig_EnvironmentConfig{
						{Key: "SERVICENOW_URL", Value: "https://company.service-now.com"},
						{Key: "SN_USER", Value: "admin"},
						{Key: "SN_SECRET_REF", Value: "vault:secret/data/sn-key"},
					},
					Command:   []string{"/bin/app"},
					Args:      []string{"--port=8080"},
					Directory: "/app",
				},
				Secrets: []*storage.EmbeddedSecret{
					{Name: "sn-credentials", Path: "/var/run/secrets/servicenow"},
				},
				SecurityContext: &storage.SecurityContext{
					Privileged: false,
				},
			},
		},
	}

	risk := &storage.Risk{
		Id:    "risk-2",
		Score: 6.0,
		Subject: &storage.RiskSubject{
			Id:        "dep-2",
			Namespace: "operations",
		},
		Results: []*storage.Risk_Result{
			{
				Name:  "Image Freshness",
				Score: 2.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Image is 180 days old", Url: ""},
				},
			},
		},
	}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-2").Return(deployment, true, nil)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(risk, true, nil)

	olsMock := &mockOLSClient{
		response: &olsClient.QueryResponse{Response: "Low risk deployment."},
	}

	svc := &serviceImpl{
		datastore:        mockDS,
		risks:            mockRisks,
		lightspeedClient: olsMock,
		aiSummaryCache:   newAISummaryCache(),
	}

	_, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "dep-2"})
	require.NoError(t, err)

	require.Len(t, olsMock.captured.Attachments, 1)
	capturedContext := olsMock.captured.Attachments[0].Content

	// Sensitive env vars must NOT appear in context sent to LLM.
	assert.NotContains(t, capturedContext, "SERVICENOW_URL")
	assert.NotContains(t, capturedContext, "https://company.service-now.com")
	assert.NotContains(t, capturedContext, "SN_USER")
	assert.NotContains(t, capturedContext, "SN_SECRET_REF")
	assert.NotContains(t, capturedContext, "vault:secret/data/sn-key")

	// Secret mount paths must NOT appear.
	assert.NotContains(t, capturedContext, "/var/run/secrets/servicenow")
	assert.NotContains(t, capturedContext, "sn-credentials")

	// Internal IDs must NOT appear.
	assert.NotContains(t, capturedContext, "sha256:abc123")
	assert.NotContains(t, capturedContext, "img-v2-id")
	assert.NotContains(t, capturedContext, "dep-2")  // deployment ID
	assert.NotContains(t, capturedContext, "risk-2") // risk ID

	// Command, args, and directory must NOT appear.
	assert.NotContains(t, capturedContext, "/bin/app")
	assert.NotContains(t, capturedContext, "--port=8080")

	// Relevant fields MUST appear.
	assert.Contains(t, capturedContext, "mid-server")
	assert.Contains(t, capturedContext, "operations")
	assert.Contains(t, capturedContext, "cluster-west")
	assert.Contains(t, capturedContext, "registry.example.com/app:v2")
	assert.Contains(t, capturedContext, "Image is 180 days old")
}

func TestGetDeploymentRiskAISummary_DeploymentNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)

	mockDS.EXPECT().GetDeployment(gomock.Any(), "nonexistent").Return(nil, false, nil)

	svc := &serviceImpl{
		datastore: mockDS,
	}

	resp, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "nonexistent"})
	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

func TestGetDeploymentRiskAISummary_OLSError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-3",
		Name:        "test-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}
	risk := &storage.Risk{Score: 8.0}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-3").Return(deployment, true, nil)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(risk, true, nil)

	olsMock := &mockOLSClient{
		err: errors.New("Lightspeed API returned HTTP 503"),
	}

	svc := &serviceImpl{
		datastore:        mockDS,
		risks:            mockRisks,
		lightspeedClient: olsMock,
		aiSummaryCache:   newAISummaryCache(),
	}

	resp, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "dep-3"})
	assert.Nil(t, resp)
	require.Error(t, err)

	st, ok := status.FromError(err)
	require.True(t, ok, "expected a gRPC status error")
	assert.Equal(t, codes.Unavailable, st.Code())
	assert.Equal(t, "AI service unavailable", st.Message())
}

func TestGetDeploymentRiskAISummary_CacheHit(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-cache",
		Name:        "cached-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}
	risk := &storage.Risk{
		Score: 7.0,
		Results: []*storage.Risk_Result{
			{
				Name:  "Image Vulnerabilities",
				Score: 2.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Image has 10 CVEs"},
				},
			},
		},
	}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-cache").Return(deployment, true, nil).Times(2)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(risk, true, nil).Times(2)

	olsMock := &mockOLSClient{
		response: &olsClient.QueryResponse{Response: "Cached summary content."},
	}

	svc := &serviceImpl{
		datastore:        mockDS,
		risks:            mockRisks,
		lightspeedClient: olsMock,
		aiSummaryCache:   newAISummaryCache(),
	}

	req := &v1.ResourceByID{Id: "dep-cache"}
	resp1, err := svc.GetDeploymentRiskAISummary(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "Cached summary content.", resp1.GetSummary())
	assert.Equal(t, int32(1), olsMock.calls.Load())

	// Second request with identical risk data should serve from cache.
	resp2, err := svc.GetDeploymentRiskAISummary(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "Cached summary content.", resp2.GetSummary())
	assert.Equal(t, int32(1), olsMock.calls.Load(), "LLM should not be called again on cache hit")
}

func TestGetDeploymentRiskAISummary_CacheMissOnRiskChange(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-cache-change",
		Name:        "changing-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}
	riskV1 := &storage.Risk{
		Score: 6.0,
		Results: []*storage.Risk_Result{
			{
				Name:  "Image Vulnerabilities",
				Score: 1.5,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Image has 5 CVEs"},
				},
			},
		},
	}
	riskV2 := &storage.Risk{
		Score: 9.0,
		Results: []*storage.Risk_Result{
			{
				Name:  "Image Vulnerabilities",
				Score: 3.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Image has 50 CVEs"},
				},
			},
		},
	}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-cache-change").Return(deployment, true, nil).Times(2)
	gomock.InOrder(
		mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(riskV1, true, nil),
		mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(riskV2, true, nil),
	)

	olsMock := &mockOLSClient{
		response: &olsClient.QueryResponse{Response: "Updated summary after risk change."},
	}

	svc := &serviceImpl{
		datastore:        mockDS,
		risks:            mockRisks,
		lightspeedClient: olsMock,
		aiSummaryCache:   newAISummaryCache(),
	}

	req := &v1.ResourceByID{Id: "dep-cache-change"}
	_, err := svc.GetDeploymentRiskAISummary(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, int32(1), olsMock.calls.Load())

	// Changed risk data produces a different context hash → cache miss → new LLM call.
	_, err = svc.GetDeploymentRiskAISummary(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, int32(2), olsMock.calls.Load(), "LLM should be called again when risk data changes")
}

func TestAISummaryCacheKey(t *testing.T) {
	key1 := getAiSummaryCacheKey("dep-1", `{"risk":{"score":8}}`)
	key2 := getAiSummaryCacheKey("dep-1", `{"risk":{"score":8}}`)
	key3 := getAiSummaryCacheKey("dep-1", `{"risk":{"score":9}}`)
	key4 := getAiSummaryCacheKey("dep-2", `{"risk":{"score":8}}`)

	assert.Equal(t, key1, key2)
	assert.NotEqual(t, key1, key3)
	assert.NotEqual(t, key1, key4)
	assert.Contains(t, key1, "dep-1:")
}

func TestGetDeploymentRiskAISummary_NilRisk(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-4",
		Name:        "new-app",
		Namespace:   "staging",
		ClusterName: "staging-cluster",
		Type:        "Deployment",
	}

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-4").Return(deployment, true, nil)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(nil, false, nil)

	// OLS client should NOT be called for nil/low risk - no mock needed
	svc := &serviceImpl{
		datastore: mockDS,
		risks:     mockRisks,
	}

	resp, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "dep-4"})
	require.NoError(t, err)
	// Nil risk returns a specific message without calling OLS
	assert.Equal(t, "No risk data available for this deployment.", resp.GetSummary())
}

func TestGetDeploymentRiskAISummary_LowRiskScore(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDS := deploymentMocks.NewMockDataStore(ctrl)
	mockRisks := riskMocks.NewMockDataStore(ctrl)

	deployment := &storage.Deployment{
		Id:          "dep-5",
		Name:        "low-risk-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}

	risk := &storage.Risk{Score: 3.5} // Below threshold of 5.0

	mockDS.EXPECT().GetDeployment(gomock.Any(), "dep-5").Return(deployment, true, nil)
	mockRisks.EXPECT().GetRiskForDeployment(gomock.Any(), deployment).Return(risk, true, nil)

	// OLS client should NOT be called for low risk scores
	svc := &serviceImpl{
		datastore: mockDS,
		risks:     mockRisks,
	}

	resp, err := svc.GetDeploymentRiskAISummary(context.Background(), &v1.ResourceByID{Id: "dep-5"})
	require.NoError(t, err)
	assert.Equal(t, "Skipping AI summary since this is a low risk deployment with normalized risk score below 5.", resp.GetSummary())
}

func TestBuildSanitizedRiskContext_FieldSelection(t *testing.T) {
	deployment := &storage.Deployment{
		Id:                            "id-should-be-stripped",
		Hash:                          12345,
		Name:                          "my-deployment",
		Namespace:                     "my-namespace",
		NamespaceId:                   "ns-id-should-be-stripped",
		ClusterId:                     "cluster-id-should-be-stripped",
		ClusterName:                   "my-cluster",
		Type:                          "Deployment",
		Created:                       timestamppb.Now(),
		ServiceAccount:                "deployer-sa",
		ServiceAccountPermissionLevel: storage.PermissionLevel_ELEVATED_IN_NAMESPACE,
		AutomountServiceAccountToken:  true,
		HostNetwork:                   true,
		HostPid:                       false,
		HostIpc:                       false,
		StateTimestamp:                999999,
		ImagePullSecrets:              []string{"registry-secret"},
		Tolerations: []*storage.Toleration{
			{Key: "node-role.kubernetes.io/master"},
		},
		Ports: []*storage.PortConfig{
			{Name: "http", ContainerPort: 8080},
		},
		Labels:      map[string]string{"app": "web"},
		Annotations: map[string]string{"note": "test"},
		Containers: []*storage.Container{
			{
				Id:   "container-id-should-be-stripped",
				Name: "web",
				Image: &storage.ContainerImage{
					Id:             "sha256:deadbeef",
					IdV2:           "idv2-stripped",
					Name:           &storage.ImageName{FullName: "quay.io/app:latest"},
					NotPullable:    true,
					IsClusterLocal: true,
				},
				SecurityContext: &storage.SecurityContext{
					Privileged:               true,
					ReadOnlyRootFilesystem:   true,
					AllowPrivilegeEscalation: false,
					DropCapabilities:         []string{"ALL"},
					AddCapabilities:          []string{"NET_BIND_SERVICE"},
				},
				Resources: &storage.Resources{
					CpuCoresRequest: 0.25,
					CpuCoresLimit:   1.0,
					MemoryMbRequest: 128,
					MemoryMbLimit:   512,
				},
				Config: &storage.ContainerConfig{
					Uid: 0,
					Env: []*storage.ContainerConfig_EnvironmentConfig{
						{Key: "PASSWORD", Value: "secret123"},
					},
					Command:   []string{"/entrypoint.sh"},
					Directory: "/app",
				},
				LivenessProbe:  &storage.LivenessProbe{Defined: true},
				ReadinessProbe: &storage.ReadinessProbe{Defined: true},
				Secrets: []*storage.EmbeddedSecret{
					{Name: "tls-cert", Path: "/etc/tls/certs"},
				},
			},
		},
	}

	risk := &storage.Risk{
		Id:    "risk-id-stripped",
		Score: 7.2,
		Subject: &storage.RiskSubject{
			Id:        "dep-subject",
			Namespace: "my-namespace",
			ClusterId: "cluster-1",
		},
		Results: []*storage.Risk_Result{
			{
				Name:  "Policy Violations",
				Score: 4.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: "Privileged container detected", Url: "https://docs.example.com/priv"},
					{Message: "Running as root"},
				},
			},
		},
	}

	contextJSON, err := buildSanitizedRiskContext(deployment, risk)
	require.NoError(t, err)

	// Parse to verify structure.
	var parsed map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(contextJSON), &parsed))
	assert.Contains(t, string(parsed["deployment"]), "my-deployment")
	assert.Contains(t, string(parsed["risk"]), "Policy Violations")

	// Fields that MUST be present.
	assert.Contains(t, contextJSON, "my-deployment")
	assert.Contains(t, contextJSON, "my-namespace")
	assert.Contains(t, contextJSON, "my-cluster")
	assert.Contains(t, contextJSON, "Deployment")
	assert.Contains(t, contextJSON, "deployer-sa")
	assert.Contains(t, contextJSON, "ELEVATED_IN_NAMESPACE")
	assert.Contains(t, contextJSON, "quay.io/app:latest")
	assert.Contains(t, contextJSON, "Privileged container detected")
	assert.Contains(t, contextJSON, "Running as root")

	// Fields that MUST be stripped — IDs and metadata.
	assert.NotContains(t, contextJSON, "id-should-be-stripped")
	assert.NotContains(t, contextJSON, "ns-id-should-be-stripped")
	assert.NotContains(t, contextJSON, "cluster-id-should-be-stripped")
	assert.NotContains(t, contextJSON, "container-id-should-be-stripped")
	assert.NotContains(t, contextJSON, "sha256:deadbeef")
	assert.NotContains(t, contextJSON, "idv2-stripped")
	assert.NotContains(t, contextJSON, "risk-id-stripped")
	assert.NotContains(t, contextJSON, "dep-subject")
	assert.NotContains(t, contextJSON, "999999") // stateTimestamp

	// Fields stripped for security.
	assert.NotContains(t, contextJSON, "PASSWORD")
	assert.NotContains(t, contextJSON, "secret123")
	assert.NotContains(t, contextJSON, "/etc/tls/certs")
	assert.NotContains(t, contextJSON, "tls-cert")
	assert.NotContains(t, contextJSON, "/entrypoint.sh")

	// Wasteful fields stripped.
	assert.NotContains(t, contextJSON, "registry-secret")                // imagePullSecrets
	assert.NotContains(t, contextJSON, "node-role.kubernetes.io/master") // tolerations
	assert.NotContains(t, contextJSON, "https://docs.example.com/priv")  // factor URLs

	// notPullable and isClusterLocal should not be included.
	assert.NotContains(t, contextJSON, "notPullable")
	assert.NotContains(t, contextJSON, "isClusterLocal")
}

func TestBuildSanitizedRiskContext_ProcessArgsStripped(t *testing.T) {
	dep := &storage.Deployment{
		Id:          "dep-1",
		Name:        "test-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}

	// Use FormatProcess to generate realistic messages. This ensures the test
	// will catch any changes to FormatProcess that break our sanitization regex.
	processWithSensitiveArgs1 := &processViews.ProcessIndicatorRiskView{
		SignalName:    "/bin/bash",
		SignalArgs:    "-c export PASSWORD=secret123 && ./script.sh",
		ContainerName: "app",
	}
	processWithSensitiveArgs2 := &processViews.ProcessIndicatorRiskView{
		SignalName:    "/usr/bin/curl",
		SignalArgs:    "https://api.example.com?token=abc123&secret=xyz",
		ContainerName: "app",
	}
	processWithoutArgs := &processViews.ProcessIndicatorRiskView{
		SignalName:    "/bin/sh",
		SignalArgs:    "", // no args
		ContainerName: "sidecar",
	}

	risk := &storage.Risk{
		Id:    "risk-1",
		Score: 8.0,
		Results: []*storage.Risk_Result{
			{
				Name:  deployment.ProcessBaselineHeading,
				Score: 2.5,
				Factors: []*storage.Risk_Result_Factor{
					// Generated using FormatProcess to stay in sync with the actual format.
					{Message: deployment.FormatProcess(processWithSensitiveArgs1)},
					{Message: deployment.FormatProcess(processWithSensitiveArgs2)},
					{Message: deployment.FormatProcess(processWithoutArgs)},
				},
			},
			{
				// Other risk results should NOT have args stripped.
				Name:  "Policy Violations",
				Score: 1.5,
				Factors: []*storage.Risk_Result_Factor{
					{Message: `Some message with args "should not be stripped"`},
				},
			},
		},
	}

	contextJSON, err := buildSanitizedRiskContext(dep, risk)
	require.NoError(t, err)

	// Process names and container names SHOULD be present.
	assert.Contains(t, contextJSON, "/bin/bash")
	assert.Contains(t, contextJSON, "/usr/bin/curl")
	assert.Contains(t, contextJSON, "/bin/sh")
	assert.Contains(t, contextJSON, "container app")
	assert.Contains(t, contextJSON, "container sidecar")
	assert.Contains(t, contextJSON, deployment.ProcessBaselineHeading)

	// Process arguments MUST be redacted from process baseline results (may contain secrets).
	assert.NotContains(t, contextJSON, "PASSWORD=secret123")
	assert.NotContains(t, contextJSON, "token=abc123")
	assert.NotContains(t, contextJSON, "secret=xyz")
	assert.NotContains(t, contextJSON, "script.sh")

	// The ' with args "..."' pattern should be replaced with '<redacted args>'.
	// Note: JSON encoding escapes < and > as \u003c and \u003e.
	assert.NotContains(t, contextJSON, `with args "-c export`)
	assert.NotContains(t, contextJSON, `with args "https://api`)
	assert.Contains(t, contextJSON, `\u003credacted args\u003e`)

	// Message without args should remain intact (no <redacted args> added).
	// Use the exact format from FormatProcess.
	assert.Contains(t, contextJSON, `Detected execution of suspicious process \"/bin/sh\" in container sidecar`)

	// Other risk results should NOT have their messages modified.
	assert.Contains(t, contextJSON, `with args \"should not be stripped\"`)
}

func TestBuildSanitizedRiskContext_ProcessArgsWithEmbeddedQuotes(t *testing.T) {
	// Regression test: strconv.Quote escapes embedded quotes as \".
	// The regex must handle escaped quotes to avoid leaving sensitive data exposed.
	// Using FormatProcess ensures this test will catch format changes.
	dep := &storage.Deployment{
		Id:          "dep-1",
		Name:        "test-app",
		Namespace:   "default",
		ClusterName: "test-cluster",
		Type:        "Deployment",
	}

	// Args with embedded quotes - FormatProcess uses strconv.Quote which escapes them.
	processWithEmbeddedQuotes1 := &processViews.ProcessIndicatorRiskView{
		SignalName:    "/bin/bash",
		SignalArgs:    `-c echo "password=secret123"`,
		ContainerName: "app",
	}
	processWithEmbeddedQuotes2 := &processViews.ProcessIndicatorRiskView{
		SignalName:    "/bin/sh",
		SignalArgs:    `cmd with "nested" quotes and token=abc123`,
		ContainerName: "app",
	}

	risk := &storage.Risk{
		Id:    "risk-1",
		Score: 8.0,
		Results: []*storage.Risk_Result{
			{
				Name:  deployment.ProcessBaselineHeading,
				Score: 2.0,
				Factors: []*storage.Risk_Result_Factor{
					{Message: deployment.FormatProcess(processWithEmbeddedQuotes1)},
					{Message: deployment.FormatProcess(processWithEmbeddedQuotes2)},
				},
			},
		},
	}

	contextJSON, err := buildSanitizedRiskContext(dep, risk)
	require.NoError(t, err)

	// Process names SHOULD be present.
	assert.Contains(t, contextJSON, "/bin/bash")
	assert.Contains(t, contextJSON, "/bin/sh")

	// Sensitive data with embedded quotes MUST be fully redacted.
	assert.NotContains(t, contextJSON, "password=secret123")
	assert.NotContains(t, contextJSON, "token=abc123")
	assert.NotContains(t, contextJSON, "nested")

	// The entire args section should be replaced with <redacted args>.
	assert.Contains(t, contextJSON, `\u003credacted args\u003e`)

	// Ensure no partial args remain (the old regex would stop at the first escaped quote).
	assert.NotContains(t, contextJSON, `with args "-c echo`)
	assert.NotContains(t, contextJSON, `with args "cmd with`)
}
