//go:build sql_integration

package resolvers

import (
	"testing"

	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/central/views/images"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/postgres/pgtest"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	pgsearch "github.com/stackrox/rox/pkg/search/postgres"
	"github.com/stackrox/rox/pkg/search/scoped"
	"github.com/stackrox/rox/pkg/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestInactiveImages(t *testing.T) {
	if !features.FlattenImageData.Enabled() {
		t.Skip("requires flattened image schema")
	}
	ctx := sac.WithAllAccess(t.Context())
	db := pgtest.ForT(t)

	for _, id := range []string{"active", "inactive", "no-scan"} {
		serialized, err := (&storage.ImageV2{Id: id}).MarshalVT()
		require.NoError(t, err)
		_, err = db.Exec(ctx, "INSERT INTO images_v2 (id, serialized, riskscore) VALUES ($1, $2, 0)", id, serialized)
		require.NoError(t, err)
	}
	_, err := db.Exec(ctx, "INSERT INTO image_cves_v2 (id, cvebaseinfo_cve, imageidv2, state) VALUES ('a', 'shared', 'active', 0), ('b', 'shared', 'inactive', 0), ('c', 'only-active', 'active', 0), ('d', 'only-inactive', 'inactive', 0)")
	require.NoError(t, err)
	cluster, deployment, ns := uuid.NewV4().String(), uuid.NewV4().String(), uuid.NewV4().String()
	_, err = db.Exec(ctx, "INSERT INTO namespaces (id, name, clusterid) VALUES ($1, 'payments', $2)", ns, cluster)
	require.NoError(t, err)
	_, err = db.Exec(ctx, "INSERT INTO deployments (id, clusterid, namespace, namespaceid, platformcomponent) VALUES ($1, $2, 'payments', $3, NULL)", deployment, cluster, ns)
	require.NoError(t, err)
	_, err = db.Exec(ctx, "INSERT INTO deployments_containers (deployments_id, idx, image_idv2) VALUES ($1, 0, 'active'), ($1, 1, 'active'), ($1, 2, NULL), ($1, 3, 'unresolved')", deployment)
	require.NoError(t, err)

	q, err := (RawQuery{InactiveImages: new(true)}).AsV1QueryOrEmpty()
	require.NoError(t, err)
	// A user with unrestricted Image read access can see the inactive images
	// even if they have no Deployment permission.
	ctrl := gomock.NewController(t)
	_, graph := SetupTestResolver(t, CreateTestImageV2Datastore(t, db, ctrl), images.NewImageView(db), imagecve.NewCVEView(db))
	imagesOnly := sac.WithGlobalAccessScopeChecker(contextWithImagePerm(t, ctrl), sac.TestScopeCheckerCoreFromFullScopeMap(t, sac.TestScopeMap{
		storage.Access_READ_ACCESS: {resources.Image.Resource: {Included: true}},
	}))
	const query = `query($inactive: Boolean) {
        images: imageV2s(query: "Vulnerability State:OBSERVED", inactiveImages: $inactive) { id }
        imageCount(inactiveImages: $inactive)
        imageCVECount(inactiveImages: $inactive)
        shared: imageCVE(cve: "shared", inactiveImages: $inactive) { affectedImageCount }
        page: imageCVEs(inactiveImages: $inactive, pagination: { limit: 1, offset: 1, sortOption: {field: "CVE"} }) { cve }
    }`
	response := graph.Exec(imagesOnly, query, "", map[string]interface{}{"inactive": true})
	require.Empty(t, response.Errors)
	require.JSONEq(t, `{"images":[{"id":"inactive"}],"imageCount":2,"imageCVECount":2,"shared":{"affectedImageCount":1},"page":[{"cve":"shared"}]}`, string(response.Data))
	for name, vars := range map[string]map[string]interface{}{"omitted": nil, "false": {"inactive": false}} {
		t.Run(name, func(t *testing.T) {
			response := graph.Exec(imagesOnly, `query($inactive: Boolean) {
            imageCount(inactiveImages: $inactive)
            imageCVECount(inactiveImages: $inactive)
            shared: imageCVE(cve: "shared", inactiveImages: $inactive) { affectedImageCount }
        }`, "", vars)
			require.Empty(t, response.Errors)
			require.JSONEq(t, `{"imageCount":3,"imageCVECount":3,"shared":{"affectedImageCount":2}}`, string(response.Data))
		})
	}
	count, err := pgsearch.RunCountRequestForSchema(ctx, schema.DeploymentsSchema, q.CloneVT(), db)
	require.NoError(t, err)
	require.Zero(t, count)

	count, err = pgsearch.RunCountRequestForSchema(ctx, schema.NamespacesSchema, search.EmptyQuery(), db)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	count, err = pgsearch.RunCountRequestForSchema(ctx, schema.NamespacesSchema, q.CloneVT(), db)
	require.NoError(t, err)
	require.Zero(t, count)

	// A nullable image field requests a LEFT JOIN from deployments to images.
	// Containers without a stored image still cannot match the inactive filter.
	nullable, err := search.ParseQuery("Image OS:-")
	require.NoError(t, err)
	count, err = pgsearch.RunCountRequestForSchema(ctx, schema.DeploymentsSchema, search.ConjunctionQuery(q.CloneVT(), nullable), db)
	require.NoError(t, err)
	require.Zero(t, count)

	active := search.NewQueryBuilder().AddBools(search.InactiveImage, false).ProtoQuery()
	count, err = pgsearch.RunCountRequestForSchema(ctx, schema.ImagesV2Schema, active, db)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	page := q.CloneVT()
	page.Selects = []*v1.QuerySelect{search.NewQuerySelect(search.ImageID).Proto()}
	page.Pagination = search.NewPagination().Limit(1).Offset(1).AddSortOption(search.NewSortOption(search.ImageID)).Proto()
	var ids []string
	err = pgsearch.RunSelectRequestForSchemaFn(ctx, db, schema.ImagesV2Schema, page, func(row *struct {
		ID string `db:"image_id"`
	}) error {
		ids = append(ids, row.ID)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"no-scan"}, ids)

	for image, want := range map[string]int{"inactive": 2, "active": 0, "no-scan": 0} {
		scopedCtx := scoped.Context(ctx, scoped.Scope{Level: v1.SearchCategory_IMAGES_V2, IDs: []string{image}})
		count, err := pgsearch.RunDistinctCountForSchema(scopedCtx, db, schema.ImageCvesV2Schema, q, search.CVE)
		require.NoError(t, err)
		require.Equal(t, want, count, image)
	}
	restricted := sac.WithGlobalAccessScopeChecker(t.Context(), sac.TestScopeCheckerCoreFromFullScopeMap(t, sac.TestScopeMap{
		storage.Access_READ_ACCESS: {resources.Image.Resource: {Clusters: map[string]*sac.TestClusterScope{cluster: {Namespaces: []string{"payments"}}}}},
	}))
	count, err = pgsearch.RunDistinctCountForSchema(restricted, db, schema.ImagesV2Schema, q, search.ImageID)
	require.NoError(t, err)
	require.Zero(t, count)
}
