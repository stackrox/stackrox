package service

import (
	"context"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/globaldb"
	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	"github.com/stackrox/rox/central/views/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/perrpc"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/effectiveaccessscope"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/paginated"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
	"github.com/stackrox/rox/pkg/sync"
	googleGRPC "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultPageSize = int32(100)
	maxPageSize     = int32(5000)
)

var (
	queryTimeout = env.PostgresVMStatementTimeout.DurationSetting()

	defaultSortOptions = []*v1.QuerySortOption{
		{Field: search.LastUpdatedTime.String(), Reversed: true},
		{Field: search.ImageID.String()},
	}

	authorizer = perrpc.FromMap(map[authz.Authorizer][]string{
		user.With(
			permissions.View(resources.Namespace),
			permissions.View(resources.Cluster),
			permissions.View(resources.Deployment),
			permissions.View(resources.Image),
		): {
			v2.ImageWorkloadHistoryService_ListImageWorkloadHistory_FullMethodName,
			v2.ImageWorkloadHistoryService_GetImageWorkloadHistory_FullMethodName,
		},
	})

	once sync.Once
	svc  Service
)

// Service provides the gRPC and HTTP API for image workload history.
type Service interface {
	grpc.APIService
	AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error)
	v2.ImageWorkloadHistoryServiceServer
}

type imageRow struct {
	ImageID   string `db:"image_id"`
	ImageName string `db:"image"`
	ImageSHA  string `db:"image_sha"`
}

type imageListFunc func(ctx context.Context, query *v1.Query) ([]imageRow, error)

type serviceImpl struct {
	v2.UnimplementedImageWorkloadHistoryServiceServer

	imageDS              imageV2DS.DataStore
	imageWorkloadHistory workloadhistory.DataStore
	listImages           imageListFunc
}

// New returns a new Service instance.
func New(imageDS imageV2DS.DataStore, historyDS workloadhistory.DataStore, db postgres.DB) Service {
	return newWithListFunc(imageDS, historyDS, func(ctx context.Context, query *v1.Query) ([]imageRow, error) {
		return queryImagesV2(ctx, db, query)
	})
}

func newWithListFunc(imageDS imageV2DS.DataStore, historyDS workloadhistory.DataStore, listImages imageListFunc) Service {
	return &serviceImpl{
		imageDS:              imageDS,
		imageWorkloadHistory: historyDS,
		listImages:           listImages,
	}
}

// Singleton provides the instance of the Service interface to register.
func Singleton() Service {
	once.Do(func() {
		svc = New(imageV2DS.Singleton(), workloadhistory.Singleton(), globaldb.GetPostgres())
	})
	return svc
}

func (s *serviceImpl) RegisterServiceServer(grpcServer *googleGRPC.Server) {
	v2.RegisterImageWorkloadHistoryServiceServer(grpcServer, s)
}

func (s *serviceImpl) RegisterServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *googleGRPC.ClientConn) error {
	return v2.RegisterImageWorkloadHistoryServiceHandler(ctx, mux, conn)
}

func (s *serviceImpl) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	return ctx, authorizer.Authorized(ctx, fullMethodName)
}

func (s *serviceImpl) ListImageWorkloadHistory(ctx context.Context, req *v2.ListImageWorkloadHistoryRequest) (*v2.ListImageWorkloadHistoryResponse, error) {
	if err := requireUnrestrictedDeploymentAndImageAccess(ctx); err != nil {
		return nil, err
	}

	query, err := search.ParseQuery(req.GetQuery().GetQuery(), search.MatchAllIfEmpty())
	if err != nil {
		return nil, errors.Wrap(errox.InvalidArgs, err.Error())
	}
	applyPagination(query, req.GetQuery().GetPagination())
	if req.GetInactiveImagesOnly() {
		query = withInactiveImagesOnly(query)
	}

	rows, err := s.listImages(ctx, query)
	if err != nil {
		return nil, err
	}

	imageIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		imageIDs = append(imageIDs, row.ImageID)
	}
	recordsByImageID, err := s.imageWorkloadHistory.GetByImageIDs(ctx, imageIDs)
	if err != nil {
		return nil, err
	}

	images := make([]*v2.ImageWorkloadHistory, 0, len(rows))
	for _, row := range rows {
		var history []*v2.WorkloadHistory
		if rec, ok := recordsByImageID[row.ImageID]; ok {
			history = []*v2.WorkloadHistory{recordToProto(rec)}
		}
		images = append(images, &v2.ImageWorkloadHistory{
			Id:      row.ImageID,
			Digest:  row.ImageSHA,
			Name:    row.ImageName,
			History: history,
		})
	}
	return &v2.ListImageWorkloadHistoryResponse{Images: images}, nil
}

func (s *serviceImpl) GetImageWorkloadHistory(ctx context.Context, req *v2.GetImageWorkloadHistoryRequest) (*v2.ImageWorkloadHistory, error) {
	if err := requireUnrestrictedDeploymentAndImageAccess(ctx); err != nil {
		return nil, err
	}
	if req.GetImageId() == "" {
		return nil, errors.Wrap(errox.InvalidArgs, "image_id must be specified")
	}

	image, exists, err := s.imageDS.GetImage(ctx, req.GetImageId())
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, status.Errorf(codes.NotFound, "image %q not found", req.GetImageId())
	}

	rec, found, err := s.imageWorkloadHistory.GetByImageID(ctx, req.GetImageId())
	if err != nil {
		return nil, err
	}
	var history []*v2.WorkloadHistory
	if found {
		history = []*v2.WorkloadHistory{recordToProto(rec)}
	}
	return &v2.ImageWorkloadHistory{
		Id:      image.GetId(),
		Digest:  image.GetDigest(),
		Name:    image.GetName().GetFullName(),
		History: history,
	}, nil
}

func queryImagesV2(ctx context.Context, db postgres.DB, query *v1.Query) ([]imageRow, error) {
	if err := common.ValidateQuery(query); err != nil {
		return nil, err
	}
	q := query.CloneVT()
	q.Selects = []*v1.QuerySelect{
		search.NewQuerySelect(search.ImageID).Proto(),
		search.NewQuerySelect(search.ImageName).Proto(),
		search.NewQuerySelect(search.ImageSHA).Proto(),
	}
	q.GroupBy = &v1.QueryGroupBy{Fields: []string{search.ImageID.String()}}
	if len(q.GetPagination().GetSortOptions()) == 0 {
		if q.Pagination == nil {
			q.Pagination = &v1.QueryPagination{}
		}
		q.Pagination.SortOptions = append([]*v1.QuerySortOption{}, defaultSortOptions...)
	}

	queryCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, queryTimeout)
	defer cancel()

	ret := make([]imageRow, 0, paginated.GetLimit(q.GetPagination().GetLimit(), defaultPageSize))
	err := pgSearch.RunSelectRequestForSchemaFn(queryCtx, db, schema.ImagesV2Schema, q, func(r *imageRow) error {
		ret = append(ret, *r)
		return nil
	})
	return ret, err
}

func applyPagination(query *v1.Query, pagination *v2.Pagination) {
	limit := pagination.GetLimit()
	if limit <= 0 {
		limit = defaultPageSize
	}
	if limit > maxPageSize {
		limit = maxPageSize
	}
	offset := pagination.GetOffset()
	if offset < 0 {
		offset = 0
	}
	paginated.FillPaginationV2(query, &v2.Pagination{
		Limit:       limit,
		Offset:      offset,
		SortOption:  pagination.GetSortOption(),
		SortOptions: pagination.GetSortOptions(),
	}, maxPageSize)
}

func withInactiveImagesOnly(query *v1.Query) *v1.Query {
	deployedImageIDs := search.NewQueryBuilder().
		AddSelectFields(search.NewQuerySelect(search.ImageID)).
		ProtoQuery()
	deployedSubquery := search.MatchFieldSubQuery(search.ImageID, v1.SearchCategory_DEPLOYMENTS, deployedImageIDs)
	inactive := search.NewBooleanQuery(nil, &v1.DisjunctionQuery{
		Queries: []*v1.Query{deployedSubquery},
	})
	combined := search.ConjunctionQuery(query, inactive)
	combined.Pagination = query.GetPagination()
	return combined
}

func requireUnrestrictedDeploymentAndImageAccess(ctx context.Context) error {
	for _, resource := range []permissions.ResourceMetadata{resources.Deployment, resources.Image} {
		scope, err := sac.ForResource(resource).ScopeChecker(ctx, storage.Access_READ_ACCESS).EffectiveAccessScope(
			permissions.ResourceWithAccess{Resource: resource, Access: storage.Access_READ_ACCESS})
		if err != nil {
			return err
		}
		if scope == nil || scope.State != effectiveaccessscope.Included {
			return sac.ErrResourceAccessDenied
		}
	}
	return nil
}

func recordToProto(rec workloadhistory.Record) *v2.WorkloadHistory {
	ts := rec.RemovedAt.UTC()
	return &v2.WorkloadHistory{
		WorkloadName: rec.WorkloadName,
		WorkloadId:   rec.WorkloadID,
		WorkloadType: rec.WorkloadType,
		Namespace:    rec.Namespace,
		Cluster:      rec.Cluster,
		RemovedAt:    protocompat.ConvertTimeToTimestampOrNil(&ts),
	}
}
