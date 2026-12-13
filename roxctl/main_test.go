package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/roxctl/common"
	"github.com/stackrox/rox/roxctl/common/flags"
	"github.com/stackrox/rox/roxctl/maincommand"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func executeCommand(root *cobra.Command, args ...string) (output string, err error) {
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs(args)

	err = root.Execute()
	return buf.String(), err
}

func mockRun(_ *cobra.Command, _ []string)        {}
func mockRunE(_ *cobra.Command, _ []string) error { return nil }

func TestCommandReconstruction(t *testing.T) {
	root := maincommand.Command()

	type testCase struct {
		args    []string
		command string
	}
	for _, c := range []testCase{
		{
			[]string{"central", "--insecure", "whoami", "-e", "test"},
			"central whoami",
		},
		{
			[]string{"declarative-config", "create", "auth-provider", "iap", "--audience", "test"},
			"declarative-config create auth-provider iap",
		},
		{
			[]string{"central", "--insecure=false", "whoami"},
			// endpoint is always 'changed' in the common/flags/endpoint.go.
			"central whoami",
		},
		{
			[]string{"central", "db", "restore", "positional_argument"},
			"central db restore",
		},
	} {
		var command string
		once := sync.Once{}
		common.PatchPersistentPreRunHooks(root, func(cmd *cobra.Command, _ []string) {
			once.Do(func() {
				command = getCommandPath(cmd)
			})
			// Do not actually run the command:
			cmd.Run = mockRun
			cmd.RunE = mockRunE
		})

		output, err := executeCommand(root, c.args...)
		assert.NoError(t, err)
		assert.Equal(t, "", output)
		assert.Equal(t, c.command, command)
	}
}

func setupConfigFlagCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{}
	flags.AddConfigFile(cmd)
	flags.AddConnectionFlags(cmd)
	flags.AddAPITokenFile(cmd)
	flags.AddPassword(cmd)
	flags.SetEndpoint("")
	flags.SetAPITokenFile("")
	flags.SetCAFile("")
	t.Cleanup(func() {
		flags.SetEndpoint("")
		flags.SetAPITokenFile("")
		flags.SetCAFile("")
		cleanup := &cobra.Command{}
		flags.AddConfigFile(cleanup)
		flags.AddConnectionFlags(cleanup)
		flags.AddAPITokenFile(cleanup)
		flags.AddPassword(cleanup)
	})
	return cmd
}

func TestApplyConfigFileSettings(t *testing.T) {
	validConfig := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n    token-file: \"a-token\"\n    ca-cert-file: \"a-ca.pem\"\n  b:\n    endpoint: \"b.example.com:8443\"\n    token-file: \"b-token\"\n"

	tests := map[string]struct {
		configContent    *string
		useMissingFile   bool
		setConfigFile    bool
		configContext    string
		tokenFileFlag    string
		passwordFlag     string
		expectError      string
		expectedEndpoint string
	}{
		"missing config file": {
			useMissingFile: true,
			setConfigFile:  true,
			expectError:    "could not parse config file",
		},
		"unknown context": {
			configContent: &validConfig,
			setConfigFile: true,
			configContext: "nope",
			expectError:   `context "nope" not found`,
		},
		"no context selected": {
			configContent: func() *string {
				s := "contexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n"
				return &s
			}(),
			setConfigFile: true,
			expectError:   "no context selected",
		},
		"context without config file": {
			configContext: "a",
			expectError:   "but no config file was specified",
		},
		"no config selection": {},
		"current context beats environment": {
			configContent:    &validConfig,
			setConfigFile:    true,
			expectedEndpoint: "a.example.com:8443",
		},
		"explicit context overrides current": {
			configContent:    &validConfig,
			setConfigFile:    true,
			configContext:    "b",
			expectedEndpoint: "b.example.com:8443",
		},
		"context without token file": {
			configContent: func() *string {
				s := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n"
				return &s
			}(),
			setConfigFile: true,
			expectError:   "does not specify a token file",
		},
		"context without token file but explicit token file flag": {
			configContent: func() *string {
				s := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n"
				return &s
			}(),
			setConfigFile:    true,
			tokenFileFlag:    "explicit-token",
			expectedEndpoint: "a.example.com:8443",
		},
		"context without token file but explicit password flag": {
			configContent: func() *string {
				s := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n"
				return &s
			}(),
			setConfigFile:    true,
			passwordFlag:     "secret",
			expectedEndpoint: "a.example.com:8443",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cmd := setupConfigFlagCmd(t)
			t.Setenv(env.ConfigFileEnv.EnvVar(), "")
			t.Setenv(env.ConfigContextEnv.EnvVar(), "")
			t.Setenv(env.EndpointEnv.EnvVar(), "env.example.com:8443")
			t.Setenv(env.TokenFileEnv.EnvVar(), "env-token-file")
			t.Setenv(env.CACertFileEnv.EnvVar(), "env-ca.pem")

			if test.setConfigFile {
				path := filepath.Join(t.TempDir(), "missing.yaml")
				if test.configContent != nil {
					path = filepath.Join(t.TempDir(), "contexts.yaml")
					require.NoError(t, os.WriteFile(path, []byte(*test.configContent), 0600))
				}
				require.NoError(t, cmd.PersistentFlags().Set("config-file", path))
			}
			if test.configContext != "" {
				require.NoError(t, cmd.PersistentFlags().Set("config-context", test.configContext))
			}
			if test.tokenFileFlag != "" {
				require.NoError(t, cmd.PersistentFlags().Set("token-file", test.tokenFileFlag))
			}
			if test.passwordFlag != "" {
				require.NoError(t, cmd.PersistentFlags().Set("password", test.passwordFlag))
			}

			err := applyConfigFileSettings(cmd)
			if test.expectError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.expectError)
				return
			}
			require.NoError(t, err)
			if test.expectedEndpoint != "" {
				host, _, err := flags.EndpointAndPlaintextSetting()
				require.NoError(t, err)
				assert.Equal(t, test.expectedEndpoint, host)
			}
			if name == "current context beats environment" {
				assert.Equal(t, "a-token", flags.APITokenFile())
				assert.Equal(t, "a-ca.pem", flags.CAFile())
				assert.True(t, flags.APITokenFileFromConfig())
			}
		})
	}
}

func TestPatchPersistentPreRunHooksEErrorAbortsRun(t *testing.T) {
	tests := map[string]struct {
		hookErr  error
		expected bool
	}{
		"hook error prevents run": {errors.New("config failed"), false},
		"hook success runs":       {nil, true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			executed := false
			root := &cobra.Command{Use: "test", SilenceUsage: true, SilenceErrors: true}
			leaf := &cobra.Command{
				Use: "leaf",
				RunE: func(_ *cobra.Command, _ []string) error {
					executed = true
					return nil
				},
			}
			root.AddCommand(leaf)
			common.PatchPersistentPreRunHooksE(root, func(_ *cobra.Command, _ []string) error {
				return test.hookErr
			})

			buf := new(bytes.Buffer)
			root.SetOut(buf)
			root.SetErr(buf)
			root.SetArgs([]string{"leaf"})
			err := root.Execute()
			if test.hookErr != nil {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "config failed")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, test.expected, executed)
		})
	}
}

func TestApplyConfigFileSettingsEmptyExplicitCredentials(t *testing.T) {
	noTokenFileContext := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n"
	tokenFileContext := "current-context: a\ncontexts:\n  a:\n    endpoint: \"a.example.com:8443\"\n    token-file: \"a-token\"\n"
	tests := map[string]struct {
		configContent string
		flags         map[string]string
		expectError   string
	}{
		"empty token file flag without context token file": {
			configContent: noTokenFileContext,
			flags:         map[string]string{"token-file": ""},
			expectError:   "--token-file was provided with an empty value",
		},
		"empty password flag without context token file": {
			configContent: noTokenFileContext,
			flags:         map[string]string{"password": ""},
			expectError:   "--password was provided with an empty value",
		},
		"empty token file flag with context token file": {
			configContent: tokenFileContext,
			flags:         map[string]string{"token-file": ""},
			expectError:   "--token-file was provided with an empty value",
		},
		"empty password flag with context token file": {
			configContent: tokenFileContext,
			flags:         map[string]string{"password": ""},
			expectError:   "--password was provided with an empty value",
		},
		"empty token file flag with explicit password": {
			configContent: noTokenFileContext,
			flags:         map[string]string{"token-file": "", "password": "secret"},
			expectError:   "--token-file was provided with an empty value",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cmd := setupConfigFlagCmd(t)
			t.Setenv(env.ConfigFileEnv.EnvVar(), "")
			t.Setenv(env.ConfigContextEnv.EnvVar(), "")
			t.Setenv(env.TokenFileEnv.EnvVar(), "")
			t.Setenv(env.PasswordEnv.EnvVar(), "")
			path := filepath.Join(t.TempDir(), "contexts.yaml")
			require.NoError(t, os.WriteFile(path, []byte(test.configContent), 0600))
			require.NoError(t, cmd.PersistentFlags().Set("config-file", path))
			for flag, value := range test.flags {
				require.NoError(t, cmd.PersistentFlags().Set(flag, value))
			}

			err := applyConfigFileSettings(cmd)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.expectError)
		})
	}
}
