package deploymenthistory

import (
	"context"

	postgresStore "github.com/stackrox/rox/central/imagev2/deploymenthistory/internal/store/postgres"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/search"
)

type datastoreImpl struct {
	storage postgresStore.Store
}

func (ds *datastoreImpl) Insert(ctx context.Context, entries ...*storage.ImageDeploymentHistory) error {
	if !features.ImageDeploymentHistory.Enabled() || len(entries) == 0 {
		return nil
	}
	return ds.storage.UpsertMany(ctx, entries)
}

func (ds *datastoreImpl) GetByImageIDs(ctx context.Context, imageIDs []string) (map[string][]*storage.ImageDeploymentHistory, error) {
	if !features.ImageDeploymentHistory.Enabled() || len(imageIDs) == 0 {
		return nil, nil
	}
	q := search.NewQueryBuilder().
		AddExactMatches(search.HistoryImageID, imageIDs...).
		ProtoQuery()
	// No explicit sort: the generated store defaults to History Removed At DESC.

	out := make(map[string][]*storage.ImageDeploymentHistory, len(imageIDs))
	err := ds.storage.WalkByQuery(ctx, q, func(entry *storage.ImageDeploymentHistory) error {
		out[entry.GetImageIdV2()] = append(out[entry.GetImageIdV2()], entry)
		return nil
	})
	return out, err
}

func (ds *datastoreImpl) GetByImageID(ctx context.Context, imageID string, limit int) ([]*storage.ImageDeploymentHistory, error) {
	if !features.ImageDeploymentHistory.Enabled() {
		return nil, nil
	}
	q := search.NewQueryBuilder().
		AddExactMatches(search.HistoryImageID, imageID).
		ProtoQuery()
	if limit > 0 {
		q.Pagination = &v1.QueryPagination{Limit: int32(limit)}
	}

	var out []*storage.ImageDeploymentHistory
	err := ds.storage.WalkByQuery(ctx, q, func(entry *storage.ImageDeploymentHistory) error {
		out = append(out, entry)
		return nil
	})
	return out, err
}
