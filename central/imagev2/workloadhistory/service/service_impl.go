package service

import (
	"context"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/pkg/errors"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	imageV2Views "github.com/stackrox/rox/central/imagev2/views"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	workloadHistoryDS "github.com/stackrox/rox/central/imagev2/workloadhistory/datastore"
	v1 "github.com/stackrox/rox/generated/api/v1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/perrpc"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/paginated"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultPageSize = int32(100)
	maxPageSize     = int32(5000)
)

var authorizer = perrpc.FromMap(map[authz.Authorizer][]string{
	user.With(
		permissions.View(resources.Deployment),
		permissions.View(resources.Image),
	): {
		v2.ImageWorkloadHistoryService_ListImageWorkloadHistory_FullMethodName,
		v2.ImageWorkloadHistoryService_GetImageWorkloadHistory_FullMethodName,
	},
})

type serviceImpl struct {
	v2.UnimplementedImageWorkloadHistoryServiceServer

	imageDS              imageV2DS.DataStore
	imageWorkloadHistory workloadHistoryDS.DataStore
	imageView            imageV2Views.ImageIdentityView
}

// New returns a new image workload history service.
func newService(
	imageDS imageV2DS.DataStore,
	imageWorkloadHistory workloadHistoryDS.DataStore,
	imageView imageV2Views.ImageIdentityView,
) Service {
	return &serviceImpl{
		imageDS:              imageDS,
		imageWorkloadHistory: imageWorkloadHistory,
		imageView:            imageView,
	}
}

// RegisterServiceServer registers this service with the given gRPC server.
func (s *serviceImpl) RegisterServiceServer(grpcServer *grpc.Server) {
	v2.RegisterImageWorkloadHistoryServiceServer(grpcServer, s)
}

// RegisterServiceHandler registers this service with the given gRPC gateway endpoint.
func (s *serviceImpl) RegisterServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *grpc.ClientConn) error {
	return v2.RegisterImageWorkloadHistoryServiceHandler(ctx, mux, conn)
}

// AuthFuncOverride specifies the auth criteria for this API.
func (s *serviceImpl) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	return ctx, authorizer.Authorized(ctx, fullMethodName)
}

// ListImageWorkloadHistory returns a page of images with their recorded workload history.
func (s *serviceImpl) ListImageWorkloadHistory(ctx context.Context, req *v2.ListImageWorkloadHistoryRequest) (*v2.ListImageWorkloadHistoryResponse, error) {
	if err := requireUnrestrictedDeploymentAndImageAccess(ctx); err != nil {
		return nil, err
	}

	query, err := search.ParseQuery(req.GetQuery().GetQuery(), search.MatchAllIfEmpty())
	if err != nil {
		return nil, errors.Wrap(err, "parsing input query")
	}
	applyPagination(query, req.GetQuery().GetPagination())
	if req.GetInactiveImagesOnly() {
		query = withInactiveImagesOnly(query)
	}

	rows, err := s.imageView.List(ctx, query)
	if err != nil {
		return nil, err
	}

	imageIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		imageIDs = append(imageIDs, row.ImageID)
	}
	historyByImageID, err := s.imageWorkloadHistory.GetByImageIDs(ctx, imageIDs)
	if err != nil {
		return nil, err
	}

	images := make([]*v2.ImageWorkloadHistory, 0, len(rows))
	for _, row := range rows {
		images = append(images, &v2.ImageWorkloadHistory{
			Id:      row.ImageID,
			Digest:  row.ImageSHA,
			Name:    row.ImageName,
			History: convertWorkloadHistory(historyByImageID[row.ImageID], workloadhistory.HistoricalWorkloadsPerImage),
		})
	}
	return &v2.ListImageWorkloadHistoryResponse{Images: images}, nil
}

// GetImageWorkloadHistory returns one image with its newest recorded workload history.
func (s *serviceImpl) GetImageWorkloadHistory(ctx context.Context, req *v2.GetImageWorkloadHistoryRequest) (*v2.ImageWorkloadHistory, error) {
	if err := requireUnrestrictedDeploymentAndImageAccess(ctx); err != nil {
		return nil, err
	}

	image, exists, err := s.imageDS.GetImage(ctx, req.GetImageId())
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, status.Errorf(codes.NotFound, "image %q not found", req.GetImageId())
	}

	entries, err := s.imageWorkloadHistory.GetByImageID(ctx, req.GetImageId())
	if err != nil {
		return nil, err
	}
	return &v2.ImageWorkloadHistory{
		Id:      image.GetId(),
		Digest:  image.GetDigest(),
		Name:    image.GetName().GetFullName(),
		History: convertWorkloadHistory(entries, workloadhistory.HistoricalWorkloadsPerImage),
	}, nil
}

func applyPagination(query *v1.Query, pagination *v2.Pagination) {
	limit := pagination.GetLimit()
	if limit == 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	paginated.FillPaginationV2(query, &v2.Pagination{
		Limit:       limit,
		Offset:      pagination.GetOffset(),
		SortOption:  pagination.GetSortOption(),
		SortOptions: pagination.GetSortOptions(),
	}, maxPageSize)
}

func withInactiveImagesOnly(query *v1.Query) *v1.Query {
	// TODO(ROX-40433): Replace this left-join filter with a NOT EXISTS subquery once the search framework
	// supports it. The left join is correct but slower on large tables.
	inactive := search.NewQueryBuilder().AddNullField(search.DeploymentContainerName).ProtoQuery()
	combined := search.ConjunctionQuery(query, inactive)
	combined.Pagination = query.GetPagination()
	return combined
}

func requireUnrestrictedDeploymentAndImageAccess(ctx context.Context) error {
	for _, resource := range []permissions.ResourceMetadata{resources.Deployment, resources.Image} {
		allowed, err := sac.ForResource(resource).ReadAllowed(ctx)
		if err != nil {
			return err
		}
		if !allowed {
			return sac.ErrResourceAccessDenied
		}
	}
	return nil
}

func convertWorkloadHistory(entries []*storage.ImageWorkloadHistory, limit int) []*v2.WorkloadHistory {
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	history := make([]*v2.WorkloadHistory, 0, len(entries))
	for _, entry := range entries {
		history = append(history, &v2.WorkloadHistory{
			WorkloadName: entry.GetWorkloadName(),
			WorkloadId:   entry.GetWorkloadId(),
			WorkloadType: entry.GetWorkloadType(),
			Namespace:    entry.GetNamespace(),
			Cluster:      entry.GetCluster(),
			RemovedAt:    entry.GetRemovedAt(),
		})
	}
	return history
}
