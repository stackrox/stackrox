package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackrox/rox/pkg/features"
	"github.com/stretchr/testify/assert"

	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/testutils"
)

func TestCustomRouteHandler(t *testing.T) {
	const route = "/api/test/route"

	testCases := map[string]struct {
		authorizer authz.Authorizer

		caseEnvironment         map[string]string
		expectStatus            int
		expectedEnrichmentCalls int
		expectAuthorizerCalls   int
		expectInterceptorCalls  int
		expectServerHandlerCall bool
	}{
		"authorized request passes through the post-auth interceptor to the server handler": {
			authorizer:              testutils.NewRecordingAuthorizer(t),
			expectStatus:            http.StatusOK,
			expectedEnrichmentCalls: 0, // with the feature flag disabled, route authorizers don't enrich the context.
			expectAuthorizerCalls:   1,
			expectInterceptorCalls:  1,
			expectServerHandlerCall: true,
		},
		"unauthorized request is rejected without invoking the post-auth interceptor": {
			authorizer:              testutils.NewRejectingRecordingAuthorizer(t, errox.NotAuthorized),
			expectStatus:            http.StatusForbidden,
			expectedEnrichmentCalls: 0, // with the feature flag disabled, route authorizers don't enrich the context.
			expectAuthorizerCalls:   1,
			expectInterceptorCalls:  0,
			expectServerHandlerCall: false,
		},
		// A nil authorizer falls back to deny.Everyone(), which returns
		// errox.NoAuthzConfigured; that maps to codes.Unimplemented (HTTP 501).
		"nil authorizer denies everyone": {
			authorizer:              nil,
			expectStatus:            http.StatusNotImplemented,
			expectedEnrichmentCalls: 0, // with the feature flag disabled, route authorizers don't enrich the context.
			expectAuthorizerCalls:   0,
			expectInterceptorCalls:  0,
			expectServerHandlerCall: false,
		},
		"[delegationEnabled] authorized request passes through the post-auth interceptor to the server handler": {
			caseEnvironment:         map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			authorizer:              testutils.NewRecordingAuthorizer(t),
			expectStatus:            http.StatusOK,
			expectedEnrichmentCalls: 1,
			expectAuthorizerCalls:   1,
			expectInterceptorCalls:  1,
			expectServerHandlerCall: true,
		},
		"[delegationEnabled] unauthorized request is rejected without invoking the post-auth interceptor": {
			caseEnvironment:         map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			authorizer:              testutils.NewRejectingRecordingAuthorizer(t, errox.NotAuthorized),
			expectStatus:            http.StatusForbidden,
			expectedEnrichmentCalls: 1,
			expectAuthorizerCalls:   1,
			expectInterceptorCalls:  0,
			expectServerHandlerCall: false,
		},
		// A nil authorizer falls back to deny.Everyone(), which returns
		// errox.NoAuthzConfigured; that maps to codes.Unimplemented (HTTP 501).
		"[delegationEnabled] nil authorizer denies everyone": {
			caseEnvironment:         map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			authorizer:              nil,
			expectStatus:            http.StatusNotImplemented,
			expectedEnrichmentCalls: 0,
			expectAuthorizerCalls:   0,
			expectInterceptorCalls:  0,
			expectServerHandlerCall: false,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			for envVar, val := range tc.caseEnvironment {
				t.Setenv(envVar, val)
			}
			serverHandlerCalled := false
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				serverHandlerCalled = true
				_, _ = w.Write([]byte("server handler response"))
			})

			interceptorCalls := 0
			postAuthInterceptor := func(h http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					interceptorCalls++
					// Mark the response so we can assert the server handler ran
					// wrapped by the interceptor, not beside it.
					w.Header().Set("X-Post-Auth-Interceptor", "invoked")
					h.ServeHTTP(w, req)
				})
			}

			customRoute := CustomRoute{
				Route:         route,
				Authorizer:    tc.authorizer,
				ServerHandler: handler,
			}

			req := httptest.NewRequest(http.MethodGet, route, nil)
			recorder := httptest.NewRecorder()
			reqCtx := req.Context()

			customRoute.Handler(postAuthInterceptor).ServeHTTP(recorder, req)

			assert.Equal(t, tc.expectStatus, recorder.Code)
			assert.Equal(t, tc.expectInterceptorCalls, interceptorCalls)
			assert.Equal(t, tc.expectServerHandlerCall, serverHandlerCalled)

			// The comma-ok form guards the "nil authorizer" case, where the
			// authorizer falls back to deny.Everyone and is never recorded.
			if authorizer, ok := tc.authorizer.(testutils.RecordingAuthorizer); ok {
				if tc.expectedEnrichmentCalls > 0 {
					assert.Equal(t, tc.expectedEnrichmentCalls, authorizer.EnrichmentCallCount())
					// The authorizer must be exercised with the HTTP-equivalent
					// RPC name and the context of the incoming request.
					assert.Equal(t, []string{RPCNameForHTTP(route, http.MethodGet)}, authorizer.EnrichmentCallMethods())
					assert.Equal(t, []context.Context{reqCtx}, authorizer.EnrichmentCallContexts())
				} else {
					assert.Zero(t, authorizer.EnrichmentCallCount())
					assert.Empty(t, authorizer.EnrichmentCallContexts())
					assert.Empty(t, authorizer.EnrichmentCallMethods())
				}
				if tc.expectAuthorizerCalls > 0 {
					// The authorizer must be exercised with the HTTP-equivalent
					// RPC name and the context of the incoming request.
					assert.Equal(t, []string{RPCNameForHTTP(route, http.MethodGet)}, authorizer.CallMethods())
					assert.Equal(t, []context.Context{reqCtx}, authorizer.CallContexts())
				} else {
					assert.Empty(t, authorizer.CallMethods())
					assert.Empty(t, authorizer.CallContexts())
				}
			}

			if tc.expectServerHandlerCall {
				assert.Equal(t, "server handler response", recorder.Body.String())
				assert.Equal(t, "invoked", recorder.Header().Get("X-Post-Auth-Interceptor"))
			}
		})
	}
}

func TestRPCNameForHTTP(t *testing.T) {
	testCases := map[string]struct {
		route    string
		method   string
		wantName string
	}{
		"empty method yields the bare route": {
			route:    "/api/test/route",
			method:   "",
			wantName: "/api/test/route",
		},
		"method and route are combined": {
			route:    "/api/test/route",
			method:   http.MethodPost,
			wantName: "POST /api/test/route",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.wantName, RPCNameForHTTP(tc.route, tc.method))
		})
	}
}
