package or

import (
	"context"
	"strings"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestOr_Authorized(t *testing.T) {
	tests := map[string]struct {
		authorizers []authz.Authorizer
		wantErr     error
	}{
		// No authorizers: loop never runs, falls through to the error return.
		"no authorizers": {
			authorizers: nil,
			wantErr:     errox.NotAuthorized,
		},
		"single authorizer allows": {
			authorizers: []authz.Authorizer{testutils.Allow(t)},
		},
		"single authorizer denies": {
			authorizers: []authz.Authorizer{testutils.Deny(t)},
			wantErr:     errox.NotAuthorized,
		},
		"all authorizers allow": {
			authorizers: []authz.Authorizer{testutils.Allow(t), testutils.Allow(t), testutils.Allow(t)},
		},
		"all authorizers deny": {
			authorizers: []authz.Authorizer{testutils.Deny(t), testutils.Deny(t), testutils.Deny(t)},
			wantErr:     errox.NotAuthorized,
		},
		"first allows, second denies": {
			authorizers: []authz.Authorizer{testutils.Allow(t), testutils.Deny(t)},
		},
		"first denies, second allows": {
			authorizers: []authz.Authorizer{testutils.Deny(t), testutils.Allow(t)},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			err := Or(tt.authorizers...).Authorized(it.Context(), "/svc/Method")
			assert.ErrorIs(it, err, tt.wantErr)
		})
	}
}

// TestOr_ShortCircuit verifies subsequent authorizers are not called once one succeeds.
func TestOr_ShortCircuit(t *testing.T) {
	second := testutils.NewRecordingAuthorizer(t)
	err := Or(testutils.Allow(t), second).Authorized(t.Context(), "")
	assert.NoError(t, err)
	assert.Equal(t, 0, second.CallCount(), "second authorizer must not be called after first succeeds")
}

// TestOr_ForwardsContextAndMethod verifies ctx and methodName reach each sub-authorizer.
func TestOr_ForwardsContextAndMethod(t *testing.T) {
	ctx := context.WithValue(t.Context(), struct{ key string }{"k"}, "v")
	const method = "/some.Service/Method"

	rec := testutils.NewRecordingAuthorizer(t)
	err := Or(rec).Authorized(ctx, method)
	assert.NoError(t, err)
	assert.Equal(t, 1, rec.CallCount())
	assert.Equal(t, []string{method}, rec.CallMethods())
	assert.Equal(t, []context.Context{ctx}, rec.CallContexts())
}

// TestOr_EnrichContext verifies EnrichContext is called on every child
// authorizer, with the context chained through them in order.
func TestOr_EnrichContext(t *testing.T) {
	t.Run("no authorizers returns input context", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		assert.Equal(it, ctx, Or().EnrichContext(ctx, "/svc/Method"))
	})

	t.Run("all authorizers are called with context and method", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		const method = "/some.Service/Method"
		first := testutils.NewRecordingAuthorizer(it)
		second := testutils.NewRecordingAuthorizer(it)

		Or(first, second).EnrichContext(ctx, method)

		for name, rec := range map[string]testutils.RecordingAuthorizer{"first": first, "second": second} {
			assert.Equal(it, 1, rec.EnrichmentCallCount(), name+" authorizer must be called exactly once")
			assert.Equal(it, []context.Context{ctx}, rec.EnrichmentCallContexts())
			assert.Equal(it, []string{method}, rec.EnrichmentCallMethods())
		}
	})

	t.Run("context is chained through authorizers in order", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		const method = "/some.Service/Method"
		rec := testutils.NewRecordingAuthorizer(it)

		enriched := Or(testutils.NewEnrichingAuthorizer(it, struct{ key string }{"k"}, "enriched"), rec).
			EnrichContext(ctx, method)

		// The second authorizer must receive the context returned by the first,
		// and that context must be the overall result.
		assert.Equal(it, 1, rec.EnrichmentCallCount())
		assert.Equal(it, "enriched", rec.EnrichmentCallContexts()[0].Value(struct{ key string }{"k"}))
		assert.Equal(it, "enriched", enriched.Value(struct{ key string }{"k"}))
	})
}

func TestOr_ReturnsAuthorizer(t *testing.T) {
	assert.NotNil(t, Or())
}

// ctxWithService builds a context carrying a mock identity with the given service type.
func ctxWithService(t testing.TB, svcType storage.ServiceType) context.Context {
	t.Helper()
	id := mocks.NewMockIdentity(gomock.NewController(t))
	id.EXPECT().Service().Return(&storage.ServiceIdentity{Type: svcType}).AnyTimes()
	return authn.ContextWithIdentity(t.Context(), id, t)
}

// serviceOrTestCase is a test case shared by TestSensorOr and TestScannerOr.
type serviceOrTestCase struct {
	ctx     context.Context
	inner   authz.Authorizer
	wantErr error
}

// getServiceOrTestCases builds the test cases common to the SensorOr/ScannerOr
// authorizers: the target service type is allowed regardless of the inner
// authorizer, the inner authorizer decides for other identities, and anything
// else is denied.
func getServiceOrTestCases(t testing.TB, targetServiceType, otherServiceType storage.ServiceType) map[string]serviceOrTestCase {
	svc := strings.ToLower(strings.TrimSuffix(targetServiceType.String(), "_SERVICE"))
	return map[string]serviceOrTestCase{
		svc + " identity is allowed": {
			ctx:   ctxWithService(t, targetServiceType),
			inner: testutils.Deny(t),
		},
		"inner authorizer allows non-" + svc: {
			ctx:   context.Background(),
			inner: testutils.Allow(t),
		},
		"wrong service type and inner denies": {
			ctx:     ctxWithService(t, otherServiceType),
			inner:   testutils.Deny(t),
			wantErr: errox.NotAuthorized,
		},
		"no identity and inner denies": {
			ctx:     context.Background(),
			inner:   testutils.Deny(t),
			wantErr: errox.NotAuthorized,
		},
	}
}

func TestSensorOr(t *testing.T) {
	tests := getServiceOrTestCases(t, storage.ServiceType_SENSOR_SERVICE, storage.ServiceType_CENTRAL_SERVICE)
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			a := SensorOr(tt.inner)
			require.NotNil(it, a)
			assert.ErrorIs(it, a.Authorized(tt.ctx, ""), tt.wantErr)
		})
	}
}

func TestScannerOr(t *testing.T) {
	tests := getServiceOrTestCases(t, storage.ServiceType_SCANNER_SERVICE, storage.ServiceType_SENSOR_SERVICE)
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			a := ScannerOr(tt.inner)
			require.NotNil(it, a)
			assert.ErrorIs(it, a.Authorized(tt.ctx, ""), tt.wantErr)
		})
	}
}

func TestScannerV4(t *testing.T) {
	tests := map[string]struct {
		ctx     context.Context
		wantErr error
	}{
		"scanner v4 indexer is allowed": {
			ctx: ctxWithService(t, storage.ServiceType_SCANNER_V4_INDEXER_SERVICE),
		},
		"scanner v4 matcher is allowed": {
			ctx: ctxWithService(t, storage.ServiceType_SCANNER_V4_MATCHER_SERVICE),
		},
		"sensor is denied": {
			ctx:     ctxWithService(t, storage.ServiceType_SENSOR_SERVICE),
			wantErr: errox.NotAuthorized,
		},
		"no identity is denied": {
			ctx:     context.Background(),
			wantErr: errox.NotAuthorized,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			a := ScannerV4()
			require.NotNil(it, a)
			assert.ErrorIs(it, a.Authorized(tt.ctx, ""), tt.wantErr)
		})
	}
}
