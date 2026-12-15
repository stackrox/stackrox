package initbundles

import (
	"github.com/spf13/cobra"
	"github.com/stackrox/rox/roxctl/common"
	"github.com/stackrox/rox/roxctl/common/environment"
	"github.com/stackrox/rox/roxctl/common/flags"
)

// Command defines the bootstrap-token command tree
func Command(cliEnvironment environment.Environment) *cobra.Command {
	c := &cobra.Command{
		Use:        "init-bundles",
		Short:      "Commands related to init bundles",
		Deprecated: common.DeprecatedInitBundlesNotice,
	}

	c.AddCommand(
		generateCommand(cliEnvironment),
		listCommand(cliEnvironment),
		revokeCommand(cliEnvironment),
		fetchCACommand(cliEnvironment),
	)

	flags.AddTimeout(c)
	flags.AddRetryTimeout(c)

	return c
}
