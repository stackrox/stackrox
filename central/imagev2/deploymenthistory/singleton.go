package deploymenthistory

import (
	"github.com/stackrox/rox/central/globaldb"
	"github.com/stackrox/rox/central/imagev2/deploymenthistory/internal/store/postgres"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	instance DataStore
	once     sync.Once
)

// Singleton returns the singleton instance of the deployment image history datastore.
func Singleton() DataStore {
	once.Do(func() {
		instance = New(postgres.New(globaldb.GetPostgres()))
	})
	return instance
}
