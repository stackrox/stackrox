package workloadhistory

import (
	"context"
	"time"

	"github.com/stackrox/rox/central/globaldb"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/sync"
)

// Record holds the last known Kubernetes workload context for an image.
type Record struct {
	ImageIDV2    string
	WorkloadName string
	WorkloadID   string
	WorkloadType string
	Namespace    string
	Cluster      string
	RemovedAt    time.Time
}

// DataStore persists and retrieves the last known workload per image.
//
//go:generate mockgen-wrapper
type DataStore interface {
	Upsert(ctx context.Context, records ...Record) error
	GetByImageIDs(ctx context.Context, imageIDs []string) (map[string]Record, error)
	GetByImageID(ctx context.Context, imageID string) (Record, bool, error)
}

var (
	instance DataStore
	once     sync.Once
)

// New returns a DataStore backed by the given Postgres pool.
func New(pool postgres.DB) DataStore {
	return &datastoreImpl{db: pool}
}

// Singleton returns nil when workload history or flattened image data is disabled.
func Singleton() DataStore {
	if !features.ImageWorkloadHistory.Enabled() || !features.FlattenImageData.Enabled() {
		return nil
	}
	once.Do(func() {
		instance = New(globaldb.GetPostgres())
	})
	return instance
}
