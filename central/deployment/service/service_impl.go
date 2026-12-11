package service

import (
	"context"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/central/deployment/datastore"
	olsClient "github.com/stackrox/rox/central/lightspeed/client"
	processBaselineStore "github.com/stackrox/rox/central/processbaseline/datastore"
	processBaselineResultsStore "github.com/stackrox/rox/central/processbaselineresults/datastore"
	processIndicatorStore "github.com/stackrox/rox/central/processindicator/datastore"
	riskDataStore "github.com/stackrox/rox/central/risk/datastore"
	"github.com/stackrox/rox/central/risk/manager"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/expiringcache"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/perrpc"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stackrox/rox/pkg/search/options/deployments"
	"github.com/stackrox/rox/pkg/search/paginated"
	pgsearch "github.com/stackrox/rox/pkg/search/postgres/query"
	"github.com/stackrox/rox/pkg/set"
	"github.com/stackrox/rox/pkg/utils"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	maxDeploymentsReturned   = 1000
	lowRiskThreshold         = 5.0
	maxAiSummaryContextChars = 100000 // 100k characters limit for LLM attachment
	// aiSummaryCacheTTL is how long a cached LLM risk summary remains valid.
	// Entries are also content-addressed by a hash of the sanitized risk context,
	// so they are also invalidated when risk score, alerts, or vulnerabilities change.
	aiSummaryCacheTTL = 15 * time.Minute
)

var log = logging.LoggerForModule()

var (
	authorizer = perrpc.FromMap(map[authz.Authorizer][]string{
		user.With(permissions.View(resources.Deployment)): {
			v1.DeploymentService_GetDeployment_FullMethodName,
			v1.DeploymentService_GetDeploymentWithRisk_FullMethodName,
			v1.DeploymentService_GetDeploymentRiskAISummary_FullMethodName,
			v1.DeploymentService_CountDeployments_FullMethodName,
			v1.DeploymentService_ListDeployments_FullMethodName,
			v1.DeploymentService_GetLabels_FullMethodName,
			v1.DeploymentService_ListDeploymentsWithProcessInfo_FullMethodName,
			v1.DeploymentService_ExportDeployments_FullMethodName,
		},
	})
	deploymentExtensionAuth = user.With(permissions.View(resources.DeploymentExtension))
)

// serviceImpl provides APIs for deployments.
type serviceImpl struct {
	v1.UnimplementedDeploymentServiceServer

	datastore              datastore.DataStore
	processBaselines       processBaselineStore.DataStore
	processIndicators      processIndicatorStore.DataStore
	processBaselineResults processBaselineResultsStore.DataStore
	risks                  riskDataStore.DataStore
	manager                manager.Manager
	lightspeedClient       olsClient.Client
	// aiSummaryCache stores LLM risk summaries keyed by deployment ID + risk context hash.
	aiSummaryCache expiringcache.Cache[string, string]
}

func (s *serviceImpl) ExportDeployments(req *v1.ExportDeploymentRequest, srv v1.DeploymentService_ExportDeploymentsServer) error {
	parsedQuery, err := search.ParseQuery(req.GetQuery(), search.MatchAllIfEmpty())
	if err != nil {
		return errors.Wrap(errox.InvalidArgs, err.Error())
	}
	ctx := srv.Context()
	if timeout := req.GetTimeout(); timeout != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(srv.Context(), time.Duration(timeout)*time.Second)
		defer cancel()
	}
	return s.datastore.WalkByQuery(ctx, parsedQuery, func(d *storage.Deployment) error {
		if err := srv.Send(&v1.ExportDeploymentResponse{Deployment: d}); err != nil {
			return err
		}
		return nil
	})
}

func (s *serviceImpl) baselineResultsForDeployment(ctx context.Context, deployment *storage.ListDeployment) (*storage.ProcessBaselineResults, error) {
	baselineResults, err := s.processBaselineResults.GetBaselineResults(ctx, deployment.GetId())
	if err != nil {
		return nil, err
	}
	return baselineResults, nil
}

func (s *serviceImpl) fillBaselineResults(ctx context.Context, resp *v1.ListDeploymentsWithProcessInfoResponse) error {
	if err := deploymentExtensionAuth.Authorized(ctx, ""); err == nil {
		for _, depWithProc := range resp.GetDeployments() {
			baselineResults, err := s.baselineResultsForDeployment(ctx, depWithProc.GetDeployment())
			if err != nil {
				return err
			}
			depWithProc.BaselineStatuses = baselineResults.GetBaselineStatuses()
		}
	}
	return nil
}

func (s *serviceImpl) ListDeploymentsWithProcessInfo(ctx context.Context, rawQuery *v1.RawQuery) (*v1.ListDeploymentsWithProcessInfoResponse, error) {
	deployments, err := s.ListDeployments(ctx, rawQuery)
	if err != nil {
		return nil, err
	}

	resp := &v1.ListDeploymentsWithProcessInfoResponse{}
	for _, deployment := range deployments.GetDeployments() {
		resp.Deployments = append(resp.Deployments,
			&v1.ListDeploymentsWithProcessInfoResponse_DeploymentWithProcessInfo{
				Deployment: deployment,
			},
		)
	}
	// The function below requires the caller to have read allowed the DeploymentExtension
	// permission, and at least the same scope for it as for the Deployment permission.
	// Otherwise, the endpoint will return an error for any deployment that is not in the
	// intersection of scope for both permissions.
	if err := s.fillBaselineResults(ctx, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// RegisterServiceServer registers this service with the given gRPC Server.
func (s *serviceImpl) RegisterServiceServer(grpcServer *grpc.Server) {
	v1.RegisterDeploymentServiceServer(grpcServer, s)
}

// RegisterServiceHandler registers this service with the given gRPC Gateway endpoint.
func (s *serviceImpl) RegisterServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *grpc.ClientConn) error {
	return v1.RegisterDeploymentServiceHandler(ctx, mux, conn)
}

// AuthFuncOverride specifies the auth criteria for this API.
func (s *serviceImpl) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	return ctx, authorizer.Authorized(ctx, fullMethodName)
}

// GetDeployment returns the deployment with given id.
func (s *serviceImpl) GetDeployment(ctx context.Context, request *v1.ResourceByID) (*storage.Deployment, error) {
	deployment, exists, err := s.datastore.GetDeployment(ctx, request.GetId())
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errors.Wrapf(errox.NotFound, "deployment with id '%s' does not exist", request.GetId())
	}
	return deployment, nil
}

// GetDeploymentWithRisk returns the deployment and its risk with given id.
func (s *serviceImpl) GetDeploymentWithRisk(ctx context.Context, request *v1.ResourceByID) (*v1.GetDeploymentWithRiskResponse, error) {
	deployment, exists, err := s.datastore.GetDeployment(ctx, request.GetId())
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errors.Wrapf(errox.NotFound, "deployment with id '%s' does not exist", request.GetId())
	}

	risk, _, err := s.risks.GetRiskForDeployment(ctx, deployment)
	if err != nil {
		return nil, err
	}

	return &v1.GetDeploymentWithRiskResponse{
		Deployment: deployment,
		Risk:       risk,
	}, nil
}

// CountDeployments counts the number of deployments that match the input query.
func (s *serviceImpl) CountDeployments(ctx context.Context, request *v1.RawQuery) (*v1.CountDeploymentsResponse, error) {
	// Fill in Query.
	parsedQuery, err := search.ParseQuery(request.GetQuery(), search.MatchAllIfEmpty())
	if err != nil {
		return nil, errors.Wrap(errox.InvalidArgs, err.Error())
	}

	numDeployments, err := s.datastore.Count(ctx, parsedQuery)
	if err != nil {
		return nil, err
	}
	return &v1.CountDeploymentsResponse{Count: int32(numDeployments)}, nil
}

// ListDeployments returns ListDeployments according to the request.
func (s *serviceImpl) ListDeployments(ctx context.Context, request *v1.RawQuery) (*v1.ListDeploymentsResponse, error) {
	// Fill in Query.
	parsedQuery, err := search.ParseQuery(request.GetQuery(), search.MatchAllIfEmpty())
	if err != nil {
		return nil, errors.Wrap(errox.InvalidArgs, err.Error())
	}

	paginated.FillPagination(parsedQuery, request.GetPagination(), maxDeploymentsReturned)
	// Give offset pagination a stable order even when deployments share all requested sort values.
	pagination := parsedQuery.GetPagination()
	pagination.SortOptions = append(pagination.GetSortOptions(), &v1.QuerySortOption{Field: search.DeploymentID.String()})

	deployments, err := s.datastore.SearchListDeployments(ctx, parsedQuery)
	if err != nil {
		return nil, err
	}

	return &v1.ListDeploymentsResponse{
		Deployments: deployments,
	}, nil
}

func queryForLabels() *v1.Query {
	q := search.NewQueryBuilder().AddStringsHighlighted(search.DeploymentLabel, search.WildcardString).ProtoQuery()
	q.Pagination = &v1.QueryPagination{
		Limit: math.MaxInt32,
	}
	return q
}

// GetLabels returns label keys and values for current deployments.
func (s *serviceImpl) GetLabels(ctx context.Context, _ *v1.Empty) (*v1.DeploymentLabelsResponse, error) {
	q := queryForLabels()
	searchRes, err := s.datastore.Search(ctx, q)
	if err != nil {
		return nil, err
	}

	labelsMap, values := labelsMapFromSearchResults(searchRes)

	return &v1.DeploymentLabelsResponse{
		Labels: labelsMap,
		Values: values,
	}, nil
}

func labelsMapFromSearchResults(results []search.Result) (map[string]*v1.DeploymentLabelsResponse_LabelValues, []string) {
	labelField, ok := deployments.OptionsMap.Get(search.DeploymentLabel.String())
	if !ok {
		utils.Should(errors.Errorf("could not find label %q in options map", search.DeploymentLabel.String()))
		return nil, nil
	}
	labelFieldPath := labelField.GetFieldPath()
	tempSet := make(map[string]set.StringSet)
	globalValueSet := set.NewStringSet()

	setUpdater := func(key, value string) {
		valSet, ok := tempSet[key]
		if !ok {
			valSet = set.NewStringSet()
			tempSet[key] = valSet
		}
		valSet.Add(value)
		globalValueSet.Add(value)
	}

	for _, r := range results {
		// In postgres, map key and values are returned as one `k=v`.
		for _, match := range r.Matches[labelFieldPath] {
			key, value, hasEquals := pgsearch.ParseMapQuery(match)
			if !hasEquals {
				utils.Should(errors.Errorf("cannot handle label %s", match))
				continue
			}
			setUpdater(key, value)
		}
	}

	keyValuesMap := make(map[string]*v1.DeploymentLabelsResponse_LabelValues, len(tempSet))
	var values []string
	for k, valSet := range tempSet {
		keyValuesMap[k] = &v1.DeploymentLabelsResponse_LabelValues{
			Values: valSet.AsSlice(),
		}
		slices.Sort(keyValuesMap[k].GetValues())
	}
	values = globalValueSet.AsSlice()
	slices.Sort(values)

	return keyValuesMap, values
}

// GetDeploymentRiskAISummary returns an AI-generated risk summary for a deployment.
func (s *serviceImpl) GetDeploymentRiskAISummary(ctx context.Context, request *v1.ResourceByID) (*v1.DeploymentRiskAISummaryResponse, error) {
	deployment, exists, err := s.datastore.GetDeployment(ctx, request.GetId())
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errors.Wrapf(errox.NotFound, "deployment with id '%s' does not exist", request.GetId())
	}

	risk, _, err := s.risks.GetRiskForDeployment(ctx, deployment)
	if err != nil {
		return nil, err
	}

	// Skip LLM call for deployments without risk data.
	if risk == nil {
		return &v1.DeploymentRiskAISummaryResponse{
			Summary: "No risk data available for this deployment.",
		}, nil
	}

	// Skip LLM call for low-risk deployments.
	if risk.GetScore() < lowRiskThreshold {
		return &v1.DeploymentRiskAISummaryResponse{
			Summary: "Skipping AI summary since this is a low risk deployment with normalized risk score below 5.",
		}, nil
	}

	contextJSON, err := buildSanitizedRiskContext(deployment, risk)
	if err != nil {
		return nil, errors.Wrap(err, "building risk context for AI summary")
	}

	cacheKey := getAiSummaryCacheKey(request.GetId(), contextJSON)
	if summary, ok := s.aiSummaryCache.Get(cacheKey); ok {
		return &v1.DeploymentRiskAISummaryResponse{
			Summary: summary,
		}, nil
	}

	trimmedContext := contextJSON
	if len(contextJSON) > maxAiSummaryContextChars {
		trimmedContext = contextJSON[:maxAiSummaryContextChars]
	}

	queryReq := &olsClient.QueryRequest{
		Query: aiSummaryPrompt,
		Attachments: []olsClient.QueryAttachment{
			{
				AttachmentType: olsClient.AttachmentTypeConfiguration,
				ContentType:    olsClient.AttachmentContentTypeJSON,
				Content:        trimmedContext,
			},
		},
	}
	olsResp, err := s.lightspeedClient.Query(ctx, queryReq)
	if err != nil {
		log.Errorf("Lightspeed query failed for deployment %s: %v", request.GetId(), err)
		return nil, status.Error(codes.Unavailable, "AI service unavailable")
	}

	s.aiSummaryCache.Add(cacheKey, olsResp.Response)

	return &v1.DeploymentRiskAISummaryResponse{
		Summary: olsResp.Response,
	}, nil
}

// getAiSummaryCacheKey builds a cache key from the deployment ID and a hash of the
// sanitized risk context. When risk score, alerts, or image vulnerabilities change,
// the context hash changes and the previous cache entry is no longer used.
func getAiSummaryCacheKey(deploymentID, contextJSON string) string {
	return deploymentID + ":" + strconv.FormatUint(xxhash.Sum64String(contextJSON), 16)
}
