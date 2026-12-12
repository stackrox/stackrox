package deploymenthistory

import (
	"context"

	postgresStore "github.com/stackrox/rox/central/imagev2/deploymenthistory/internal/store/postgres"
	"github.com/stackrox/rox/generated/storage"
)

// DataStore stores and retrieves deployment image history entries.
//
//go:generate mockgen-wrapper
type DataStore interface {
	Insert(ctx context.Context, entries ...*storage.ImageDeploymentHistory) error
	GetByImageIDs(ctx context.Context, imageIDs []string) (map[string][]*storage.ImageDeploymentHistory, error)
	GetByImageID(ctx context.Context, imageID string, limit int) ([]*storage.ImageDeploymentHistory, error)
}

// New returns a new, ready-to-use DataStore.
func New(s postgresStore.Store) DataStore {
	return &datastoreImpl{
		storage: s,
	}
}
