package centralproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/pkg/errors"
	centralv1 "github.com/stackrox/rox/generated/internalapi/central/v1"
	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/centralproxy"
	"github.com/stackrox/rox/pkg/centralsensor"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/env"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/sensor/common/centralcaps"
	"github.com/stackrox/rox/sensor/common/centralproxy/allowedpaths"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8sTesting "k8s.io/client-go/testing"
)

// newReverseProxyForTest creates a reverse proxy with the given transport and base URL.
// It uses the shared proxyErrorHandler from handler.go to ensure consistent error handling
// between production and test code.
func newReverseProxyForTest(baseURL *url.URL, transport http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:    transport,
		Rewrite:      func(r *httputil.ProxyRequest) { r.SetURL(baseURL) },
		ErrorHandler: proxyErrorHandler,
	}
}

// mockTokenTransport is a test RoundTripper that injects a static token or returns an error.
type mockTokenTransport struct {
	base  http.RoundTripper
	token string
	err   error
}

func (m *mockTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.base == nil {
		return nil, errors.New("mockTokenTransport: base transport is nil")
	}
	reqCopy := req.Clone(req.Context())
	reqCopy.Header.Set("Authorization", fmt.Sprintf("Bearer %s", m.token))
	return m.base.RoundTrip(reqCopy)
}

// newTestHandler creates a Handler for testing with the given components.
func newTestHandler(t *testing.T, baseURL *url.URL, baseTransport http.RoundTripper, authorizer *k8sAuthorizer, token string) *Handler {
	t.Helper()

	transport := &mockTokenTransport{
		base:  baseTransport,
		token: token,
	}

	return &Handler{
		authorizer: authorizer,
		policy:     newStaticClientPolicy(t, testConsolePolicyDoc()),
		proxy:      newReverseProxyForTest(baseURL, transport),
	}
}

// newTestHandlerWithTransportError creates a Handler for testing where the transport returns an error.
func newTestHandlerWithTransportError(t *testing.T, baseURL *url.URL, authorizer *k8sAuthorizer, transportErr error) *Handler {
	t.Helper()

	transport := &mockTokenTransport{
		err: transportErr,
	}

	return &Handler{
		authorizer: authorizer,
		policy:     newStaticClientPolicy(t, testConsolePolicyDoc()),
		proxy:      newReverseProxyForTest(baseURL, transport),
	}
}

// newAllowingAuthorizer creates a k8sAuthorizer with a fake client that allows all authorization requests.
func newAllowingAuthorizer(t testing.TB) *k8sAuthorizer {
	t.Helper()
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return authenticated
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User: authenticationv1.UserInfo{
					Username: "test-user",
				},
			},
		}, nil
	})

	// Mock SubjectAccessReview to allow all
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: true,
			},
		}, nil
	})

	return newK8sAuthorizer(fakeClient)
}

// newDenyingAuthorizer creates a k8sAuthorizer with a fake client that denies all authorization requests.
// Authentication succeeds but authorization (SAR) fails.
func newDenyingAuthorizer(t testing.TB) *k8sAuthorizer {
	t.Helper()
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return authenticated
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User: authenticationv1.UserInfo{
					Username: "test-user",
				},
			},
		}, nil
	})

	// Mock SubjectAccessReview to deny all
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: false,
			},
		}, nil
	})

	return newK8sAuthorizer(fakeClient)
}

// testK8sRequirements drives the authorizer tests: one namespaced read pair.
var testK8sRequirements = []clientPolicyK8sRequirement{
	{Resource: "pods", Verbs: []string{"get", "list"}, Scope: k8sRequirementScopeNamespace},
}

// newSelectiveAuthorizer creates an authorizer whose SubjectAccessReview result
// is decided by the given function. TokenReview authenticates as test-user.
func newSelectiveAuthorizer(t testing.TB, allow func(sar *authv1.SubjectAccessReview) bool) *k8sAuthorizer {
	t.Helper()
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User:          authenticationv1.UserInfo{Username: "test-user"},
			},
		}, nil
	})
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8sTesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: allow(sar)},
		}, nil
	})
	return newK8sAuthorizer(fakeClient)
}

// newUnauthenticatedAuthorizer creates a k8sAuthorizer with a fake client that rejects all tokens.
// Use this to test authentication failures (token validation fails).
func newUnauthenticatedAuthorizer(t testing.TB) *k8sAuthorizer {
	t.Helper()
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return unauthenticated (invalid token)
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: false,
			},
		}, nil
	})

	return newK8sAuthorizer(fakeClient)
}

// errTransportError is a sentinel error for transport failures in tests.
var errTransportError = errors.New("transport error")

// setupCentralCapsForTest sets the Central capabilities required for the proxy to function.
// It also configures the allowed proxy paths to include the test paths used by existing tests.
// It registers a cleanup function that clears the capabilities and allowed paths.
func setupCentralCapsForTest(t *testing.T) {
	t.Helper()
	t.Setenv("ROX_OCP_CONSOLE_INTEGRATION", "true")
	centralcaps.Set([]centralsensor.CentralCapability{
		centralsensor.InternalTokenAPISupported,
		centralsensor.CentralProxyPathFiltering,
		centralsensor.CentralProxyPerAccessTokens,
	})
	allowedpaths.Set([]string{"/v1/", "/v2/", "/api/graphql", "/api/v1/"})
	t.Cleanup(func() {
		centralcaps.Set(nil)
		allowedpaths.Reset()
	})
}

func consoleTestProfile(scope string) *proxyTokenProfile {
	perAccess := centralcaps.Has(centralsensor.CentralProxyPerAccessTokens)
	single := !perAccess && centralcaps.Has(centralsensor.CentralProxyPermissionSetTokens)
	return &proxyTokenProfile{
		identity:            clientAuthKubernetesBearer + ":test-user",
		permissionSets:      clientPolicyAccessToProto(consoleClientPolicyFixture().Clients[0].Access),
		clusterScope:        scope,
		legacy:              !perAccess && !single,
		singlePermissionSet: single,
	}
}

// The scope-focused tests exercise the console profile with negotiated token support.
func (p *tokenProvider) getTokenForScope(ctx context.Context, scope string) (string, error) {
	return p.getTokenForProfile(ctx, consoleTestProfile(scope))
}

func (p *tokenProvider) buildTokenRequest(scope string) (*centralv1.GenerateTokenForPermissionsAndScopeRequest, error) {
	return p.buildProfileTokenRequest(consoleTestProfile(scope))
}

func (p *tokenProvider) invalidateToken(scope string) {
	p.invalidateProfile(consoleTestProfile(scope))
}

func (p *tokenProvider) tokenCacheKey(scope string, permissionSet bool) string {
	profile := consoleTestProfile(scope)
	profile.legacy = !permissionSet
	profile.singlePermissionSet = permissionSet
	return p.profileCacheKey(profile)
}

func roundTripConsole(transport *scopedTokenTransport, req *http.Request) (*http.Response, error) {
	profile := consoleTestProfile(req.Header.Get(stackroxNamespaceHeader))
	return transport.RoundTrip(req.WithContext(withProxyTokenProfile(req.Context(), profile)))
}

func copyHTTPScopes(scopes tokens.HTTPRequestScopes) tokens.HTTPRequestScopes {
	result := maps.Clone(scopes)
	for path, methods := range result {
		result[path] = slices.Clone(methods)
	}
	return result
}

func defaultConsoleK8sRequirements() []clientPolicyK8sRequirement {
	readWorkloads := func(resource, group string) clientPolicyK8sRequirement {
		return clientPolicyK8sRequirement{
			Resource: resource, Group: group, Verbs: []string{"get", "list"}, Scope: k8sRequirementScopeNamespace,
		}
	}
	requirements := []clientPolicyK8sRequirement{
		readWorkloads("pods", ""),
		readWorkloads("replicationcontrollers", ""),
		readWorkloads("daemonsets", "apps"),
		readWorkloads("deployments", "apps"),
		readWorkloads("replicasets", "apps"),
		readWorkloads("statefulsets", "apps"),
		readWorkloads("cronjobs", "batch"),
		readWorkloads("jobs", "batch"),
	}
	if env.OpenshiftAPI.BooleanSetting() {
		requirements = append(requirements, readWorkloads("deploymentconfigs", "apps.openshift.io"))
	}
	return requirements
}

func consoleClientPolicyFixture() clientPolicyDocument {
	return clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
		AuthType: clientAuthKubernetesBearer, Subject: "*",
		Access: []clientPolicyAccess{
			{
				PermissionSetID: accesscontrol.DefaultPermissionSetIDs[accesscontrol.K8sCentralProxyUser],
				HTTPScopes:      copyHTTPScopes(centralproxy.ConsoleDataHTTPScopes),
				K8sRequirements: defaultConsoleK8sRequirements(),
			},
			{HTTPScopes: copyHTTPScopes(centralproxy.ConsoleAuthOnlyHTTPScopes)},
		},
	}}}
}

func testConsolePolicyDoc() clientPolicyDocument {
	doc := consoleClientPolicyFixture()
	// The handler plumbing tests send headerless requests, so their broad
	// routes are granted to an authentication-only client.
	doc.Clients[0].Access[0].PermissionSetID = ""
	doc.Clients[0].Access[0].K8sRequirements = nil
	doc.Clients[0].Access[0].HTTPScopes = tokens.HTTPRequestScopes{
		"/v1/": {"GET", "POST", "HEAD", "OPTIONS"}, "/v2/": {"GET"},
		"/api/graphql": {"GET", "POST"}, "/api/v1/": {"GET"},
	}
	return doc
}

func newStaticClientPolicy(t testing.TB, doc clientPolicyDocument, caMaps ...*corev1.ConfigMap) *ClientPolicy {
	t.Helper()
	data, err := json.Marshal(doc)
	require.NoError(t, err)
	parsed, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: string(data)}})
	require.NoError(t, err)
	policy := NewClientPolicy(nil)
	t.Cleanup(policy.Stop)
	caRoots := make(map[clientPolicyCARef]*clientCAWatch)
	for ref := range clientPolicyCARefs(parsed) {
		watch := &clientCAWatch{}
		for _, cm := range caMaps {
			watch.update(cm, ref)
		}
		caRoots[ref] = watch
	}
	policy.policy.Store(&clientPolicySnapshot{document: parsed, caRoots: caRoots})
	policy.ready.Store(true)
	return policy
}

// testClientCARef returns the CA reference matching clientCAConfigMap's location.
func testClientCARef(t *testing.T) json.RawMessage {
	t.Helper()
	ref, err := json.Marshal(clientPolicyCARef{
		Namespace: env.SecureMetricsClientCANamespace.Setting(),
		ConfigMap: env.SecureMetricsClientCAConfigMap.Setting(),
		Key:       env.SecureMetricsClientCAKey.Setting(),
	})
	require.NoError(t, err)
	return ref
}

// proxyTestFixture bundles the boilerplate shared by the majority of handler
// subtests: central caps, a mock transport that tracks whether it was called,
// a parsed base URL, a handler wired with the given authorizer and a static
// token, and centralReachable set to true.
type proxyTestFixture struct {
	handler     *Handler
	proxyCalled bool
}

// newProxyTestFixture creates a ready-to-use test fixture.
// It registers a cleanup function that resets central caps and allowed paths.
func newProxyTestFixture(t *testing.T, authorizer *k8sAuthorizer) *proxyTestFixture {
	t.Helper()
	setupCentralCapsForTest(t)

	f := &proxyTestFixture{}

	mockTransport := pkghttputil.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		f.proxyCalled = true
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	baseURL, err := url.Parse("https://central:443")
	require.NoError(t, err)

	f.handler = newTestHandler(t, baseURL, mockTransport, authorizer, "test-token")
	f.handler.centralReachable.Store(true)
	return f
}

// serveHTTP creates an HTTP request with the given method, path, and headers,
// calls ServeHTTP on the fixture's handler, and returns the response recorder.
func (f *proxyTestFixture) serveHTTP(t *testing.T, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}
