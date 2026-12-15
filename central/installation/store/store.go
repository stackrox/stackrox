package store

import (
	"context"

	"github.com/stackrox/rox/generated/storage"
)

// Store provides an interface to the underlying data layer
//
//go:generate mockgen-wrapper
type Store interface {
	Get(ctx context.Context) (*storage.InstallationInfo, bool, error)
	Exists(ctx context.Context) (bool, error)
	Upsert(ctx context.Context, installationinfo *storage.InstallationInfo) error
}
