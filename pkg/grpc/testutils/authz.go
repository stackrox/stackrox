package testutils

import (
	"context"
	"fmt"
	"testing"

	grpc_auth "github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/auth"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/centralsensor"
	pkgGRPC "github.com/stackrox/rox/pkg/grpc"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/basic"
	serviceauth "github.com/stackrox/rox/pkg/grpc/authn/service"
	"github.com/stackrox/rox/pkg/grpc/errors"
	"github.com/stackrox/rox/pkg/mtls"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
)

var (
	allowedAuthStatusCodes = []codes.Code{codes.OK, codes.Unauthenticated, codes.PermissionDenied}
)

func allMethods(service pkgGRPC.APIService) []string {
	server := grpc.NewServer()
	service.RegisterServiceServer(server)

	var result []string
	for serviceName, serviceInfo := range server.GetServiceInfo() {
		for _, method := range serviceInfo.Methods {
			result = append(result, fmt.Sprintf("/%s/%s", serviceName, method.Name))
		}
	}
	return result
}

// AssertRPCsDenySensors checks that each registered method accepts an admin
// and rejects both cluster-specific and bootstrap Sensor identities.
func AssertRPCsDenySensors(t *testing.T, service pkgGRPC.APIService) {
	t.Helper()
	authFunc, ok := service.(grpc_auth.ServiceAuthFuncOverride)
	require.True(t, ok)
	admin := basic.ContextWithAdminIdentity(t, nil)
	for _, method := range allMethods(service) {
		t.Run(method, func(t *testing.T) {
			_, err := authFunc.AuthFuncOverride(admin, method)
			assert.NoError(t, err)

			for _, id := range []string{"cluster-a", centralsensor.RegisteredInitCertClusterID, centralsensor.EphemeralInitCertClusterID} {
				sensor := serviceauth.WrapMTLSIdentity(mtls.Identity{Subject: mtls.NewSubject(id, storage.ServiceType_SENSOR_SERVICE)})
				_, err := authFunc.AuthFuncOverride(authn.ContextWithIdentity(t.Context(), sensor, t), method)
				assert.Errorf(t, err, "sensor with cluster ID %q", id)
			}
		})
	}
}

// AssertAuthzWorks tests that all methods declared by your service can be authorized against.
func AssertAuthzWorks(t *testing.T, service pkgGRPC.APIService) {
	authFunc, ok := service.(grpc_auth.ServiceAuthFuncOverride)
	require.True(t, ok, "service must implement an AuthFuncOverride method")

	for _, method := range allMethods(service) {
		_, err := authFunc.AuthFuncOverride(context.Background(), method)
		s := errors.ErrToGrpcStatus(err)
		assert.Containsf(t, allowedAuthStatusCodes, s.Code(), "authorizing method %s: invalid auth error code %v from error %v", method, s.Code(), s)
	}
}
