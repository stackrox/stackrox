package flags

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEndpointAndPlaintextSetting(t *testing.T) {
	endpointChanged = new(false)
	plaintextSet = new(false)
	configEndpoint = ""
	t.Cleanup(func() { configEndpoint = "" })

	testCases := []struct {
		givenEndpoint    string
		expectedEndpoint string
		usePlaintext     bool
		err              string
	}{
		{
			givenEndpoint:    "localhost:8443",
			expectedEndpoint: "localhost:8443",
		},
		{
			givenEndpoint:    "https://localhost",
			expectedEndpoint: "localhost:443",
		},
		{
			givenEndpoint:    "https://example.com:443",
			expectedEndpoint: "example.com:443",
		},
		{
			givenEndpoint:    "http://example.com:80",
			expectedEndpoint: "example.com:80",
			usePlaintext:     true,
		},
		{
			givenEndpoint:    "https://example.com",
			expectedEndpoint: "example.com:443",
		},
		{
			givenEndpoint:    "http://example.com",
			expectedEndpoint: "example.com:80",
			usePlaintext:     true,
		},
		{
			givenEndpoint:    "http://128.66.0.1",
			expectedEndpoint: "128.66.0.1:80",
			usePlaintext:     true,
		},
		{
			givenEndpoint: "128.66.0.1",
			err:           "invalid arguments: address 128.66.0.1: missing port in address",
		},
		{
			givenEndpoint: "example.com",
			err:           "invalid arguments: address example.com: missing port in address",
		},
		{
			givenEndpoint: "example.com:80:80",
			err:           "invalid arguments: address example.com:80:80: too many colons in address",
		},
		{
			givenEndpoint: "https://host:port",
			err:           `invalid arguments: parse "https://host:port": invalid port ":port" after host`,
		},
		{
			// SplitHostPort does not verify if port is numeric (but url.Parse does).
			givenEndpoint:    "host:port",
			expectedEndpoint: "host:port",
		},
		{
			givenEndpoint:    "https://[2001:db8::1]",
			expectedEndpoint: "[2001:db8::1]:443",
		},
		{
			givenEndpoint:    "https://[::1]:8443",
			expectedEndpoint: "[::1]:8443",
		},
		{
			givenEndpoint:    "http://[::1]",
			expectedEndpoint: "[::1]:80",
			usePlaintext:     true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.givenEndpoint, func(t *testing.T) {
			t.Setenv(env.EndpointEnv.EnvVar(), tc.givenEndpoint)
			host, usePlaintext, err := EndpointAndPlaintextSetting()
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				assert.EqualError(t, err, tc.err)
			}
			assert.Equal(t, tc.expectedEndpoint, host)
			assert.Equal(t, tc.usePlaintext, usePlaintext)
		})
	}
}

func TestEndpointWasExplicitlyProvided(t *testing.T) {
	testCases := []struct {
		name                string
		endpointFlag        bool
		envVarValue         string
		kubeContextFlag     bool
		kubeContextEnvValue string
		expectedExplicit    bool
	}{
		{
			name:             "default endpoint - not explicit",
			endpointFlag:     false,
			envVarValue:      "",
			kubeContextFlag:  false,
			expectedExplicit: false,
		},
		{
			name:             "endpoint flag set - explicit",
			endpointFlag:     true,
			envVarValue:      "",
			kubeContextFlag:  false,
			expectedExplicit: true,
		},
		{
			name:             "env var set - explicit",
			endpointFlag:     false,
			envVarValue:      "central.example.com:443",
			kubeContextFlag:  false,
			expectedExplicit: true,
		},
		{
			name:             "kube context flag enabled - explicit",
			endpointFlag:     false,
			envVarValue:      "",
			kubeContextFlag:  true,
			expectedExplicit: true,
		},
		{
			name:                "kube context env var enabled - explicit",
			endpointFlag:        false,
			envVarValue:         "",
			kubeContextFlag:     false,
			kubeContextEnvValue: "true",
			expectedExplicit:    true,
		},
		{
			name:             "endpoint flag and env var both set - explicit",
			endpointFlag:     true,
			envVarValue:      "central.example.com:443",
			kubeContextFlag:  false,
			expectedExplicit: true,
		},
		{
			name:             "all three set - explicit",
			endpointFlag:     true,
			envVarValue:      "central.example.com:443",
			kubeContextFlag:  true,
			expectedExplicit: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Reset state
			endpointChanged = new(tc.endpointFlag)
			useKubeContext = tc.kubeContextFlag
			configEndpoint = ""

			// Clear and optionally set environment variables
			t.Setenv(env.EndpointEnv.EnvVar(), tc.envVarValue)
			if tc.kubeContextEnvValue != "" {
				t.Setenv(env.UseCurrentKubeContext.EnvVar(), tc.kubeContextEnvValue)
			} else {
				t.Setenv(env.UseCurrentKubeContext.EnvVar(), "")
			}

			result := EndpointWasExplicitlyProvided()
			assert.Equal(t, tc.expectedExplicit, result,
				"EndpointWasExplicitlyProvided() returned %v, expected %v", result, tc.expectedExplicit)
		})
	}
}

func TestConfigPrecedenceInGetters(t *testing.T) {
	newCmd := func() *cobra.Command {
		cmd := &cobra.Command{}
		AddConnectionFlags(cmd)
		AddAPITokenFile(cmd)
		configEndpoint = ""
		configCAFile = ""
		configTokenFile = ""
		contextSelected = false
		return cmd
	}
	t.Cleanup(func() {
		configEndpoint = ""
		configCAFile = ""
		configTokenFile = ""
		contextSelected = false
	})

	t.Run("endpoint: explicit flag beats config and environment", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.PersistentFlags().Set("endpoint", "flag.example.com:8443"))
		SetEndpoint("config.example.com:8443")
		t.Setenv(env.EndpointEnv.EnvVar(), "env.example.com:8443")

		host, _, err := EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "flag.example.com:8443", host)
	})

	t.Run("endpoint: config beats environment", func(t *testing.T) {
		newCmd()
		SetEndpoint("config.example.com:8443")
		t.Setenv(env.EndpointEnv.EnvVar(), "env.example.com:8443")

		host, _, err := EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "config.example.com:8443", host)
		assert.True(t, EndpointWasExplicitlyProvided())
	})

	t.Run("endpoint: environment fallback when config absent", func(t *testing.T) {
		newCmd()
		t.Setenv(env.EndpointEnv.EnvVar(), "env.example.com:8443")

		host, _, err := EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "env.example.com:8443", host)
	})

	t.Run("ca file: flag, then config, then environment", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.PersistentFlags().Set("ca", "flag-ca.pem"))
		SetCAFile("config-ca.pem")
		t.Setenv(env.CACertFileEnv.EnvVar(), "env-ca.pem")
		assert.Equal(t, "flag-ca.pem", CAFile())

		newCmd()
		SetCAFile("config-ca.pem")
		t.Setenv(env.CACertFileEnv.EnvVar(), "env-ca.pem")
		assert.Equal(t, "config-ca.pem", CAFile())

		newCmd()
		t.Setenv(env.CACertFileEnv.EnvVar(), "env-ca.pem")
		assert.Equal(t, "env-ca.pem", CAFile())
	})

	t.Run("token file: flag, then config, then environment", func(t *testing.T) {
		cmd := newCmd()
		require.NoError(t, cmd.PersistentFlags().Set("token-file", "flag-token"))
		SetAPITokenFile("config-token")
		t.Setenv(env.TokenFileEnv.EnvVar(), "env-token")
		assert.Equal(t, "flag-token", APITokenFile())
		assert.False(t, APITokenFileFromConfig())

		newCmd()
		SetAPITokenFile("config-token")
		t.Setenv(env.TokenFileEnv.EnvVar(), "env-token")
		assert.Equal(t, "config-token", APITokenFile())
		assert.True(t, APITokenFileFromConfig())
		assert.False(t, APITokenFileChanged())

		newCmd()
		t.Setenv(env.TokenFileEnv.EnvVar(), "env-token")
		assert.Equal(t, "env-token", APITokenFile())
		assert.False(t, APITokenFileFromConfig())
	})

	t.Run("token file: explicit context suppresses ambient ROX_API_TOKEN_FILE", func(t *testing.T) {
		cmd := newCmd()
		SetContextSelected(true)
		t.Setenv(env.TokenFileEnv.EnvVar(), "env-token")
		assert.Equal(t, "", APITokenFile())

		SetAPITokenFile("store-token")
		assert.Equal(t, "store-token", APITokenFile())
		assert.True(t, APITokenFileFromConfig())

		require.NoError(t, cmd.PersistentFlags().Set("token-file", "flag-token"))
		assert.Equal(t, "flag-token", APITokenFile())
		assert.False(t, APITokenFileFromConfig())
	})
}
