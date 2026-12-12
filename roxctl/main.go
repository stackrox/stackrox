package main

import (
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/clientconn"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/roxctl/common"
	"github.com/stackrox/rox/roxctl/common/flags"
	"github.com/stackrox/rox/roxctl/maincommand"
	"github.com/stackrox/rox/roxctl/utils"

	// Make sure devbuild setting is registered.
	_ "github.com/stackrox/rox/pkg/devbuild"
)

func main() {
	c := maincommand.Command()

	c.SetHelpFunc(utils.FormatHelp)

	once := sync.Once{}
	// Peak only the deepest command path. The hooks are added to all commands.
	common.PatchPersistentPreRunHooks(c, func(cmd *cobra.Command, args []string) {
		once.Do(func() {
			common.RoxctlCommand = getCommandPath(cmd)
		})
		if ConfigFile() != "" {
			applyConfigFileSettings(cmd)
		}
	})

	clientconn.SetUserAgent(clientconn.Roxctl)

	if err := c.Execute(); err != nil {
		os.Exit(1)
	}
}

// applyConfigFileSettings reads the configuration file and applies the selected context's
// settings (endpoint, token file, CA cert file) to the roxctl flags.
// These settings take precedence over environment variables if the corresponding
// flags were not explicitly provided by the user.
func applyConfigFileSettings(cmd *cobra.Command) {
	cfgFile := flags.ConfigFile()
	if cfgFile == "" {
		return
	}

	cfg, err := config.ParseConfigFile(cfgFile)
	if err != nil {
		cmd.Printf("Warning: could not parse config file %s: %v\n", cfgFile, err)
		return
	}

	// Determine which context to use: --config-context flag, or current-context from config file
	contextName := flags.ConfigContext()
	if contextName == "" {
		contextName = cfg.GetCurrentContext()
	}

	if contextName == "" {
		return
	}

	context := cfg.GetContext(contextName)
	if context == nil {
		cmd.Printf("Warning: context %q not found in config file %s\n", contextName, cfgFile)
		return
	}

	// Apply endpoint if not explicitly provided by the user
	if context.Endpoint != "" && !flags.EndpointChanged() {
		flags.Endpoint = context.Endpoint
	}

	// Apply token-file if not explicitly provided by the user
	if context.TokenFile != "" && !flags.APITokenFileChanged() {
		// Check if token-file flag was explicitly provided
		tokenFileFlag := cmd.Flags().Lookup("token-file")
		if tokenFileFlag != nil && !tokenFileFlag.Changed {
			flags.APITokenFile = context.TokenFile
		}
	}

	// Apply CA cert file if not explicitly provided by the user
	if context.CACertFile != "" && !flags.CACertFileSet() {
		flags.CAFile = context.CACertFile
	}
}

func getCommandPath(cmd *cobra.Command) string {
	binaryName := cmd.Root().CommandPath() + " "
	return strings.TrimPrefix(cmd.CommandPath(), binaryName)
}
