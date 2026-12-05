package compliancemanager

import (
	"context"

	"github.com/stackrox/rox/generated/storage"
)

// Manager provides functionality to manage compliance requests.
// Use Manager to process compliance requests and forward them to Sensor.
//
//go:generate mockgen-wrapper
type Manager interface {
	// Sync reconclies the compliance scan configurations stored in Central with all Sensors.
	// Use it to sync scan configurations upon Central start, Sensor start, and ad-hoc sync requests.
	Sync(ctx context.Context)

	// ProcessComplianceOperatorInfo processes and stores the compliance operator metadata coming from sensor
	ProcessComplianceOperatorInfo(ctx context.Context, complianceIntegration *storage.ComplianceIntegration) error

	// TODO: update interface{} type to exact struct once API modeling is complete.

	// ProcessScanRequest processes a request to apply a compliance scan configuration to one or more Sensors.
	ProcessScanRequest(ctx context.Context, scanRequest *storage.ComplianceOperatorScanConfigurationV2, clusters []string) (*storage.ComplianceOperatorScanConfigurationV2, error)
	// UpdateScanRequest processes a request to apply a compliance scan configuration to one or more Sensors.
	UpdateScanRequest(ctx context.Context, scanRequest *storage.ComplianceOperatorScanConfigurationV2, clusters []string) (*storage.ComplianceOperatorScanConfigurationV2, error)
	// HandleScanRequestResponse processes response of compliance scan configuration from a sensor.
	HandleScanRequestResponse(ctx context.Context, requestID string, clusterID string, responsePayload string) error

	// ProcessRescanRequest returns the configuration if at least one Sensor received the
	// rerun request. Other Sensors may have failed even when the configuration is returned.
	ProcessRescanRequest(ctx context.Context, scanID string) (*storage.ComplianceOperatorScanConfigurationV2, error)
	// DeleteScan processes a request to delete an existing compliance scan configuration.
	DeleteScan(ctx context.Context, scanID string) error
}
