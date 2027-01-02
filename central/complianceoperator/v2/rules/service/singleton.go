package service

import (
	ruleDS "github.com/stackrox/rox/central/complianceoperator/v2/rules/datastore"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	serviceInstance     Service
	serviceInstanceInit sync.Once
)

// Singleton returns the singleton instance of the compliance rules service.
func Singleton() Service {
	serviceInstanceInit.Do(func() {
		serviceInstance = New(ruleDS.Singleton())
	})
	return serviceInstance
}
