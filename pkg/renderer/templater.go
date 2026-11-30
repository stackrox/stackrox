package renderer

import (
	"io"
	"os"

	"github.com/pkg/errors"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/image"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/utils"
)

var (
	log = logging.LoggerForModule()
)

// ExternalPersistenceInstance holds the data for a volume that is already created (e.g. docker volume, PV, etc)
type ExternalPersistenceInstance struct {
	Name         string
	StorageClass string
	Size         uint32
}

// ExternalPersistence is wrapper around the definitions for data held in a volume
type ExternalPersistence struct {
	DB *ExternalPersistenceInstance
}

// HostPathPersistenceInstance describes the parameters for a bind mount
type HostPathPersistenceInstance struct {
	HostPath          string
	NodeSelectorKey   string
	NodeSelectorValue string
}

// HostPathPersistence wraps the instances of bind mounts for Central DB
type HostPathPersistence struct {
	DB *HostPathPersistenceInstance
}

// WithNodeSelector is a helper function for the templater that returns if node selectors are used
func (h *HostPathPersistenceInstance) WithNodeSelector() bool {
	if h == nil {
		return false
	}
	return h.NodeSelectorKey != ""
}

// CommonConfig contains the common config between orchestrators that cannot be placed at the top level
// Image is an example as it can be parameterized per orchestrator with different defaults so it cannot be placed
// at the top level
type CommonConfig struct {
	MainImage        string
	CentralDBImage   string
	ScannerV4Image   string
	ScannerV4DBImage string
}

// TelemetryConfig contains config to set up the transimission of telemtry and diagnostic data.
type TelemetryConfig struct {
	Enabled         bool
	StorageEndpoint string
	StorageKey      string
}

// MonitoringConfig contains config to set up monitoring infrastructure.
type MonitoringConfig struct {
	OpenShiftMonitoring *bool
}

// DeclarativeConfigMounts contains mounts to config maps holding configuration to create resources in a declarative
// manner.
type DeclarativeConfigMounts struct {
	ConfigMaps []string
	Secrets    []string
}

// K8sConfig contains k8s fields
type K8sConfig struct {
	CommonConfig

	// Telemetry holds the configuration for telemetry.
	Telemetry TelemetryConfig

	// Monitoring holds the monitoring configuration.
	Monitoring MonitoringConfig

	// DeclarativeConfigMounts holds the mounts for specifying resources to be created in a declarative manner.
	DeclarativeConfigMounts DeclarativeConfigMounts

	DeploymentFormat v1.DeploymentFormat
	LoadBalancerType v1.LoadBalancerType

	OfflineMode bool

	ImageOverrides map[string]interface{}
}

// Config configures the deployer for the central service.
type Config struct {
	ClusterType storage.ClusterType

	K8sConfig *K8sConfig

	External *ExternalPersistence
	HostPath *HostPathPersistence

	SecretsByteMap   map[string][]byte
	SecretsBase64Map map[string]string

	Environment map[string]string

	ConfigFileOverrides map[string]string

	HelmImage *image.Image

	EnablePodSecurityPolicies bool
}

// HasCentralDBHostPath returns if a Central DB is configured with host path
func (c Config) HasCentralDBHostPath() bool {
	return c.HostPath != nil && c.HostPath.DB != nil
}

// HasCentralDBExternal returns if a Central DB is configured with an external volume
func (c Config) HasCentralDBExternal() bool {
	return c.External != nil && c.External.DB != nil
}

// GetConfigOverride retrieves the contents of the config override file `name`.
func (c Config) GetConfigOverride(name string) (string, error) {
	tgtFile := c.ConfigFileOverrides[name]
	if tgtFile == "" {
		return "", nil
	}

	f, err := os.Open(tgtFile)
	if err != nil {
		return "", errors.Wrapf(err, "opening override file %s for config file %s", tgtFile, name)
	}
	defer utils.IgnoreError(f.Close)

	contents, err := io.ReadAll(f)
	if err != nil {
		return "", errors.Wrapf(err, "reading contents of file %s", tgtFile)
	}

	return string(contents), nil
}

// EnvironmentMap returns the values of Environment in the form of a map[string]interface{}
// that can be used with sprig template functions.
func (c Config) EnvironmentMap() map[string]interface{} {
	result := make(map[string]interface{}, len(c.Environment))
	for k, v := range c.Environment {
		result[k] = v
	}
	return result
}
