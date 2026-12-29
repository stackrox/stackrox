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

func setupContextFlagCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "roxctl"}
	flags.AddConnectionFlags(cmd)
	flags.AddContext(cmd)
	flags.AddAPITokenFile(cmd)
	flags.AddPassword(cmd)
	flags.SetEndpoint("")
	flags.SetCAFile("")
	flags.SetAPITokenFile("")
	flags.SetContextSelected(false)
	t.Cleanup(func() {
		flags.SetEndpoint("")
		flags.SetCAFile("")
		flags.SetAPITokenFile("")
		flags.SetContextSelected(false)
	})
	return cmd
}

func TestApplyContextSettings(t *testing.T) {
	validStore := `current-context: prod.example.com:8443
centrals:
  prod.example.com:8443:
    ca-cert-file: /etc/ssl/prod-ca.pem
    access:
      token-file: /etc/roxctl/prod.token
  dev.example.com:8443:
    access:
      accessToken: ""
`
	t.Run("no config file without --context is a no-op", func(t *testing.T) {
		setupContextFlagCmd(t)
		t.Setenv(env.ConfigDirEnv.EnvVar(), t.TempDir())
		t.Setenv(env.EndpointEnv.EnvVar(), "")

		require.NoError(t, applyContextSettings())
		assert.False(t, flags.ContextSelected())
		assert.False(t, flags.EndpointWasExplicitlyProvided())
	})

	t.Run("current-context applies when no endpoint is provided", func(t *testing.T) {
		setupContextFlagCmd(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "roxctl-config.yaml"), []byte(validStore), 0600))
		t.Setenv(env.ConfigDirEnv.EnvVar(), dir)
		t.Setenv(env.EndpointEnv.EnvVar(), "")

		require.NoError(t, applyContextSettings())
		assert.False(t, flags.ContextSelected())
		host, _, err := flags.EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "prod.example.com:8443", host)
		assert.Equal(t, "/etc/ssl/prod-ca.pem", flags.CAFile())
		assert.Equal(t, "/etc/roxctl/prod.token", flags.APITokenFile())
		assert.True(t, flags.APITokenFileFromConfig())
	})

	t.Run("explicit --endpoint prevents current-context from overriding", func(t *testing.T) {
		cmd := setupContextFlagCmd(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "roxctl-config.yaml"), []byte(validStore), 0600))
		t.Setenv(env.ConfigDirEnv.EnvVar(), dir)
		require.NoError(t, cmd.PersistentFlags().Set("endpoint", "override.example.com:8443"))

		require.NoError(t, applyContextSettings())
		host, _, err := flags.EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "override.example.com:8443", host)
		assert.False(t, flags.APITokenFileFromConfig())
	})

	t.Run("explicit --context selects entry without token-file (for cached accessToken or login)", func(t *testing.T) {
		cmd := setupContextFlagCmd(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "roxctl-config.yaml"), []byte(validStore), 0600))
		t.Setenv(env.ConfigDirEnv.EnvVar(), dir)
		t.Setenv(env.EndpointEnv.EnvVar(), "env.example.com:8443")
		require.NoError(t, cmd.PersistentFlags().Set("context", "dev.example.com:8443"))

		require.NoError(t, applyContextSettings())
		assert.True(t, flags.ContextSelected())
		host, _, err := flags.EndpointAndPlaintextSetting()
		require.NoError(t, err)
		assert.Equal(t, "dev.example.com:8443", host)
		assert.Equal(t, "", flags.APITokenFile())
	})

	t.Run("explicit --context with unknown entry returns error", func(t *testing.T) {
		cmd := setupContextFlagCmd(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "roxctl-config.yaml"), []byte(validStore), 0600))
		t.Setenv(env.ConfigDirEnv.EnvVar(), dir)
		require.NoError(t, cmd.PersistentFlags().Set("context", "unknown.example.com:8443"))

		err := applyContextSettings()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found in roxctl config")
	})

	t.Run("explicit empty --context returns error", func(t *testing.T) {
		cmd := setupContextFlagCmd(t)
		t.Setenv(env.ConfigDirEnv.EnvVar(), t.TempDir())
		require.NoError(t, cmd.PersistentFlags().Set("context", ""))

		err := applyContextSettings()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--context was provided with an empty value")
	})

	t.Run("explicit --context when store file does not exist returns error", func(t *testing.T) {
		cmd := setupContextFlagCmd(t)
		t.Setenv(env.ConfigDirEnv.EnvVar(), t.TempDir())
		require.NoError(t, cmd.PersistentFlags().Set("context", "prod.example.com:8443"))

		err := applyContextSettings()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not exist")
	})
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
