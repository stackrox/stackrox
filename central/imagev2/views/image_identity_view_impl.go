package views

import (
	"context"

	"github.com/stackrox/rox/central/views/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/paginated"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
)

const (
	defaultPageSize = int32(100)
)

var (
	imageIdentityQueryTimeout = env.PostgresLongStatementTimeout.DurationSetting()

	imageIdentityDefaultSort = []*v1.QuerySortOption{
		{Field: search.LastUpdatedTime.String(), Reversed: true},
		{Field: search.ImageID.String()},
	}

	_ ImageIdentityView = (*imageIdentityViewImpl)(nil)
)

type imageIdentityViewImpl struct {
	db postgres.DB
}

// NewImageIdentityView returns a view that lists image identity fields.
func NewImageIdentityView(db postgres.DB) ImageIdentityView {
	return &imageIdentityViewImpl{db: db}
}

func (v *imageIdentityViewImpl) List(ctx context.Context, query *v1.Query) ([]*ImageIdentityResponse, error) {
	if err := common.ValidateQuery(query); err != nil {
		return nil, err
	}

	query = withImageIdentitySelects(query)

	queryCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, imageIdentityQueryTimeout)
	defer cancel()

	results := make([]*ImageIdentityResponse, 0, paginated.GetLimit(query.GetPagination().GetLimit(), defaultPageSize))
	err := pgSearch.RunSelectRequestForSchemaFn(queryCtx, v.db, schema.ImagesV2Schema, query, func(row *ImageIdentityResponse) error {
		results = append(results, row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func withImageIdentitySelects(query *v1.Query) *v1.Query {
	cloned := query.CloneVT()
	cloned.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ImageID).Proto(),
		search.NewQuerySelect(search.ImageName).Proto(),
		search.NewQuerySelect(search.ImageSHA).Proto(),
	}
	cloned.GroupBy = &v1.QueryGroupBy{
		Fields: []string{search.ImageID.String()},
	}
	if len(cloned.GetPagination().GetSortOptions()) == 0 {
		if cloned.GetPagination() == nil {
			cloned.Pagination = &v1.QueryPagination{}
		}
		cloned.Pagination.SortOptions = append([]*v1.QuerySortOption{}, imageIdentityDefaultSort...)
	}
	return cloned
}
