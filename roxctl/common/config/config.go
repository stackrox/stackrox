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
	CurrentContext CentralURL     `yaml:"current-context,omitempty"`
	CentralConfigs CentralConfigs `yaml:"centrals"`
}

// GetCurrentContext returns the configured current-context, or empty string if unset.
func (r *RoxctlConfig) GetCurrentContext() CentralURL {
	if r == nil {
		return ""
	}
	return r.CurrentContext
}

// LookupCentralConfig returns the CentralConfig for centralURL without creating a new entry.
func (r *RoxctlConfig) LookupCentralConfig(centralURL CentralURL) (*CentralConfig, bool) {
	if r == nil || r.CentralConfigs == nil {
		return nil, false
	}
	cfg, ok := r.CentralConfigs[centralURL]
	if !ok || cfg == nil {
		return nil, false
	}
	return cfg, true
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

// CentralConfig contains all configurations available for a single central.
type CentralConfig struct {
	CACertFile   string               `yaml:"ca-cert-file,omitempty"`
	AccessConfig *CentralAccessConfig `yaml:"access,omitempty"`
}

// GetCACertFile retrieves the CA certificate file configured for a central.
func (c *CentralConfig) GetCACertFile() string {
	if c == nil {
		return ""
	}
	return c.CACertFile
}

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
	TokenFile    string     `yaml:"token-file,omitempty"`
	IssuedAt     *time.Time `yaml:"issuedAt,omitempty"`
	ExpiresAt    *time.Time `yaml:"expiresAt,omitempty"`
	RefreshToken string     `yaml:"refreshToken,omitempty"`
}

// GetTokenFile retrieves the API token file configured for a central.
func (c *CentralAccessConfig) GetTokenFile() string {
	if c == nil {
		return ""
	}
	return c.TokenFile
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

// ReadExistingConfig reads roxctl-config.yaml from the configured store directory
// without creating the directory or file if they do not exist.
func ReadExistingConfig() (*RoxctlConfig, bool, error) {
	dir, err := existingConfigDir()
	if err != nil {
		return nil, false, err
	}
	if dir == "" {
		return nil, false, nil
	}
	configPath := filepath.Join(dir, "roxctl-config.yaml")
	fileContents, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, errors.Wrapf(err, "reading config from file %s", configPath)
	}
	var cfg RoxctlConfig
	if err := yaml.Unmarshal(fileContents, &cfg); err != nil {
		return nil, false, errors.Wrap(err, "parsing config")
	}
	return &cfg, true, nil
}

func existingConfigDir() (string, error) {
	if path := env.ConfigDirEnv.Setting(); path != "" {
		fi, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return "", nil
			}
			return "", errors.Wrap(err, "validating path for ROX_CONFIG_DIR")
		}
		if !fi.IsDir() {
			return "", errox.InvalidArgs.Newf("Path %s for ROX_CONFIG_DIR is a file, but should be a directory", path)
		}
		return path, nil
	}
	if path := os.Getenv("XDG_RUNTIME_DIR"); path != "" {
		fi, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return "", nil
			}
			return "", errors.Wrap(err, "validating path for XDG_RUNTIME_DIR")
		}
		if !fi.IsDir() {
			return "", errox.InvalidArgs.Newf("Path %s for ROX_CONFIG_DIR is a file, but should be a directory", path)
		}
		return path, nil
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", nil
	}
	return filepath.Join(homeDir, ".roxctl"), nil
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
