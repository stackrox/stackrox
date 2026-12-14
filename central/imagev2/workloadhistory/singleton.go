package workloadhistory

import (
	"github.com/stackrox/rox/central/globaldb"
	"github.com/stackrox/rox/central/imagev2/workloadhistory/internal/store/postgres"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	instance DataStore
	once     sync.Once
)

func initialize() {
	instance = New(postgres.New(globaldb.GetPostgres()))
}

// Singleton returns nil when features.ImageWorkloadHistory is disabled.
func Singleton() DataStore {
	if !features.ImageWorkloadHistory.Enabled() {
		return nil
	}
	once.Do(initialize)
	return instance
}
