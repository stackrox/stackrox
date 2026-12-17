package workloadhistory

import (
	"context"

	postgresStore "github.com/stackrox/rox/central/imagev2/workloadhistory/internal/store/postgres"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/search"
)

type datastoreImpl struct {
	storage postgresStore.Store
}

func (ds *datastoreImpl) Insert(ctx context.Context, entries ...*storage.ImageWorkloadHistory) error {
	if len(entries) == 0 {
		return nil
	}
	return ds.storage.UpsertMany(ctx, entries)
}

// GetByImageIDs returns the recorded history for the given image IDs, grouped by image ID. Entries for each returned image ID are reverse sorted by RemovedAt timestamp
func (ds *datastoreImpl) GetByImageIDs(ctx context.Context, imageIDs []string) (map[string][]*storage.ImageWorkloadHistory, error) {
	if len(imageIDs) == 0 {
		return nil, nil
	}
	q := search.NewQueryBuilder().
		AddExactMatches(search.HistoryImageID, imageIDs...).
		ProtoQuery()

	out := make(map[string][]*storage.ImageWorkloadHistory, len(imageIDs))
	err := ds.storage.WalkByQuery(ctx, q, func(entry *storage.ImageWorkloadHistory) error {
		out[entry.GetImageIdV2()] = append(out[entry.GetImageIdV2()], entry)
		return nil
	})
	return out, err
}

// GetByImageID returns the recorded history for the given image ID. Entries are reverse sorted by RemovedAt timestamp
func (ds *datastoreImpl) GetByImageID(ctx context.Context, imageID string) ([]*storage.ImageWorkloadHistory, error) {
	q := search.NewQueryBuilder().
		AddExactMatches(search.HistoryImageID, imageID).
		ProtoQuery()

	var out []*storage.ImageWorkloadHistory
	err := ds.storage.WalkByQuery(ctx, q, func(entry *storage.ImageWorkloadHistory) error {
		out = append(out, entry)
		return nil
	})
	return out, err
}
