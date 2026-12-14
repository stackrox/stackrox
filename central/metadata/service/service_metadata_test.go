package service

import (
	"testing"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/basic"
	serviceauth "github.com/stackrox/rox/pkg/grpc/authn/service"
	"github.com/stackrox/rox/pkg/mtls"
	"github.com/stretchr/testify/assert"
)

func TestGetMetadataAuthorization(t *testing.T) {
	svc := &serviceImpl{}
	sensor := serviceauth.WrapMTLSIdentity(mtls.Identity{Subject: mtls.NewSubject("cluster-a", storage.ServiceType_SENSOR_SERVICE)})
	_, err := svc.AuthFuncOverride(authn.ContextWithIdentity(t.Context(), sensor, t), v1.MetadataService_GetMetadata_FullMethodName)
	assert.Error(t, err)

	_, err = svc.AuthFuncOverride(basic.ContextWithAdminIdentity(t, nil), v1.MetadataService_GetMetadata_FullMethodName)
	assert.NoError(t, err)
}
