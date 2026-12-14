package scheduler

import (
	"context"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/complianceoperator/v2/report"
	"github.com/stackrox/rox/central/complianceoperator/v2/report/manager/helpers"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/stringutils"
	"github.com/stackrox/rox/pkg/uuid"
)

// SubmitReportRequest submits an on-demand report execution request for the scan
// configuration.
//
// The report snapshot is persisted in the WAITING state immediately -- the UI shows it right
// away -- and the report job runs through the same execution loop as scheduled reports,
// anchored at the cycle that most recently ticked. This is the "on-demand reduces to the same
// primitive" convergence of the decoupled reporting redesign: settle, audit, snapshot.
//
// The shared inbox is consumed by the elected Central.
func (m *managerImpl) SubmitReportRequest(ctx context.Context, scanConfig *storage.ComplianceOperatorScanConfigurationV2, method storage.ComplianceOperatorReportStatus_NotificationMethod) error {
	if !m.enabled() {
		return nil
	}
	requesterID := authn.IdentityFromContextOrNil(ctx)
	if requesterID == nil {
		return errors.New("could not determine user identity from provided context")
	}
	// Email delivery requires notifiers; downloads do not.
	if method == storage.ComplianceOperatorReportStatus_EMAIL && len(scanConfig.GetNotifiers()) == 0 {
		return report.ErrNoNotifiersConfigured
	}
	snapshot, err := m.buildOnDemandSnapshot(ctx, scanConfig, method, requesterID)
	if err != nil {
		return err
	}
	return m.persistRequest(ctx, snapshot)
}

// buildOnDemandSnapshot returns the WAITING snapshot for the on-demand report, attributed to
// the requester and restricted to the configuration visible at submission.
func (m *managerImpl) buildOnDemandSnapshot(ctx context.Context, scanConfig *storage.ComplianceOperatorScanConfigurationV2, method storage.ComplianceOperatorReportStatus_NotificationMethod, requesterID authn.Identity) (*storage.ComplianceOperatorReportSnapshotV2, error) {
	reportData, err := helpers.ConvertScanConfigurationToReportData(ctx, scanConfig, m.scanConfigDataStore, m.suiteDataStore, m.bindingsDataStore)
	if err != nil {
		return nil, errors.Wrap(err, "building on-demand report data")
	}
	return &storage.ComplianceOperatorReportSnapshotV2{
		ReportId:            uuid.NewV4().String(),
		ScanConfigurationId: scanConfig.GetId(),
		Name:                scanConfig.GetScanConfigName(),
		Description:         scanConfig.GetDescription(),
		ReportStatus: &storage.ComplianceOperatorReportStatus{
			RunState:                 storage.ComplianceOperatorReportStatus_WAITING,
			StartedAt:                protocompat.TimestampNow(),
			ReportRequestType:        storage.ComplianceOperatorReportStatus_ON_DEMAND,
			ReportNotificationMethod: method,
		},
		ReportData: reportData,
		User: &storage.SlimUser{
			Id:   requesterID.UID(),
			Name: stringutils.FirstNonEmpty(requesterID.FullName(), requesterID.FriendlyName()),
		},
	}, nil
}
