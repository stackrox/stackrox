package resolvers

import (
	"context"
	"time"

	"github.com/graph-gophers/graphql-go"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/graphql/resolvers/inputtypes"
	"github.com/stackrox/rox/central/metrics"
	"github.com/stackrox/rox/central/views"
	"github.com/stackrox/rox/central/views/imagecve"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	pkgMetrics "github.com/stackrox/rox/pkg/metrics"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/paginated"
	"github.com/stackrox/rox/pkg/utils"
)

const (
	maxDeployments = 1000
	maxImages      = 1000
)

func init() {
	schema := getBuilder()
	utils.Must(
		// NOTE: This list is and should remain alphabetically ordered
		schema.AddType("ImageCVECore",
			[]string{
				"affectedImageCount: Int!",
				"affectedImageCountBySeverity: ResourceCountByCVESeverity!",
				"cve: String!",
				"deployments(pagination: Pagination): [Deployment!]!",
				"distroTuples: [ImageVulnerability!]!",
				"firstDiscoveredInSystem: Time",
				"exceptionCount(requestStatus: [String]): Int!",
				"images(pagination: Pagination): [Image!]!",
				"publishedOn: Time",
				"risk: ImageCVERisk!",
				"topCVSS: Float!",
				"topNvdCVSS: Float",
			}),
		schema.AddType("ImageCVERisk", []string{
			"epssProbability: Float",
			"hasKnownExploit: Boolean!",
			"hasKnownRansomwareCampaign: Boolean!",
		}),
		schema.AddQuery("imageCVECount(query: String): Int!"),
		schema.AddQuery("imageCVEs(query: String, pagination: Pagination): [ImageCVECore!]!"),
		// The inventory fields use subfieldScopeQuery. Risk is CVE-wide within the caller's image access.
		schema.AddQuery("imageCVE(cve: String, subfieldScopeQuery: String): ImageCVECore"),
	)
}

type imageCVECoreResolver struct {
	ctx  context.Context
	root *Resolver
	data imagecve.CveCore

	subFieldQuery    *v1.Query
	risk             imagecve.Risk
	prefetchedTuples []ImageVulnerabilityResolver
}

func (resolver *Resolver) wrapImageCVECoreWithContext(ctx context.Context, value imagecve.CveCore, err error) (*imageCVECoreResolver, error) {
	if err != nil || value == nil {
		return nil, err
	}
	return &imageCVECoreResolver{ctx: ctx, root: resolver, data: value}, nil
}

func (resolver *Resolver) wrapImageCVECoresWithContext(ctx context.Context, values []imagecve.CveCore, err error) ([]*imageCVECoreResolver, error) {
	if err != nil || len(values) == 0 {
		return nil, err
	}
	output := make([]*imageCVECoreResolver, len(values))
	for i, v := range values {
		output[i] = &imageCVECoreResolver{ctx: ctx, root: resolver, data: v}
	}
	return output, nil
}

// ImageCVECount returns the count of image cves satisfying the specified query.
// Note: Client must explicitly pass observed/deferred CVEs.
func (resolver *Resolver) ImageCVECount(ctx context.Context, q RawQuery) (int32, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.Root, "ImageCVEs")

	if err := readImages(ctx); err != nil {
		return 0, err
	}
	query, err := q.AsV1QueryOrEmpty()
	if err != nil {
		return 0, err
	}

	count, err := resolver.ImageCVEView.Count(ctx, query)
	if err != nil {
		return 0, err
	}
	return int32(count), nil
}

// ImageCVEs returns graphQL resolver for image cves satisfying the specified query.
// Note: Client must explicitly pass observed/deferred CVEs.
func (resolver *Resolver) ImageCVEs(ctx context.Context, q PaginatedQuery) ([]*imageCVECoreResolver, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.Root, "ImageCVEs")

	if err := readImages(ctx); err != nil {
		return nil, err
	}
	query, err := q.AsV1QueryOrEmpty()
	if err != nil {
		return nil, err
	}

	cves, err := resolver.ImageCVEView.Get(ctx, query, views.ReadOptions{})
	if err != nil {
		return nil, err
	}

	ret, err := resolver.wrapImageCVECoresWithContext(ctx, cves, err)
	if err != nil {
		return nil, err
	}
	for _, r := range ret {
		r.subFieldQuery = query
	}
	if graphql.HasSelectedField(ctx, "risk") {
		if err := resolver.loadImageCVERisk(ctx, ret); err != nil {
			return nil, err
		}
	}

	return ret, nil
}

// Only the returned CVE names restrict risk. The view enforces the caller's image access.
func (resolver *Resolver) loadImageCVERisk(ctx context.Context, rows []*imageCVECoreResolver) error {
	if len(rows) == 0 {
		return nil
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.data.GetCVE())
	}
	risk, err := resolver.ImageCVEView.GetRisk(ctx, names)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if r := risk[row.data.GetCVE()]; r != nil {
			row.risk = *r
		}
	}
	return nil
}

func (resolver *imageCVECoreResolver) Risk() *imagecve.Risk {
	return &resolver.risk
}

func (resolver *imageCVECoreResolver) AffectedImageCount(_ context.Context) int32 {
	return int32(resolver.data.GetAffectedImageCount())
}

func (resolver *imageCVECoreResolver) AffectedImageCountBySeverity(ctx context.Context) (*resourceCountBySeverityResolver, error) {
	return resolver.root.wrapResourceCountByCVESeverityWithContext(ctx, resolver.data.GetImagesBySeverity(), nil)
}

func (resolver *imageCVECoreResolver) CVE(_ context.Context) string {
	return resolver.data.GetCVE()
}

func (resolver *imageCVECoreResolver) Deployments(ctx context.Context, args struct{ Pagination *inputtypes.Pagination }) ([]*deploymentResolver, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.ImageCVECore, "Deployments")

	if err := readDeployments(ctx); err != nil {
		return nil, err
	}

	// Get full query for deployments
	query := search.NewQueryBuilder().AddExactMatches(search.CVE, resolver.data.GetCVE()).ProtoQuery()
	if resolver.subFieldQuery != nil {
		query = search.ConjunctionQuery(query, resolver.subFieldQuery)
	}
	if args.Pagination != nil {
		paginated.FillPagination(query, args.Pagination.AsV1Pagination(), maxDeployments)
	}

	// ROX-17254: Because of the incompatibility between
	// the data model and search framework, run the query through on CVE datastore through SQF.
	deploymentIDs, err := resolver.root.ImageCVEView.GetDeploymentIDs(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(deploymentIDs) == 0 {
		return nil, nil
	}

	depQ := search.NewQueryBuilder().AddExactMatches(search.DeploymentID, deploymentIDs...).Query()
	return resolver.root.Deployments(ctx, PaginatedQuery{
		Query:      new(depQ),
		Pagination: args.Pagination,
	})
}

func (resolver *imageCVECoreResolver) DistroTuples(ctx context.Context) ([]ImageVulnerabilityResolver, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.ImageCVECore, "DistroTuples")

	if resolver.prefetchedTuples != nil {
		return resolver.prefetchedTuples, nil
	}
	query := occurrenceQueryWithScope(resolver.data.GetCVE(), resolver.subFieldQuery)
	occurrences, err := resolver.root.ImageCVEView.GetDistroOccurrences(ctx, query)
	if err != nil {
		return nil, err
	}
	return resolver.wrapDistroTuples(ctx, occurrences), nil
}

func (resolver *imageCVECoreResolver) wrapDistroTuples(ctx context.Context, occurrences []imagecve.DistroOccurrence) []ImageVulnerabilityResolver {
	reps := distinctDistroTuples(occurrences)
	ret := make([]ImageVulnerabilityResolver, 0, len(reps))
	for _, rep := range reps {
		ret = append(ret, &imageCVEV2Resolver{
			ctx: ctx, root: resolver.root, data: rep.Vuln, operatingSystem: new(rep.OperatingSystem),
		})
	}
	return ret
}

func (resolver *imageCVECoreResolver) FirstDiscoveredInSystem(_ context.Context) *graphql.Time {
	ts := resolver.data.GetFirstDiscoveredInSystem()
	if ts == nil {
		return nil
	}
	return &graphql.Time{
		Time: *ts,
	}
}

func (resolver *imageCVECoreResolver) PublishedOn(_ context.Context) *graphql.Time {
	ts := resolver.data.GetPublishDate()
	if ts == nil {
		return nil
	}
	return &graphql.Time{
		Time: *ts,
	}
}

func (resolver *imageCVECoreResolver) ExceptionCount(ctx context.Context, args struct{ RequestStatus *[]*string }) (int32, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.ImageCVEs, "ExceptionCount")

	if resolver.ctx == nil {
		resolver.ctx = ctx
	}

	var requestStatusArr []string
	if args.RequestStatus != nil {
		for _, status := range *args.RequestStatus {
			if status != nil {
				requestStatusArr = append(requestStatusArr, *status)
			}
		}
	}
	filters := exceptionQueryFilters{
		cves:          []string{resolver.data.GetCVE()},
		requestStates: requestStatusArr,
	}
	q, err := unExpiredExceptionQuery(resolver.ctx, filters)
	if err != nil {
		return 0, err
	}

	count, err := resolver.root.vulnReqStore.Count(ctx, q)
	if err != nil {
		if errors.Is(err, errox.NotAuthorized) {
			return 0, nil
		}
		return 0, err
	}
	return int32(count), nil
}

func (resolver *imageCVECoreResolver) Images(ctx context.Context, args struct{ Pagination *inputtypes.Pagination }) ([]ImageResolver, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.ImageCVECore, "Images")

	if err := readImages(ctx); err != nil {
		return nil, err
	}

	// Get full query for deployments
	query := search.NewQueryBuilder().AddExactMatches(search.CVE, resolver.data.GetCVE()).ProtoQuery()
	if resolver.subFieldQuery != nil {
		query = search.ConjunctionQuery(query, resolver.subFieldQuery)
	}
	if args.Pagination != nil {
		paginated.FillPagination(query, args.Pagination.AsV1Pagination(), maxImages)
	}

	// ROX-17254: Because of the incompatibility between
	// the data model and search framework, run the query through on CVE datastore through SQF.
	imageIDs, err := resolver.root.ImageCVEView.GetImageIDs(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(imageIDs) == 0 {
		return nil, nil
	}

	var searchField search.FieldLabel
	if features.FlattenImageData.Enabled() {
		searchField = search.ImageID
	} else {
		searchField = search.ImageSHA
	}
	imageQ := search.NewQueryBuilder().AddExactMatches(searchField, imageIDs...).Query()
	return resolver.root.Images(ctx, PaginatedQuery{
		Query:      new(imageQ),
		Pagination: args.Pagination,
	})
}

func (resolver *imageCVECoreResolver) TopCVSS(_ context.Context) float64 {
	return float64(resolver.data.GetTopCVSS())
}

func (resolver *imageCVECoreResolver) TopNVDCVSS(_ context.Context) *float64 {
	return nullableCVSS(resolver.data.GetTopNVDCVSS())
}

// ImageCVE returns graphQL resolver for specified image cve.
func (resolver *Resolver) ImageCVE(ctx context.Context, args struct {
	Cve                *string
	SubfieldScopeQuery *string
}) (*imageCVECoreResolver, error) {
	defer metrics.SetGraphQLOperationDurationTime(time.Now(), pkgMetrics.Root, "ImageCVEMetadata")

	if err := readImages(ctx); err != nil {
		return nil, err
	}
	if args.Cve == nil {
		return nil, errors.New("cve variable must be set")
	}

	query := search.NewQueryBuilder().AddExactMatches(search.CVE, *args.Cve).ProtoQuery()
	if args.SubfieldScopeQuery != nil {
		rQuery := RawQuery{
			Query: args.SubfieldScopeQuery,
		}
		filterQuery, err := rQuery.AsV1QueryOrEmpty()
		if err != nil {
			return nil, err
		}
		query = search.ConjunctionQuery(query, filterQuery)
	}

	cves, err := resolver.ImageCVEView.Get(ctx, query, views.ReadOptions{})
	if err != nil || len(cves) == 0 {
		return nil, err
	}
	if len(cves) > 1 {
		utils.Should(errors.Errorf("Retrieved multiple rows when only one row is expected for CVE=%s query", *args.Cve))
		return nil, err
	}
	ret, err := resolver.wrapImageCVECoreWithContext(ctx, cves[0], err)
	if err != nil {
		return nil, err
	}
	ret.subFieldQuery = query
	if graphql.HasSelectedField(ctx, "risk") {
		if args.SubfieldScopeQuery == nil && graphql.HasSelectedField(ctx, "distroTuples") {
			// The detail header needs both fields from the same unfiltered occurrences.
			rows, err := resolver.ImageCVEView.GetDistroOccurrences(ctx, query)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				ret.risk.Include(row.Vuln.GetCveBaseInfo())
			}
			ret.prefetchedTuples = ret.wrapDistroTuples(ctx, rows)
		} else if err := resolver.loadImageCVERisk(ctx, []*imageCVECoreResolver{ret}); err != nil {
			return nil, err
		}
	}
	return ret, nil
}
