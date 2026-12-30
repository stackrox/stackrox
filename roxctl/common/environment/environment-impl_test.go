package environment

import (
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/roxctl/common/flags"

	"github.com/fatih/color"
	"github.com/stackrox/rox/pkg/buildinfo"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/roxctl/common/io"
	"github.com/stackrox/rox/roxctl/common/printer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_colorWriter_Write(t *testing.T) {
	color.NoColor = false
	t.Cleanup(func() {
		color.NoColor = true
	})
	tests := []struct {
		given    string
		expected string
	}{
		{
			given:    "(TOTAL: 0, LOW: 0, MEDIUM: 0, HIGH: 0, CRITICAL: 0)",
			expected: "(TOTAL: 0, \x1b[34;2mLOW\x1b[0;22m: 0, \x1b[33mMEDIUM\x1b[0m: 0, \x1b[95mHIGH\x1b[0m: 0, \x1b[31;1mCRITICAL\x1b[0;22m: 0)",
		},
		{
			given:    "Lorem ipsum dolor sit amet, consectetur adipiscing elit",
			expected: "Lorem ipsum dolor sit amet, consectetur adipiscing elit",
		},
		{
			given:    "HIGHSCORE",
			expected: "\u001B[95mHIGH\u001B[0mSCORE",
		},
	}
	for _, tt := range tests {
		c := tt
		t.Run(c.given, func(t *testing.T) {
			testIO, _, testStdOut, _ := io.TestIO()
			env := NewTestCLIEnvironment(t, testIO, printer.DefaultColorPrinter())

			w := env.ColorWriter()
			n, err := fmt.Fprint(w, c.given)

			assert.NoError(t, err)
			assert.Len(t, c.given, n)
			assert.Equal(t, c.expected, testStdOut.String())
		})
	}
}

func Test_determineAuthMethodEx(t *testing.T) {
	if buildinfo.ReleaseBuild {
		t.SkipNow()
	}

	const missing = false
	const changed = true
	const empty = true
	const value = false

	tests := map[string]struct {
		tokenFileChanged   bool
		passwordChanged    bool
		tokenFileNameEmpty bool
		passwordEmpty      bool
		tokenEmpty         bool

		expectedError  error
		expectedMethod string
	}{
		// ROX_API_TOKEN variable is not set:
		"0":       {missing, missing, empty, empty, empty, nil, ""},
		"1":       {missing, missing, empty, value, empty, nil, "basic auth"},
		"2":       {missing, missing, value, empty, empty, nil, "token based auth"},
		"3":       {missing, missing, value, value, empty, errox.InvalidArgs, ""},
		"4 panic": {missing, changed, empty, empty, empty, nil, ""},
		"5":       {missing, changed, empty, value, empty, nil, "basic auth"},
		"6 panic": {missing, changed, value, empty, empty, nil, ""},
		"7":       {missing, changed, value, value, empty, nil, "basic auth"},
		"8 panic": {changed, missing, empty, empty, empty, nil, ""},
		"9 panic": {changed, missing, empty, value, empty, nil, ""},
		"A":       {changed, missing, value, empty, empty, nil, "token based auth"},
		"B":       {changed, missing, value, value, empty, nil, "token based auth"},
		"C panic": {changed, changed, empty, empty, empty, nil, ""},
		"D panic": {changed, changed, empty, value, empty, nil, ""},
		"E panic": {changed, changed, value, empty, empty, nil, ""},
		"F":       {changed, changed, value, value, empty, errox.InvalidArgs, ""},

		// ROX_API_TOKEN variable is set:
		"10":       {missing, missing, empty, empty, value, nil, "token based auth"},
		"11":       {missing, missing, empty, value, value, errox.InvalidArgs, ""},
		"12":       {missing, missing, value, empty, value, nil, "token based auth"},
		"13":       {missing, missing, value, value, value, errox.InvalidArgs, ""},
		"14 panic": {missing, changed, empty, empty, value, nil, ""},
		"15":       {missing, changed, empty, value, value, nil, "basic auth"},
		"16 panic": {missing, changed, value, empty, value, nil, ""},
		"17":       {missing, changed, value, value, value, nil, "basic auth"},
		"18 panic": {changed, missing, empty, empty, value, nil, ""},
		"19 panic": {changed, missing, empty, value, value, nil, ""},
		"1A":       {changed, missing, value, empty, value, nil, "token based auth"},
		"1B":       {changed, missing, value, value, value, nil, "token based auth"},
		"1C panic": {changed, changed, empty, empty, value, nil, ""},
		"1D panic": {changed, changed, empty, value, value, nil, ""},
		"1E panic": {changed, changed, value, empty, value, nil, ""},
		"1F":       {changed, changed, value, value, value, errox.InvalidArgs, ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if strings.HasSuffix(name, "panic") {
				assert.Panics(t, func() {
					_, _ = determineAuthMethodExt(test.tokenFileChanged, test.passwordChanged, missing, test.tokenFileNameEmpty, test.passwordEmpty, test.tokenEmpty)
				})
				return
			}
			method, err := determineAuthMethodExt(test.tokenFileChanged, test.passwordChanged, missing, test.tokenFileNameEmpty, test.passwordEmpty, test.tokenEmpty)
			require.ErrorIs(t, err, test.expectedError, err)
			if test.expectedMethod != "" {
				require.NotNil(t, method)
				assert.Equal(t, test.expectedMethod, method.Type())
			} else {
				if !assert.Nil(t, method) {
					t.Log(method.Type())
				}
			}
		})
	}
}

func Test_determineAuthMethodExtWithConfig(t *testing.T) {
	const missing = false
	const changed = true
	const empty = true
	const value = false

	tests := map[string]struct {
		tokenFileChanged    bool
		passwordChanged     bool
		tokenFileFromConfig bool
		tokenFileNameEmpty  bool
		passwordEmpty       bool
		tokenEmpty          bool

		expectedError  error
		expectedMethod string
	}{
		"config token beats ambient password":           {missing, missing, changed, value, value, empty, nil, "token based auth"},
		"config token beats ambient password and token": {missing, missing, changed, value, value, value, nil, "token based auth"},
		"config token without ambient credentials":      {missing, missing, changed, value, empty, empty, nil, "token based auth"},
		"explicit password beats config token":          {missing, changed, changed, value, value, empty, nil, "basic auth"},
		"explicit password and token still conflict":    {changed, changed, missing, value, value, empty, errox.InvalidArgs, ""},
		"no config token keeps ambient conflict":        {missing, missing, missing, value, value, empty, errox.InvalidArgs, ""},
		"explicit token beats ambient password":         {changed, missing, missing, value, value, empty, nil, "token based auth"},
		"explicit password beats ambient token":         {missing, changed, missing, value, value, value, nil, "basic auth"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			method, err := determineAuthMethodExt(test.tokenFileChanged, test.passwordChanged, test.tokenFileFromConfig, test.tokenFileNameEmpty, test.passwordEmpty, test.tokenEmpty)
			require.ErrorIs(t, err, test.expectedError, err)
			if test.expectedMethod != "" {
				require.NotNil(t, method)
				assert.Equal(t, test.expectedMethod, method.Type())
			} else {
				assert.Nil(t, method)
			}
		})
	}
}


func Test_determineAuthMethodContextPrecedence(t *testing.T) {
	resetFlags := func() *cobra.Command {
		cmd := &cobra.Command{}
		flags.AddConnectionFlags(cmd)
		flags.AddContext(cmd)
		flags.AddAPITokenFile(cmd)
		flags.AddPassword(cmd)
		flags.SetEndpoint("")
		flags.SetCAFile("")
		flags.SetAPITokenFile("")
		flags.SetContextSelected(false)
		return cmd
	}
	t.Cleanup(func() {
		flags.SetEndpoint("")
		flags.SetCAFile("")
		flags.SetAPITokenFile("")
		flags.SetContextSelected(false)
	})

	t.Run("explicit context with store token-file beats ambient env credentials", func(t *testing.T) {
		resetFlags()
		flags.SetContextSelected(true)
		flags.SetAPITokenFile("/store/prod.token")
		t.Setenv(env.TokenEnv.EnvVar(), "ambient-token")
		t.Setenv(env.PasswordEnv.EnvVar(), "ambient-password")
		t.Setenv(env.TokenFileEnv.EnvVar(), "/ambient/token")

		method, err := determineAuthMethod(nil)
		require.NoError(t, err)
		require.NotNil(t, method)
		assert.Equal(t, "token based auth", method.Type())
	})

	t.Run("explicit context without token-file suppresses ambient env and falls back to ConfigMethod", func(t *testing.T) {
		resetFlags()
		flags.SetContextSelected(true)
		t.Setenv(env.TokenEnv.EnvVar(), "ambient-token")
		t.Setenv(env.PasswordEnv.EnvVar(), "ambient-password")
		t.Setenv(env.TokenFileEnv.EnvVar(), "/ambient/token")

		method, err := determineAuthMethod(nil)
		require.NoError(t, err)
		require.NotNil(t, method)
		assert.Equal(t, "local configuration", method.Type())
	})

	t.Run("explicit password flag beats store token-file even when context selected", func(t *testing.T) {
		cmd := resetFlags()
		flags.SetContextSelected(true)
		flags.SetAPITokenFile("/store/prod.token")
		require.NoError(t, cmd.PersistentFlags().Set("password", "explicit-pass"))

		method, err := determineAuthMethod(nil)
		require.NoError(t, err)
		require.NotNil(t, method)
		assert.Equal(t, "basic auth", method.Type())
	})
}
