package workloadhistory

import (
	"context"

	postgresStore "github.com/stackrox/rox/central/imagev2/workloadhistory/internal/store/postgres"
	"github.com/stackrox/rox/generated/storage"
)

// DataStore stores and retrieves deployment image history entries.
//
//go:generate mockgen-wrapper
type DataStore interface {
	Insert(ctx context.Context, entries ...*storage.ImageDeploymentHistory) error

	// GetByImageIDs returns the recorded history for the given image IDs, grouped by image ID. Entries for each returned image ID are reverse sorted by RemovedAt timestamp
	GetByImageIDs(ctx context.Context, imageIDs []string) (map[string][]*storage.ImageDeploymentHistory, error)

	// GetByImageID returns the recorded history for the given image ID. Entries are reverse sorted by RemovedAt timestamp
	GetByImageID(ctx context.Context, imageID string) ([]*storage.ImageDeploymentHistory, error)
}

// New returns a new, ready-to-use DataStore.
func New(s postgresStore.Store) DataStore {
	return &datastoreImpl{
		storage: s,
	}
}
