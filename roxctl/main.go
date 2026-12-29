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
		return applyContextSettings()
	})

	clientconn.SetUserAgent(clientconn.Roxctl)

	if err := c.Execute(); err != nil {
		os.Exit(1)
	}
}

// applyContextSettings selects a central context from the existing roxctl config store
// (roxctl-config.yaml under ROX_CONFIG_DIR / XDG_RUNTIME_DIR / ~/.roxctl) and applies
// its endpoint, optional ca-cert-file, and optional access.token-file.
//
// When --context is explicitly passed, ambient environment credentials are suppressed
// so precedence is: explicit flags > store > environment. When --context is omitted and
// no endpoint was explicitly provided, current-context from the store is applied if set.
func applyContextSettings() error {
	if flags.ContextChanged() {
		contextName := strings.TrimSpace(flags.Context())
		if contextName == "" {
			return errors.New("--context was provided with an empty value")
		}
		cfg, exists, err := config.ReadExistingConfig()
		if err != nil {
			return errors.Wrap(err, "could not read roxctl config")
		}
		if !exists {
			return errors.Errorf("context %q not found: roxctl config file does not exist", contextName)
		}
		centralCfg, ok := cfg.LookupCentralConfig(contextName)
		if !ok {
			return errors.Errorf("context %q not found in roxctl config", contextName)
		}
		flags.SetContextSelected(true)
		applyCentralConfig(contextName, centralCfg)
		return nil
	}

	if flags.EndpointWasExplicitlyProvided() {
		return nil
	}

	cfg, exists, err := config.ReadExistingConfig()
	if err != nil {
		return errors.Wrap(err, "could not read roxctl config")
	}
	if !exists {
		return nil
	}

	currentCtx := strings.TrimSpace(cfg.GetCurrentContext())
	if currentCtx == "" {
		return nil
	}
	centralCfg, ok := cfg.LookupCentralConfig(currentCtx)
	if !ok {
		return errors.Errorf("current-context %q not found in roxctl config", currentCtx)
	}
	applyCentralConfig(currentCtx, centralCfg)
	return nil
}

func applyCentralConfig(centralURL config.CentralURL, centralCfg *config.CentralConfig) {
	if centralURL != "" && !flags.EndpointChanged() {
		flags.SetEndpoint(centralURL)
	}
	if tokenFile := centralCfg.GetAccess().GetTokenFile(); tokenFile != "" && !flags.APITokenFileChanged() {
		flags.SetAPITokenFile(tokenFile)
	}
	if caFile := centralCfg.GetCACertFile(); caFile != "" && !flags.CACertFileSet() {
		flags.SetCAFile(caFile)
	}
}

func getCommandPath(cmd *cobra.Command) string {
	binaryName := cmd.Root().CommandPath() + " "
	return strings.TrimPrefix(cmd.CommandPath(), binaryName)
}
