package logging

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/administration/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/grpc/metadata"
)

func TestConvert(t *testing.T) {
	zc := &zapLogConverter{consoleEncoder: zapcore.NewConsoleEncoder(config.EncoderConfig)}

	cases := []struct {
		event  *events.AdministrationEvent
		msg    string
		level  string
		module string
		fields []interface{}
	}{
		{
			event: &events.AdministrationEvent{
				Domain:       "Image Scanning",
				Hint:         events.GetHint("Image Scanning", "Image", ""),
				Level:        storage.AdministrationEventLevel_ADMINISTRATION_EVENT_LEVEL_WARNING,
				Message:      `Warn: this is an events test {"image": "some-image", "another": true}`,
				ResourceType: "Image",
				ResourceName: "some-image",
				Type:         storage.AdministrationEventType_ADMINISTRATION_EVENT_TYPE_LOG_MESSAGE,
			},
			msg:    "Warn: this is an events test",
			level:  "warn",
			module: "reprocessor",
			fields: []interface{}{ImageName("some-image"), zap.Bool("another", true)},
		},
		{
			event: &events.AdministrationEvent{
				Domain:       "Integrations",
				Hint:         events.GetHint("Integrations", "Notifier", "awssh-cache-exhausted"),
				Level:        storage.AdministrationEventLevel_ADMINISTRATION_EVENT_LEVEL_ERROR,
				Message:      `Error: this is an events test {"notifier": "some-notifier", "something": "somewhere", "err_code": "awssh-cache-exhausted"}`,
				ResourceType: "Notifier",
				ResourceName: "some-notifier",
				Type:         storage.AdministrationEventType_ADMINISTRATION_EVENT_TYPE_LOG_MESSAGE,
			},
			msg:    "Error: this is an events test",
			level:  "error",
			module: "pkg/notifiers/awssh",
			fields: []interface{}{
				NotifierName("some-notifier"), String("something", "somewhere"),
				ErrCode("awssh-cache-exhausted"),
			},
		},
		{
			event: &events.AdministrationEvent{
				Domain:       "Authentication",
				Hint:         events.GetHint("Authentication", "API Token", ""),
				Level:        storage.AdministrationEventLevel_ADMINISTRATION_EVENT_LEVEL_ERROR,
				Message:      `Error: this is an events test {"api_token_id": "some-token-id", "api_token_name": "some-token-name"}`,
				ResourceType: "API Token",
				ResourceName: "some-token-name",
				ResourceID:   "some-token-id",
				Type:         storage.AdministrationEventType_ADMINISTRATION_EVENT_TYPE_LOG_MESSAGE,
			},
			msg:    "Error: this is an events test",
			level:  "error",
			module: "apitoken/expiration",
			fields: []interface{}{
				APITokenID("some-token-id"), APITokenName("some-token-name"),
			},
		},
		{
			msg:    "Error: something went wrong",
			level:  "error",
			module: "pkg/random/something",
			fields: []interface{}{
				String("response", "some api response"),
			},
		},
	}

	for i, tc := range cases {
		t.Run(fmt.Sprintf("convert event %d", i), func(t *testing.T) {
			event := zc.Convert(tc.msg, tc.level, tc.module, tc.fields...)
			assert.Equal(t, tc.event.GetDomain(), event.GetDomain())
			assert.Equal(t, tc.event.GetHint(), event.GetHint())
			assert.Equal(t, tc.event.GetLevel(), event.GetLevel())
			assert.Equal(t, tc.event.GetMessage(), event.GetMessage())
			assert.Equal(t, tc.event.GetResourceID(), event.GetResourceID())
			assert.Equal(t, tc.event.GetResourceName(), event.GetResourceName())
			assert.Equal(t, tc.event.GetResourceType(), event.GetResourceType())
			assert.Equal(t, tc.event.GetType(), event.GetType())
			if tc.event != nil {
				assert.NoError(t, event.Validate())
			}
		})
	}
}

func TestImageEventOmitsRequestID(t *testing.T) {
	zc := &zapLogConverter{consoleEncoder: zapcore.NewConsoleEncoder(config.EncoderConfig)}
	eventForRequest := func(requestID string) *events.AdministrationEvent {
		return zc.Convert("scan failed", "warn", "central/image/service",
			ImageName("image:v1"), String("request_id", requestID), Err(errors.New("unauthorized")))
	}

	first := eventForRequest("first-request")
	retry := eventForRequest("second-request")
	require.NoError(t, first.Validate())
	require.NoError(t, retry.Validate())
	assert.Equal(t, `scan failed {"image": "image:v1", "error": "unauthorized"}`, first.Message)
	assert.Equal(t, events.GenerateEventID(first), events.GenerateEventID(retry))
}

type testClusterNames map[string]string

func (names testClusterNames) GetClusterName(_ context.Context, id string) (string, bool, error) {
	name, found := names[id]
	return name, found, nil
}

func TestClusterEventResource(t *testing.T) {
	zc := &zapLogConverter{consoleEncoder: zapcore.NewConsoleEncoder(config.EncoderConfig)}
	event := zc.Convert("reprocessing failed", "error", "reprocessor", ClusterID("id"), ClusterName("production"))
	require.NotNil(t, event)
	assert.Equal(t, "Cluster", event.ResourceType)
	assert.Equal(t, "id", event.ResourceID)
	assert.Equal(t, "production", event.ResourceName)
	assert.Contains(t, event.Message, `"cluster_name": "production"`)
}

func TestImageEventClusterContext(t *testing.T) {
	zc := &zapLogConverter{consoleEncoder: zapcore.NewConsoleEncoder(config.EncoderConfig)}
	clusters := testClusterNames{"id": "production"}
	for name, tc := range map[string]struct {
		clusterID   string
		wantContext string
	}{
		"known cluster":   {"id", `, "cluster_id": "id", "cluster_name": "production"`},
		"unknown cluster": {"unknown", `, "cluster_id": "unknown"`},
		"no cluster":      {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(ClusterIDContextValue, tc.clusterID))
			event := zc.Convert("scan failed", "warn", "central/image/service",
				ImageID("sha"), ImageName("image"), FromContextWithClusterName(ctx, clusters))
			require.NotNil(t, event)
			assert.Equal(t, "Image", event.ResourceType)
			assert.Equal(t, "sha", event.ResourceID)
			assert.Equal(t, "image", event.ResourceName)
			assert.Equal(t, `scan failed {"image_id": "sha", "image": "image"`+tc.wantContext+`}`, event.Message)
		})
	}
}
