package quay

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/registries/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	robotAccount := &storage.QuayConfig_RobotAccount{
		Username: "robotUser",
		Password: "robotPassword",
	}
	registryOnly := []storage.ImageIntegrationCategory{storage.ImageIntegrationCategory_REGISTRY}
	scannerOnly := []storage.ImageIntegrationCategory{storage.ImageIntegrationCategory_SCANNER}
	bothIntegrations := []storage.ImageIntegrationCategory{storage.ImageIntegrationCategory_REGISTRY, storage.ImageIntegrationCategory_SCANNER}

	cases := []struct {
		name         string
		categories   []storage.ImageIntegrationCategory
		shouldError  bool
		endpoint     string
		oauthToken   string
		robotAccount *storage.QuayConfig_RobotAccount
	}{
		// Test missing endpoint
		{name: "Error if no endpoint for registry", categories: registryOnly, shouldError: true},
		{name: "Error if no endpoint for scanner", categories: scannerOnly, shouldError: true},
		{name: "Error if no endpoint for registry & scanner both", categories: bothIntegrations, shouldError: true},

		// Test just registry integration
		{name: "Can skip token and robot creds for registry", categories: registryOnly, shouldError: false, endpoint: "https://quay.io"},
		{name: "Can use just token for registry", categories: registryOnly, shouldError: false, endpoint: "https://quay.io", oauthToken: "abcd$1234"},
		{name: "Can use just robot creds for registry", categories: registryOnly, shouldError: false, endpoint: "https://quay.io", robotAccount: robotAccount},
		{name: "Error using both token and robot for registry", categories: registryOnly, shouldError: true, endpoint: "https://quay.io", oauthToken: "abcd$1234", robotAccount: robotAccount},

		// Test just scanner integration
		{name: "Can skip token and robot creds for scanner", categories: scannerOnly, shouldError: false, endpoint: "https://quay.io"},
		{name: "Can use just token for scanner", categories: scannerOnly, shouldError: false, endpoint: "https://quay.io", oauthToken: "abcd$1234"},
		{name: "Error using just robot creds for scanner", categories: scannerOnly, shouldError: true, endpoint: "https://quay.io", robotAccount: robotAccount},
		{name: "Error using both token and robot for scanner", categories: scannerOnly, shouldError: true, endpoint: "https://quay.io", oauthToken: "abcd$1234", robotAccount: robotAccount},

		// Test integrating both
		{name: "Can skip token and robot creds for both registry & scanner", categories: bothIntegrations, shouldError: false, endpoint: "https://quay.io"},
		{name: "Can use just token for both registry & scanner", categories: bothIntegrations, shouldError: false, endpoint: "https://quay.io", oauthToken: "abcd$1234"},
		{name: "Error using just robot creds for both registry & scanner", categories: bothIntegrations, shouldError: true, endpoint: "https://quay.io", robotAccount: robotAccount},
		{name: "Can use both token and robot for both registry & scanner", categories: bothIntegrations, shouldError: false, endpoint: "https://quay.io", oauthToken: "abcd$1234", robotAccount: robotAccount},

		// Test incomplete robot account creds
		{name: "Error if missing username for robot account", categories: registryOnly, shouldError: true, endpoint: "https://quay.io", robotAccount: &storage.QuayConfig_RobotAccount{Password: "password"}},
		{name: "Error if missing password for robot account", categories: registryOnly, shouldError: true, endpoint: "https://quay.io", robotAccount: &storage.QuayConfig_RobotAccount{Username: "password"}},
		{name: "Error if missing username & password for robot account", categories: registryOnly, shouldError: true, endpoint: "https://quay.io", robotAccount: &storage.QuayConfig_RobotAccount{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			quayConfig := &storage.QuayConfig{
				Endpoint:                 c.endpoint,
				OauthToken:               c.oauthToken,
				RegistryRobotCredentials: c.robotAccount,
			}
			if c.shouldError {
				assert.Error(t, validate(quayConfig, c.categories))
			} else {
				assert.NoError(t, validate(quayConfig, c.categories))
			}
		})
	}
}

func TestTestWithRobotCredentialsHonorsInsecure(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/discovery" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	for _, insecure := range []bool{true, false} {
		t.Run(fmt.Sprintf("insecure=%t", insecure), func(t *testing.T) {
			integration := &storage.ImageIntegration{
				Name:       "quay-self-signed",
				Type:       types.QuayType,
				Categories: []storage.ImageIntegrationCategory{storage.ImageIntegrationCategory_REGISTRY},
			}
			cfg := &storage.QuayConfig{
				Endpoint: server.URL,
				Insecure: insecure,
				RegistryRobotCredentials: &storage.QuayConfig_RobotAccount{
					Username: "org+robot",
					Password: "robot-password",
				},
			}
			reg, err := NewRegistryFromConfig(cfg, integration, true, nil)
			require.NoError(t, err)

			err = reg.Test()
			if insecure {
				assert.NoError(t, err)
			} else {
				// The test server uses a self-signed certificate, so without
				// insecure the TLS handshake has to fail.
				assert.Error(t, err)
			}
		})
	}
}
