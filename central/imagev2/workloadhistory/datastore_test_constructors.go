package workloadhistory

import (
	"testing"

	postgresStore "github.com/stackrox/rox/central/imagev2/workloadhistory/internal/store/postgres"
	"github.com/stackrox/rox/pkg/postgres"
)

// GetTestPostgresDataStore returns a deployment image history datastore for testing.
func GetTestPostgresDataStore(_ testing.TB, pool postgres.DB) DataStore {
	return New(postgresStore.New(pool))
}
