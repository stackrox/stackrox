package service

import (
	"context"
	"testing"

	"github.com/pkg/errors"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/grpc/testutils"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/scanners"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthz(t *testing.T) {
	testutils.AssertAuthzWorks(t, &serviceImpl{})
}

func TestGetScannerV4DatabaseStatus(t *testing.T) {
	reported := &storage.ScannerV4DatabaseStatus{
		Mode:                    storage.ScannerV4DatabaseStatus_MODE_FALLBACK,
		RunningPostgresVersion:  "15.17",
		ExpectedPostgresVersion: "16",
	}

	t.Run("reports the status Scanner V4 gave", func(t *testing.T) {
		svc := &serviceImpl{dbStatusProvider: &fakeDBStatusProvider{status: reported}}

		resp, err := svc.GetScannerV4DatabaseStatus(context.Background(), &v1.Empty{})

		require.NoError(t, err)
		protoassert.Equal(t, reported, resp.GetStatus())
	})

	t.Run("no Scanner V4 is not an error", func(t *testing.T) {
		// Scanner V4 may not be deployed at all, which must not look like a failure.
		svc := &serviceImpl{dbStatusProvider: &fakeDBStatusProvider{err: scanners.ErrNoScannerV4}}

		resp, err := svc.GetScannerV4DatabaseStatus(context.Background(), &v1.Empty{})

		require.NoError(t, err)
		assert.Nil(t, resp.GetStatus())
	})

	t.Run("failure to reach Scanner V4 is surfaced", func(t *testing.T) {
		svc := &serviceImpl{dbStatusProvider: &fakeDBStatusProvider{err: errors.New("no indexer")}}

		_, err := svc.GetScannerV4DatabaseStatus(context.Background(), &v1.Empty{})

		assert.Error(t, err)
	})
}

type fakeDBStatusProvider struct {
	status *storage.ScannerV4DatabaseStatus
	err    error
}

func (p *fakeDBStatusProvider) GetDatabaseStatus(_ context.Context) (*storage.ScannerV4DatabaseStatus, error) {
	return p.status, p.err
}
