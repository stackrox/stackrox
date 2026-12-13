package flags

import (
	"os"
	"strings"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errox"
)

var (
	apiTokenFile        string
	apiTokenFileChanged *bool
	configTokenFile     string
)

// AddAPITokenFile adds the token-file flag to the base command.
func AddAPITokenFile(c *cobra.Command) {
	c.PersistentFlags().StringVarP(&apiTokenFile,
		"token-file",
		"",
		"",
		"Use the API token in the provided file to authenticate. "+
			"Alternatively, set the path via the ROX_API_TOKEN_FILE environment variable or "+
			"set the token via the ROX_API_TOKEN environment variable.")
	apiTokenFileChanged = &c.PersistentFlags().Lookup("token-file").Changed
}

// APITokenFile returns the currently specified API token file name.
// Precedence: explicit token-file flag, selected config-file context, then environment.
func APITokenFile() string {
	return flagConfigOrSettingValue(apiTokenFile, APITokenFileChanged(), configTokenFile, env.TokenFileEnv)
}

// APITokenFileChanged returns whether the token-file is provided as an argument.
func APITokenFileChanged() bool {
	return apiTokenFileChanged != nil && *apiTokenFileChanged
}

// APITokenFileFromConfig returns whether the effective token-file comes from the
// selected config-file context rather than the explicit flag or the environment.
// It is intentionally distinct from APITokenFileChanged so authentication
// selection can rank config credentials above ambient ones but below explicit flags.
func APITokenFileFromConfig() bool {
	return !APITokenFileChanged() && configTokenFile != ""
}

// HasExplicitTokenFile returns whether a non-empty token file was explicitly
// provided via the --token-file flag.
func HasExplicitTokenFile() bool {
	return apiTokenFileChanged != nil && *apiTokenFileChanged && apiTokenFile != ""
}

// HasEmptyExplicitTokenFile returns whether the --token-file flag was explicitly
// provided with an empty value (e.g. --token-file=).
func HasEmptyExplicitTokenFile() bool {
	return apiTokenFileChanged != nil && *apiTokenFileChanged && apiTokenFile == ""
}

// SetAPITokenFile sets the config-file token-file value, e.g. when applying a config file context.
// It does not mark the explicit token-file flag as changed.
func SetAPITokenFile(value string) {
	configTokenFile = value
}

// ReadTokenFromFile attempts to retrieve a token from the currently specified file.
func ReadTokenFromFile(fileName string) (string, error) {
	content, err := os.ReadFile(fileName)
	if err != nil {
		return "", errors.Wrapf(err, "failed to retrieve token from file %q", fileName)
	}
	token := strings.TrimSpace(string(content))
	if token != "" {
		return token, nil
	}
	return "", errox.NotFound.Newf("failed to retrieve token from file %q: file is empty", fileName)
}
