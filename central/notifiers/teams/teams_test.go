package teams

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/fixtures"
	"github.com/stackrox/rox/pkg/notifiers"
	notifierMocks "github.com/stackrox/rox/pkg/notifiers/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const testWebhookEnv = "TEAMS_WEBHOOK"

func TestTeamsWorkflowsPayload(t *testing.T) {
	alert := &storage.Alert{
		Id: "alert-id",
		Policy: &storage.Policy{
			Name:        "Example policy",
			Severity:    storage.Severity_HIGH_SEVERITY,
			Description: "Policy description",
		},
		Violations: []*storage.Alert_Violation{{Message: "Example violation"}},
		Entity: &storage.Alert_Deployment_{Deployment: &storage.Alert_Deployment{
			Name: "example-deployment", ClusterName: "example-cluster",
		}},
	}
	const yaml = "kind: NetworkPolicy\nmetadata:\n  name: example\n"
	tests := map[string]struct {
		send func(context.Context, *teams) error
		path string
		want []string
	}{
		"test notification": {
			send: func(ctx context.Context, notifier *teams) error {
				if err := notifier.Test(ctx); err != nil {
					return err
				}
				return nil
			},
			path: "/default",
			want: []string{`"type":"TextBlock"`, "This is a test message"},
		},
		"policy alert": {
			send: func(ctx context.Context, notifier *teams) error {
				return notifier.AlertNotify(ctx, alert)
			},
			path: "/annotation",
			want: []string{
				"Deployment example-deployment (in cluster example-cluster) violates 'Example policy' Policy",
				"Alert Details", "Policy Details", "Violation Details", "Deployment Details",
				`"color":"Warning"`,
				`"type":"FactSet"`, `"title":"Severity","value":"High"`,
				"https://central.example/main/violations/alert-id", "Policy description", "Example violation",
			},
		},
		"network policy YAML": {
			send: func(ctx context.Context, notifier *teams) error {
				return notifier.NetworkPolicyYAMLNotify(ctx, yaml, "test-cluster")
			},
			path: "/default",
			want: []string{`"fontType":"monospace"`, `"text":"kind: NetworkPolicy\nmetadata:\n  name: example\n"`, "test-cluster"},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			requests := make(chan []byte, 1)
			webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, test.path, r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				payload, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				select {
				case requests <- payload:
				default:
					t.Error("Unexpected duplicate webhook request")
				}
				w.WriteHeader(http.StatusAccepted)
			}))
			t.Cleanup(webhook.Close)
			metadataGetter := notifierMocks.NewMockMetadataGetter(gomock.NewController(t))
			if test.path == "/annotation" {
				metadataGetter.EXPECT().GetAnnotationValue(gomock.Any(), alert, "teams", webhook.URL+"/default").Return(webhook.URL + "/annotation")
			}
			notifier, err := NewTeams(&storage.Notifier{
				UiEndpoint: "https://central.example", LabelKey: "teams", LabelDefault: webhook.URL + "/default",
			}, metadataGetter)
			require.NoError(t, err)
			require.NoError(t, test.send(t.Context(), notifier))

			var payload []byte
			select {
			case payload = <-requests:
			default:
				t.Fatal("Expected a webhook request")
			}
			var message struct {
				Type        string `json:"type"`
				Attachments []struct {
					ContentType string          `json:"contentType"`
					ContentURL  json.RawMessage `json:"contentUrl"`
					Content     struct {
						Schema  string          `json:"$schema"`
						Type    string          `json:"type"`
						Version string          `json:"version"`
						Body    json.RawMessage `json:"body"`
					} `json:"content"`
				} `json:"attachments"`
			}
			require.NoError(t, json.Unmarshal(payload, &message))
			assert.Equal(t, "message", message.Type)
			require.Len(t, message.Attachments, 1)
			attachment := message.Attachments[0]
			assert.Equal(t, "application/vnd.microsoft.card.adaptive", attachment.ContentType)
			assert.Equal(t, "null", string(attachment.ContentURL))
			assert.Equal(t, "http://adaptivecards.io/schemas/adaptive-card.json", attachment.Content.Schema)
			assert.Equal(t, "AdaptiveCard", attachment.Content.Type)
			assert.Equal(t, "1.4", attachment.Content.Version)
			for _, want := range test.want {
				assert.Contains(t, string(attachment.Content.Body), want)
			}
		})
	}
}

func TestAdaptiveCardColorForSeverity(t *testing.T) {
	tests := map[string]struct {
		severity storage.Severity
		color    string
	}{
		"unset":    {severity: storage.Severity_UNSET_SEVERITY, color: adaptiveCardColorDefault},
		"low":      {severity: storage.Severity_LOW_SEVERITY, color: adaptiveCardColorDefault},
		"medium":   {severity: storage.Severity_MEDIUM_SEVERITY, color: adaptiveCardColorAccent},
		"high":     {severity: storage.Severity_HIGH_SEVERITY, color: adaptiveCardColorWarning},
		"critical": {severity: storage.Severity_CRITICAL_SEVERITY, color: adaptiveCardColorAttention},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.color, adaptiveCardColorForSeverity(test.severity))
		})
	}
}

func skip(t *testing.T) string {
	webhook := os.Getenv(testWebhookEnv)
	if webhook == "" {
		t.Skipf("Skipping teams integration test because %v is not defined", testWebhookEnv)
	}
	return webhook
}

func getTeamsWithMock(t *testing.T, notifier *storage.Notifier) (*teams, *gomock.Controller) {
	mockCtrl := gomock.NewController(t)
	metadataGetter := notifierMocks.NewMockMetadataGetter(mockCtrl)
	metadataGetter.EXPECT().GetAnnotationValue(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("").AnyTimes()

	s, err := NewTeams(notifier, metadataGetter)
	assert.NoError(t, err)

	return s, mockCtrl
}

func TestTeamsAlertNotify(t *testing.T) {
	webhook := skip(t)
	s, mockCtrl := getTeamsWithMock(t, &storage.Notifier{
		UiEndpoint:   "http://google.com",
		LabelDefault: webhook,
	})
	defer mockCtrl.Finish()

	assert.NoError(t, s.AlertNotify(context.Background(), fixtures.GetAlert()))
}

func TestTeamsRandomAlertNotify(t *testing.T) {
	webhook := skip(t)
	s, mockCtrl := getTeamsWithMock(t, &storage.Notifier{
		UiEndpoint:   "http://google.com",
		LabelDefault: webhook,
	})
	defer mockCtrl.Finish()

	alert := fixtures.GetAlert()
	alert.Policy.Rationale = ""
	alert.Policy.Remediation = ""
	assert.NoError(t, s.AlertNotify(context.Background(), alert))

	alert.Policy = &storage.Policy{}
	assert.NoError(t, s.AlertNotify(context.Background(), alert))

	alert.Id = ""
	alert.Violations = []*storage.Alert_Violation{}
	alert.GetDeployment().ClusterId = ""
	alert.GetDeployment().ClusterName = ""
	assert.NoError(t, s.AlertNotify(context.Background(), alert))

	alert.Entity = &storage.Alert_Deployment_{
		Deployment: &storage.Alert_Deployment{},
	}
	assert.NoError(t, s.AlertNotify(context.Background(), alert))

	alert = &storage.Alert{}
	assert.NoError(t, s.AlertNotify(context.Background(), alert))
}

func TestTeamsNetworkPolicyYAMLNotify(t *testing.T) {
	webhook := skip(t)
	s, mockCtrl := getTeamsWithMock(t, &storage.Notifier{
		UiEndpoint:   "http://google.com",
		LabelDefault: webhook,
	})
	defer mockCtrl.Finish()

	assert.NoError(t, s.NetworkPolicyYAMLNotify(context.Background(), fixtures.GetYAML(), "test-cluster"))
}

func TestTeamsTest(t *testing.T) {
	webhook := skip(t)
	s, mockCtrl := getTeamsWithMock(t, &storage.Notifier{
		UiEndpoint:   "http://google.com",
		LabelDefault: webhook,
	})
	defer mockCtrl.Finish()

	assert.NoError(t, s.Test(context.Background()))
}

func TestPolicySeverityEnumConverter(t *testing.T) {
	for k := range storage.Severity_value {
		actual, err := notifiers.GetNotifiersCompatiblePolicySeverity(k)
		assert.Nil(t, err)
		prefix, _, _ := strings.Cut(k, "_")
		expected := strings.Title(strings.ToLower(prefix))
		assert.Equal(t, actual, expected)
	}
}
