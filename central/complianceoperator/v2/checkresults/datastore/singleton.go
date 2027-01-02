package datastore

import (
	pgStore "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/store/postgres"
	"github.com/stackrox/rox/central/globaldb"
	"github.com/stackrox/rox/pkg/sync"
)

var (
	once sync.Once
	ds   DataStore
)

// Singleton returns the singleton datastore
func Singleton() DataStore {
	once.Do(func() {
		db := globaldb.GetPostgres()
		storage := pgStore.New(db)
		ds = New(storage, db)
	})
	return ds
}
