package central

import (
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/values/translation"
)

// The functions in this file derive settings from the (defaulted) Central CR, matching what the values translator
// and the chart defaults produce for the chart templates.

// configAsCodeEnabled corresponds to `configAsCode.enabled` (chart default: true).
func configAsCodeEnabled(c *platform.Central) bool {
	if c.Spec.ConfigAsCode == nil || c.Spec.ConfigAsCode.ComponentPolicy == nil {
		return true
	}
	return *c.Spec.ConfigAsCode.ComponentPolicy == platform.ConfigAsCodeComponentEnabled
}

// networkPoliciesEnabled corresponds to `network.enableNetworkPolicies` (chart default: true).
func networkPoliciesEnabled(c *platform.Central) bool {
	return c.Spec.Network.IsNetworkPoliciesEnabled()
}

// centralDBExternal corresponds to `central.db.external` (chart default: false).
func centralDBExternal(c *platform.Central) bool {
	return c.Spec.Central != nil && c.Spec.Central.DB != nil && c.Spec.Central.DB.ConnectionStringOverride != nil
}

// centralWorkerEnabled corresponds to `centralWorker.enabled` (chart default: true). Like the translator, it treats
// an unset `enabled` field as false if the central-worker is configured or deployment defaults are set.
func centralWorkerEnabled(c *platform.Central) (bool, error) {
	deploymentDefaults, err := translation.GetDeploymentDefaults(c.Spec.Customize)
	if err != nil {
		return false, err
	}
	worker := c.Spec.CentralWorker
	if worker == nil && !deploymentDefaults.IsSet() {
		return true, nil
	}
	return worker != nil && worker.Enabled != nil && *worker.Enabled, nil
}
