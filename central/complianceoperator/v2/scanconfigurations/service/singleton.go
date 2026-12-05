package service

import (
	blobDS "github.com/stackrox/rox/central/blob/datastore"
	clusterDatastore "github.com/stackrox/rox/central/cluster/datastore"
	"github.com/stackrox/rox/central/complianceoperator/v2/compliancemanager"
	profileDS "github.com/stackrox/rox/central/complianceoperator/v2/profiles/datastore"
	snapshotDS "github.com/stackrox/rox/central/complianceoperator/v2/report/datastore"
	reportManager "github.com/stackrox/rox/central/complianceoperator/v2/report/manager"
	reportScheduler "github.com/stackrox/rox/central/complianceoperator/v2/report/scheduler"
	scanSettingsDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	scanSettingBindingsDS "github.com/stackrox/rox/central/complianceoperator/v2/scansettingbindings/datastore"
	suiteDS "github.com/stackrox/rox/central/complianceoperator/v2/suites/datastore"
	notifierDS "github.com/stackrox/rox/central/notifier/datastore"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	serviceInstance     Service
	serviceInstanceInit sync.Once
)

// Singleton returns the singleton instance of the compliance service.
func Singleton() Service {
	if !features.ComplianceEnhancements.Enabled() {
		return nil
	}

	if features.ComplianceReporting.Enabled() {
		go reportManager.Singleton().Start()
	}

	serviceInstanceInit.Do(func() {
		if features.ComplianceReporting.Enabled() {
			reportScheduler.Singleton().Start()
		}
		serviceInstance = New(scanSettingsDS.Singleton(), scanSettingBindingsDS.Singleton(), suiteDS.Singleton(),
			compliancemanager.Singleton(), reportManager.Singleton(), reportScheduler.Singleton(), notifierDS.Singleton(), profileDS.Singleton(), clusterDatastore.Singleton(),
			snapshotDS.Singleton(), blobDS.Singleton())
	})
	return serviceInstance
}
