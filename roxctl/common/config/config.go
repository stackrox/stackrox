package config

import (
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errox"
	"go.yaml.in/yaml/v4"
)

const missingAuthCredsMessage = `
No authentication credentials are available. Please provide authentication using one of the following methods:
  - Use the --password flag or set the ROX_ADMIN_PASSWORD environment variable
  - Use the --token-file flag and point to a file containing your API token
  - Set the ROX_API_TOKEN environment variable with your API token
  - Run "roxctl central login" to save credentials (requires writable home directory)`

// Store provides the ability to read / write configurations for roxctl from / to a configuration file.
//
//go:generate mockgen-wrapper
type Store interface {
	Write(cfg *RoxctlConfig) error
	Read() (*RoxctlConfig, error)
}

// RoxctlConfig contains all configurations available for roxctl.
type RoxctlConfig struct {
	CentralConfigs CentralConfigs `yaml:"centrals"`
}

// GetCentralConfigs retrieves all central configs. In case RoxctlConfig is nil, nil will be returned.
func (r *RoxctlConfig) GetCentralConfigs() CentralConfigs {
	if r == nil {
		return nil
	}
	return r.CentralConfigs
}

// CentralURL is the URL of central.
type CentralURL = string

// NewConfigKey returns a new CentralURL to use for configurations based on a url.URL.
func NewConfigKey(url *url.URL) CentralURL {
	return url.Hostname() + ":" + url.Port()
}

// ParseConfigFile reads and parses a roxctl configuration file with multiple contexts.
func ParseConfigFile(path string) (*ConfigFile, error) {
	fileContents, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "reading config file %s", path)
	}

	var cfg ConfigFile
	if err := yaml.Unmarshal(fileContents, &cfg); err != nil {
		return nil, errors.Wrap(err, "parsing config file")
	}

	return &cfg, nil
}

// GetCurrentContext returns the currently active context, or empty string if not set.
func (c *ConfigFile) GetCurrentContext() string {
	if c == nil {
		return ""
	}
	return c.CurrentContext
}

// GetContext returns the Context for the given name, or nil if not found.
func (c *ConfigFile) GetContext(name string) *Context {
	if c == nil {
		return nil
	}
	return c.Contexts[name]
}

// CentralConfigs is the list of configurations per central.
type CentralConfigs map[CentralURL]*CentralConfig

// GetCentralConfig retrieves a CentralConfig for a given central URL. If no central config is specified,
// nil will be returned.
func (c CentralConfigs) GetCentralConfig(centralURL CentralURL) *CentralConfig {
	if c == nil {
		return nil
	}
	cfg := c[centralURL]
	if cfg != nil {
		return cfg
	}
	cfg = &CentralConfig{}
	c[centralURL] = cfg
	return cfg
}

// CentralConfig contains all configurations available for a single central. Currently, it only holds access information.
type CentralConfig struct {
	AccessConfig *CentralAccessConfig `yaml:"access,omitempty"`
}

// Context represents a configuration context for a central instance,
// similar to a kubeconfig context. It contains endpoint, token file, and CA cert file.
type Context struct {
	Endpoint      string `yaml:"endpoint"`
	TokenFile     string `yaml:"token-file"`
	CACertFile    string `yaml:"ca-cert-file"`
}

// ConfigFile represents a roxctl configuration file with multiple contexts.
// It allows switching between different StackRox instances.
type ConfigFile struct {
	CurrentContext string      `yaml:"current-context"`
	Contexts       ContextMap  `yaml:"contexts"`
}

// ContextMap is a map of context names to Context configurations.
type ContextMap map[string]*Context

// GetAccess retrieves the access configuration for a central.
func (c *CentralConfig) GetAccess() *CentralAccessConfig {
	if c == nil {
		return nil
	}
	return c.AccessConfig
}

// CentralAccessConfig contains all configurations for access to a single central.
type CentralAccessConfig struct {
	AccessToken  string     `yaml:"accessToken,omitempty"`
	IssuedAt     *time.Time `yaml:"issuedAt,omitempty"`
	ExpiresAt    *time.Time `yaml:"expiresAt,omitempty"`
	RefreshToken string     `yaml:"refreshToken,omitempty"`
}

// NewConfigStore initializes a config.Store that will be capable of reading and writing configuration to a configuration
// file.
func NewConfigStore() (Store, error) {
	path, err := determineConfigDir()
	if err != nil {
		return nil, err
	}
	path, err = ensureRoxctlConfigFilePathExists(path)
	if err != nil {
		return nil, err
	}
	store := &configStore{
		path: path,
	}
	return store, nil
}

type configStore struct {
	path string
}

func (c *configStore) Read() (*RoxctlConfig, error) {
	fileContents, err := os.ReadFile(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			return &RoxctlConfig{CentralConfigs: map[string]*CentralConfig{}}, nil
		}
		return nil, errors.Wrapf(err, "reading config from file %s", c.path)
	}

	var cfg RoxctlConfig
	if err := yaml.Unmarshal(fileContents, &cfg); err != nil {
		return nil, errors.Wrap(err, "parsing config")
	}
	return &cfg, nil
}

func (c *configStore) Write(cfg *RoxctlConfig) error {
	rawConfig, err := yaml.Marshal(cfg)
	if err != nil {
		return errors.Wrap(err, "marshalling config to YAML")
	}
	if err := os.WriteFile(c.path, rawConfig, 0600); err != nil {
		return errors.Wrapf(err, "writing config to file %s", c.path)
	}
	return nil
}

// determineConfigDir determines the configuration path of roxctl.
// This will be determined with the following priority:
// 1. ROX_CONFIG_DIR environment variable value.
// 2. XDG_RUNTIME_DIR environment variable value.
// 3. $HOME/.roxctl location.
func determineConfigDir() (string, error) {
	if path := env.ConfigDirEnv.Setting(); path != "" {
		fi, err := os.Stat(path)
		if err != nil {
			return "", errors.Wrap(err, "validating path for ROX_CONFIG_DIR")
		}
		if !fi.IsDir() {
			return "", errox.InvalidArgs.Newf("Path %s for ROX_CONFIG_DIR is a file, but should be a directory",
				path)
		}
		return path, nil
	}

	if path := os.Getenv("XDG_RUNTIME_DIR"); path != "" {
		fi, err := os.Stat(path)
		if err != nil {
			return "", errors.Wrap(err, "validating path for XDG_RUNTIME_DIR")
		}
		if !fi.IsDir() {
			return "", errox.InvalidArgs.Newf("Path %s for ROX_CONFIG_DIR is a file, but should be a directory",
				path)
		}
		return path, nil
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "determining home directory")
	}
	path := filepath.Join(homeDir, ".roxctl")
	if err := os.MkdirAll(path, 0700); err != nil {
		return "", errox.NoCredentials.Newf("unable to access configuration directory %s: %v%s", path, err, missingAuthCredsMessage)
	}
	return path, nil
}

// ensureRoxctlConfigFilePathExists will ensure that the file roxctl-config.yaml exists in the given path.
func ensureRoxctlConfigFilePathExists(configDir string) (string, error) {
	configFilePath := filepath.Join(configDir, "roxctl-config.yaml")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return "", errox.NoCredentials.Newf("unable to create configuration directory %s: %v%s", configDir, err, missingAuthCredsMessage)
	}
	return configFilePath, nil
}
