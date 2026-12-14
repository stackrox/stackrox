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
	sensorCtx := authn.ContextWithIdentity(t.Context(), sensor, t)
	_, err := svc.AuthFuncOverride(sensorCtx, v1.MetadataService_GetMetadata_FullMethodName)
	assert.NoError(t, err)

	_, err = svc.AuthFuncOverride(basic.ContextWithAdminIdentity(t, nil), v1.MetadataService_GetMetadata_FullMethodName)
	assert.NoError(t, err)

	_, err = svc.AuthFuncOverride(t.Context(), v1.MetadataService_GetMetadata_FullMethodName)
	assert.Error(t, err)

	for _, method := range []string{
		v1.MetadataService_GetDatabaseStatus_FullMethodName,
		v1.MetadataService_GetDatabaseBackupStatus_FullMethodName,
		v1.MetadataService_GetCentralCapabilities_FullMethodName,
	} {
		_, err := svc.AuthFuncOverride(sensorCtx, method)
		assert.Errorf(t, err, "Sensor access to %s", method)
	}
}
