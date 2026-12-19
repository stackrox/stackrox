package main

import (
	"os"
	"strings"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"github.com/stackrox/rox/pkg/clientconn"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/roxctl/common"
	"github.com/stackrox/rox/roxctl/common/config"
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
	common.PatchPersistentPreRunHooksE(c, func(cmd *cobra.Command, args []string) error {
		once.Do(func() {
			common.RoxctlCommand = getCommandPath(cmd)
		})
		if flags.ConfigFile() != "" || flags.ConfigContext() != "" {
			return applyConfigFileSettings(cmd)
		}
		return nil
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
//
// An error is returned when an explicit configuration selection cannot be honoured
// (missing/unparseable file, no context selected, or unknown context), so the
// pre-run hook aborts the command instead of silently falling back to ambient
// credentials for a possibly different Central instance. Invocations without
// any config-file/context selection are unaffected.
func applyConfigFileSettings(cmd *cobra.Command) error {
	cfgFile := flags.ConfigFile()
	contextName := flags.ConfigContext()
	if cfgFile == "" {
		if contextName != "" {
			return errors.Errorf("config context %q was selected but no config file was specified (set --config-file or ROX_CONFIG_FILE)", contextName)
		}
		return nil
	}

	cfg, err := config.ParseConfigFile(cfgFile)
	if err != nil {
		return errors.Wrapf(err, "could not parse config file %s", cfgFile)
	}

	// Determine which context to use: --config-context flag, or current-context from config file
	if contextName == "" {
		contextName = cfg.GetCurrentContext()
	}

	if contextName == "" {
		return errors.Errorf("no context selected in config file %s: set current-context in the file or pass --config-context", cfgFile)
	}

	context := cfg.GetContext(contextName)
	if context == nil {
		return errors.Errorf("context %q not found in config file %s", contextName, cfgFile)
	}

	// An explicit credential flag with an empty value (e.g. --password= or
	// --token-file=) is not a credential. Authentication would otherwise
	// return no method for it and fall back to the cached login for the
	// endpoint, bypassing both the context's token file and this guard.
	// Fail closed regardless of any other credential source.
	if flags.HasEmptyExplicitTokenFile() {
		return errors.New("--token-file was provided with an empty value: provide a token file path or omit the flag")
	}
	if flags.HasEmptyExplicitPassword() {
		return errors.New("--password was provided with an empty value: provide a password or omit the flag")
	}

	// Without credentials in the context, authentication would silently fall back to
	// ambient credentials (e.g. ROX_API_TOKEN) that may belong to a different Central.
	if context.TokenFile == "" && !flags.HasExplicitTokenFile() && !flags.HasExplicitPassword() {
		return errors.Errorf("context %q in config file %s does not specify a token file: add one to the context or provide credentials explicitly", contextName, cfgFile)
	}

	// Apply endpoint if not explicitly provided by the user
	if context.Endpoint != "" && !flags.EndpointChanged() {
		flags.SetEndpoint(context.Endpoint)
	}

	// Apply token-file if not explicitly provided by the user
	if context.TokenFile != "" && !flags.APITokenFileChanged() {
		flags.SetAPITokenFile(context.TokenFile)
	}

	// Apply CA cert file if not explicitly provided by the user
	if context.CACertFile != "" && !flags.CACertFileSet() {
		flags.SetCAFile(context.CACertFile)
	}
	return nil
}

func getCommandPath(cmd *cobra.Command) string {
	binaryName := cmd.Root().CommandPath() + " "
	return strings.TrimPrefix(cmd.CommandPath(), binaryName)
}
