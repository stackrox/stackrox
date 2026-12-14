package service

import (
	"testing"

	"github.com/stackrox/rox/pkg/grpc/testutils"
)

func TestCollectionServiceAuthorization(t *testing.T) {
	testutils.AssertRPCsDenySensors(t, &serviceImpl{})
}
