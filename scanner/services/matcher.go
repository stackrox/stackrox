package services

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/quay/claircore"
	"github.com/quay/claircore/toolkit/log"
	v4 "github.com/stackrox/rox/generated/internalapi/scanner/v4"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	"github.com/stackrox/rox/pkg/grpc/authz/idcheck"
	"github.com/stackrox/rox/pkg/grpc/authz/perrpc"
	"github.com/stackrox/rox/pkg/protocompat"
	"github.com/stackrox/rox/pkg/scannerv4/mappers"
	"github.com/stackrox/rox/scanner/indexer"
	"github.com/stackrox/rox/scanner/matcher"
	scannersbom "github.com/stackrox/rox/scanner/sbom"
	"github.com/stackrox/rox/scanner/services/validators"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var matcherAuth = perrpc.FromMap(map[authz.Authorizer][]string{
	idcheck.CentralOnly(): {
		v4.Matcher_GetVulnerabilities_FullMethodName,
		v4.Matcher_GetMetadata_FullMethodName,
		v4.Matcher_GetSBOM_FullMethodName,
		v4.Matcher_ScanSBOM_FullMethodName,
	},
})

// matcherService represents a vulnerability matcher gRPC service.
type matcherService struct {
	v4.UnimplementedMatcherServer
	// indexer is used to retrieve index reports.
	indexer indexer.ReportProvider
	// matcher is used to match vulnerabilities with index contents.
	matcher matcher.Matcher
	// disableEmptyContents allows the vulnerability matching API to reject requests with empty contents.
	disableEmptyContents bool
	// anonymousAuthEnabled specifies if the service should allow for traffic from anonymous users.
	anonymousAuthEnabled bool
}

// NewMatcherService creates a new vulnerability matcher gRPC service, to enable
// empty content in enrich requests, pass a non-nil indexer.
func NewMatcherService(matcher matcher.Matcher, indexer indexer.ReportProvider) *matcherService {
	return &matcherService{
		matcher:              matcher,
		indexer:              indexer,
		disableEmptyContents: indexer == nil,
		anonymousAuthEnabled: env.ScannerV4AnonymousAuth.BooleanSetting(),
	}
}

func (s *matcherService) GetVulnerabilities(ctx context.Context, req *v4.GetVulnerabilitiesRequest) (*v4.VulnerabilityReport, error) {
	if err := validators.ValidateGetVulnerabilitiesRequest(req); err != nil {
		return nil, errox.InvalidArgs.CausedBy(err)
	}
	if err := s.matcher.Initialized(ctx); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the matcher is not initialized: %v", err)
	}
	ctx = log.With(ctx, "hash_id", req.GetHashId())
	// Get an index report to enrich: either using the indexer, or provided in the request.
	var ir *claircore.IndexReport
	var err error
	if req.GetContents() == nil {
		if s.disableEmptyContents {
			slog.DebugContext(ctx, "no contents, rejecting")
			return nil, errox.InvalidArgs.New("empty contents is disabled")
		}
		slog.DebugContext(ctx, "no contents, retrieving")
		ir, err = getClairIndexReport(ctx, s.indexer, req.GetHashId(), false)
	} else {
		slog.InfoContext(ctx, "has contents, parsing")
		ir, err = parseIndexReport(req.GetContents())
	}
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "getting vulnerabilities for index report", "hash_id", req.GetHashId())
	ccReport, err := s.matcher.GetVulnerabilities(ctx, ir)
	if err != nil {
		slog.ErrorContext(ctx, "getting vulnerabilities failed", "reason", err)
		return nil, err
	}
	report, err := mappers.ToProtoV4VulnerabilityReport(ctx, ccReport)
	if err != nil {
		slog.ErrorContext(ctx, "internal error: converting to v4.VulnerabilityReport", "reason", err)
		return nil, err
	}
	report.HashId = req.GetHashId()
	report.Notes = s.notes(ctx, report)
	return report, nil
}

func (s *matcherService) GetMetadata(ctx context.Context, _ *protocompat.Empty) (*v4.Metadata, error) {
	lastVulnUpdate, err := s.matcher.GetLastVulnerabilityUpdate(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting last vulnerability update time: %w", err)
	}

	timestamp, err := protocompat.ConvertTimeToTimestampOrError(lastVulnUpdate)
	if err != nil {
		return nil, fmt.Errorf("internal error: %w", err)
	}

	bundleUpdates, err := s.matcher.GetVulnerabilityUpdates(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting vulnerability bundle update times: %w", err)
	}
	protoBundleUpdates := make([]*v4.VulnerabilityBundleUpdate, 0, len(bundleUpdates))
	for _, name := range slices.Sorted(maps.Keys(bundleUpdates)) {
		ts, err := protocompat.ConvertTimeToTimestampOrError(bundleUpdates[name])
		if err != nil {
			return nil, fmt.Errorf("internal error: bundle %s: %w", name, err)
		}
		protoBundleUpdates = append(protoBundleUpdates, &v4.VulnerabilityBundleUpdate{
			Name:       name,
			LastUpdate: ts,
		})
	}

	return &v4.Metadata{
		LastVulnerabilityUpdate:    timestamp,
		VulnerabilityBundleUpdates: protoBundleUpdates,
	}, nil
}

// RegisterServiceServer registers this service with the given gRPC Server.
func (s *matcherService) RegisterServiceServer(grpcServer *grpc.Server) {
	v4.RegisterMatcherServer(grpcServer, s)
}

// AuthFuncOverride specifies the auth criteria for this API.
func (s *matcherService) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	auth := matcherAuth
	if s.anonymousAuthEnabled {
		auth = allow.Anonymous()
	}
	return ctx, auth.Authorized(ctx, fullMethodName)
}

// RegisterServiceHandler registers this service with the given gRPC Gateway endpoint.
func (s *matcherService) RegisterServiceHandler(_ context.Context, _ *runtime.ServeMux, _ *grpc.ClientConn) error {
	// Currently we do not set up gRPC gateway for the matcher.
	return nil
}

func (s *matcherService) notes(ctx context.Context, vr *v4.VulnerabilityReport) []v4.VulnerabilityReport_Note {
	dists := vr.GetContents().GetDistributions()
	if len(dists) == 0 {
		dists = make(map[string]*v4.Distribution, len(vr.GetContents().GetDistributionsDEPRECATED()))
		// Fallback to the deprecated slice, if needed.
		for _, dist := range vr.GetContents().GetDistributionsDEPRECATED() {
			dists[dist.GetId()] = dist
		}
	}
	if len(dists) != 1 {
		return []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNKNOWN}
	}

	var dist *v4.Distribution
	for _, d := range dists {
		dist = d
		break
	}

	distID := dist.GetDid()
	versionID := dist.GetVersionId()
	knownDists := s.matcher.GetKnownDistributions(ctx)
	known := slices.ContainsFunc(knownDists, func(dist claircore.Distribution) bool {
		vID := mappers.VersionID(&dist)
		return distID == dist.DID && (mappers.IsVersionAgnostic(dist.DID) || versionID == vID)
	})
	if !known {
		return []v4.VulnerabilityReport_Note{v4.VulnerabilityReport_NOTE_OS_UNSUPPORTED}
	}

	return nil
}

func (s *matcherService) GetSBOM(ctx context.Context, req *v4.GetSBOMRequest) (*v4.GetSBOMResponse, error) {
	ctx = log.With(ctx, "id", req.GetId(), "name", req.GetName())

	if err := validators.ValidateGetSBOMRequest(req); err != nil {
		return nil, errox.InvalidArgs.CausedBy(err)
	}

	slog.InfoContext(ctx, "generating SBOM from index report",
		"distributions", len(req.GetContents().GetDistributions()),
		"distributions_deprecated", len(req.GetContents().GetDistributionsDEPRECATED()),
		"environments", len(req.GetContents().GetEnvironments()),
		"environments_deprecated", len(req.GetContents().GetEnvironmentsDEPRECATED()),
		"packages", len(req.GetContents().GetPackages()),
		"packages_deprecated", len(req.GetContents().GetPackagesDEPRECATED()),
		"repositories", len(req.GetContents().GetRepositories()),
		"repositories_deprecated", len(req.GetContents().GetRepositoriesDEPRECATED()),
	)

	// The remote indexer is not used. This creates flexibility and enables SBOMs to be generated
	// from index reports not stored in the local indexer (such as from node scans and from things not
	// indexed by indexer, such as Central scans from third party scanners).
	ir, err := parseIndexReport(req.GetContents())
	if err != nil {
		slog.ErrorContext(ctx, "parsing index report", "reason", err)
		return nil, err
	}

	sbom, err := s.matcher.GetSBOM(ctx, ir, &scannersbom.Options{
		Name:      req.GetId(),
		Namespace: req.GetUri(),
		Comment:   fmt.Sprintf("Generated for '%s'", req.GetName()),
	})
	if err != nil {
		slog.ErrorContext(ctx, "generating SBOM", "reason", err)
		return nil, err
	}

	return &v4.GetSBOMResponse{Sbom: sbom}, nil
}

func (s *matcherService) ScanSBOM(ctx context.Context, req *v4.ScanSBOMRequest) (*v4.ScanSBOMResponse, error) {
	if err := validators.ValidateScanSBOMRequest(req); err != nil {
		return nil, errox.InvalidArgs.CausedBy(err)
	}

	if err := s.matcher.Initialized(ctx); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "the matcher is not initialized: %v", err)
	}

	ir, err := s.matcher.DecodeSBOM(ctx, bytes.NewReader(req.GetSbom()))
	if err != nil {
		slog.ErrorContext(ctx, "decoding SBOM", "reason", err)
		return nil, errox.InvalidArgs.CausedBy(err)
	}

	ccReport, err := s.matcher.GetVulnerabilities(ctx, ir)
	if err != nil {
		slog.ErrorContext(ctx, "getting vulnerabilities", "reason", err)
		return nil, err
	}

	report, err := mappers.ToProtoV4VulnerabilityReport(ctx, ccReport)
	if err != nil {
		slog.ErrorContext(ctx, "internal error: converting to v4.VulnerabilityReport", "reason", err)
		return nil, err
	}

	report.Notes = s.notes(ctx, report)

	return &v4.ScanSBOMResponse{VulnerabilityReport: report}, nil
}
