package service

import (
	"context"

	imageV2DS "github.com/stackrox/rox/central/imagev2/datastore"
	imageV2Views "github.com/stackrox/rox/central/imagev2/views"
	"github.com/stackrox/rox/central/imagev2/workloadhistory"
	v2 "github.com/stackrox/rox/generated/api/v2"
	"github.com/stackrox/rox/pkg/grpc"
)

// Service provides the image workload history API.
type Service interface {
	grpc.APIService

	AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error)

	v2.ImageWorkloadHistoryServiceServer
}

// New returns a new image workload history service.
func New(
	imageDS imageV2DS.DataStore,
	imageWorkloadHistory workloadhistory.DataStore,
	imageView imageV2Views.ImageIdentityView,
) Service {
	return &serviceImpl{
		imageDS:              imageDS,
		imageWorkloadHistory: imageWorkloadHistory,
		imageView:            imageView,
	}
}
