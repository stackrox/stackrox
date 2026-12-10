package postgres

import (
	"strings"
	"testing"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/postgres/walker"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/postgres/aggregatefunc"
	"github.com/stretchr/testify/require"
)

func TestInactiveImagesSQL(t *testing.T) {
	if !features.FlattenImageData.Enabled() {
		t.Skip("requires flattened image schema")
	}
	for name, test := range map[string]struct {
		schema *walker.Schema
		count  search.FieldLabel
	}{
		"image count": {schema.ImagesV2Schema, search.ImageID},
		"CVE count":   {schema.ImageCvesV2Schema, search.CVE},
	} {
		t.Run(name, func(t *testing.T) {
			state, err := search.ParseQuery("Vulnerability State:OBSERVED")
			require.NoError(t, err)
			q := search.ConjunctionQuery(state, search.NewQueryBuilder().AddBools(search.InactiveImage, true).ProtoQuery())
			q.Selects = []*v1.QuerySelect{search.NewQuerySelect(test.count).Distinct().AggrFunc(aggregatefunc.Count).Proto()}
			compiled, err := standardizeSelectQueryAndPopulatePath(sac.WithAllAccess(t.Context()), q, test.schema, SELECT, nil)
			require.NoError(t, err)
			require.NotNil(t, compiled)
			sql := strings.ToLower(compiled.AsSQL())
			t.Log(sql, compiled.Data)
			require.Contains(t, sql, "not exists (select 1 from deployments_containers as ref where ref.image_idv2 = images_v2.id)")
			require.NotContains(t, sql, "left join")
		})
	}
}

func TestInactiveImagePredicates(t *testing.T) {
	if !features.FlattenImageData.Enabled() {
		t.Skip("requires flattened image schema")
	}
	ctx := sac.WithAllAccess(t.Context())
	inner := search.NewQueryBuilder().AddBools(search.InactiveImage, true).AddSelectFields(search.NewQuerySelect(search.ImageID)).ProtoQuery()
	// A relationship filter is a predicate. The subquery can select the
	// stored image ID and apply that filter as part of its own WHERE clause.
	q := search.MatchFieldSubQuery(search.ImageID, v1.SearchCategory_IMAGES_V2, inner)
	compiled, err := standardizeQueryAndPopulatePath(ctx, q, schema.ImagesV2Schema, COUNT)
	require.NoError(t, err)
	require.NotNil(t, compiled)
	require.Contains(t, compiled.Where, "NOT EXISTS")

	for name, raw := range map[string]string{
		"invalid value":          "maybe",
		"missing value sentinel": "-",
	} {
		t.Run(name, func(t *testing.T) {
			q := search.NewQueryBuilder().AddStrings(search.InactiveImage, raw).ProtoQuery()
			_, err := standardizeQueryAndPopulatePath(ctx, q, schema.ImagesV2Schema, COUNT)
			require.Error(t, err)
		})
	}
}
