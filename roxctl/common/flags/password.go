package flags

import (
	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/env"
)

var (
	password        string
	passwordChanged *bool
)

// AddPassword adds the password flag to the base command.
func AddPassword(c *cobra.Command) {
	c.PersistentFlags().StringVarP(&password, "password", "p", "",
		"Password for basic auth. Alternatively, set the password via the ROX_ADMIN_PASSWORD environment variable.")
	passwordChanged = &c.PersistentFlags().Lookup("password").Changed
}

// Password returns the set password.
func Password() string {
	return flagOrSettingValue(password, *passwordChanged, env.PasswordEnv)
}

// PasswordChanged returns whether the password is provided as an argument.
func PasswordChanged() bool {
	return *passwordChanged
}

// HasExplicitPassword returns whether a non-empty password was explicitly
// provided via the --password flag.
func HasExplicitPassword() bool {
	return passwordChanged != nil && *passwordChanged && password != ""
}

// HasEmptyExplicitPassword returns whether the --password flag was explicitly
// provided with an empty value (e.g. --password=).
func HasEmptyExplicitPassword() bool {
	return passwordChanged != nil && *passwordChanged && password == ""
}
