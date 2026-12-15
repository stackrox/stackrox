package views

import (
	"context"

	v1 "github.com/stackrox/rox/generated/api/v1"
)

// ImageIdentityResponse holds the image identity fields returned by ImageIdentityView.
type ImageIdentityResponse struct {
	ImageID   string `db:"image_id"`
	ImageName string `db:"image"`
	ImageSHA  string `db:"image_sha"`
}

// ImageIdentityView lists images with the identity fields needed by the image workload history API.
//
//go:generate mockgen-wrapper
type ImageIdentityView interface {
	List(ctx context.Context, q *v1.Query) ([]*ImageIdentityResponse, error)
}
