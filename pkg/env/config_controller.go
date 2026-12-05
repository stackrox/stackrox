package env

import "time"

var (
	// ConfigControllerReconcileInterval sets the config-controller's cache resync period.
	ConfigControllerReconcileInterval = registerDurationSetting("ROX_CONFIG_CONTROLLER_RECONCILE_INTERVAL", 30*time.Minute)
)
