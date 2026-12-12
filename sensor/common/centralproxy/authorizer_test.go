package centralproxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/errors"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	typedauthv1 "k8s.io/client-go/kubernetes/typed/authorization/v1"
	k8sTesting "k8s.io/client-go/testing"
)

// TestK8sAuthorizer_ClusterScopedRequirement verifies that cluster-scoped
// requirements review cluster-wide regardless of the namespace header,
// mirroring access to cluster-scoped resources such as nodes.
func TestK8sAuthorizer_ClusterScopedRequirement(t *testing.T) {
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8sTesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		assert.Empty(t, sar.Spec.ResourceAttributes.Namespace, "cluster-scoped requirements must review cluster-wide")
		assert.Equal(t, "nodes", sar.Spec.ResourceAttributes.Resource)
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: false},
		}, nil
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/nodes", nil)
	request.Header.Set(stackroxNamespaceHeader, "payments")
	err := newK8sAuthorizer(fakeClient).authorize(context.Background(),
		&authenticationv1.UserInfo{Username: "node-reader"}, request,
		[]clientPolicyK8sRequirement{{Resource: "nodes", Verbs: []string{"get"}, Scope: k8sRequirementScopeCluster}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `lacks cluster-wide GET permission for resource "nodes.core"`)
}

// TestK8sAuthorizer_ClusterScopedRequirementWithoutNamespace verifies that a
// permission-discovery request without a namespace header still runs the
// cluster-scoped reviews its grants declare.
func TestK8sAuthorizer_ClusterScopedRequirementWithoutNamespace(t *testing.T) {
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8sTesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		assert.Empty(t, sar.Spec.ResourceAttributes.Namespace, "a scope-less request reviews cluster-scoped requirements cluster-wide")
		assert.Equal(t, "nodes", sar.Spec.ResourceAttributes.Resource)
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: false},
		}, nil
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/mypermissions", nil)
	err := newK8sAuthorizer(fakeClient).authorize(context.Background(),
		&authenticationv1.UserInfo{Username: "node-reader"}, request,
		[]clientPolicyK8sRequirement{{Resource: "nodes", Verbs: []string{"get"}, Scope: k8sRequirementScopeCluster}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `lacks cluster-wide GET permission for resource "nodes.core"`)
}

// TestK8sAuthorizer_NamespacedRequirementWithoutNamespacePerformsNoReview
// verifies that namespace-scoped requirements cannot gate a scope-less
// permission-discovery request and, unlike cluster-scoped ones, skip review.
func TestK8sAuthorizer_NamespacedRequirementWithoutNamespacePerformsNoReview(t *testing.T) {
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		t.Error("namespace-scoped requirements must not run SubjectAccessReview without a namespace header")
		return true, nil, errors.New("unexpected SubjectAccessReview")
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/mypermissions", nil)
	err := newK8sAuthorizer(fakeClient).authorize(context.Background(),
		&authenticationv1.UserInfo{Username: "viewer"}, request,
		[]clientPolicyK8sRequirement{{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}})
	require.NoError(t, err)
}

// TestK8sAuthorizer_NoRequirementsPerformsNoReview verifies that grants without
// requirements skip SubjectAccessReview entirely.
func TestK8sAuthorizer_NoRequirementsPerformsNoReview(t *testing.T) {
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		t.Error("grants without requirements must not run SubjectAccessReview")
		return true, nil, errors.New("unexpected SubjectAccessReview")
	})
	request := httptest.NewRequest(http.MethodGet, "/v1/metadata", nil)
	request.Header.Set(stackroxNamespaceHeader, "payments")
	err := newK8sAuthorizer(fakeClient).authorize(context.Background(),
		&authenticationv1.UserInfo{Username: "viewer"}, request, nil)
	require.NoError(t, err)
}

// TestK8sAuthorizer_CacheKeyIncludesRequirements verifies that different
// requirement sets for the same user and namespace produce separate reviews.
func TestK8sAuthorizer_CacheKeyIncludesRequirements(t *testing.T) {
	fakeClient := fake.NewClientset()
	sarCalls := 0
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCalls++
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: true},
		}, nil
	})
	authorizer := newK8sAuthorizer(fakeClient)
	pods := []clientPolicyK8sRequirement{{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}}
	nodes := []clientPolicyK8sRequirement{{Resource: "nodes", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}}
	// A literal "core" group builds a different SubjectAccessReview than the empty group.
	literalCoreGroup := []clientPolicyK8sRequirement{{Resource: "pods", Group: "core", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}}
	request := httptest.NewRequest(http.MethodGet, "/v1/deployments", nil)
	request.Header.Set(stackroxNamespaceHeader, "payments")
	user := &authenticationv1.UserInfo{Username: "viewer"}
	require.NoError(t, authorizer.authorize(context.Background(), user, request, pods))
	require.NoError(t, authorizer.authorize(context.Background(), user, request, nodes))
	require.NoError(t, authorizer.authorize(context.Background(), user, request, literalCoreGroup))
	assert.Equal(t, 3, sarCalls)
	// Repeated checks of the same requirement set hit the cache.
	require.NoError(t, authorizer.authorize(context.Background(), user, request, pods))
	require.NoError(t, authorizer.authorize(context.Background(), user, request, nodes))
	require.NoError(t, authorizer.authorize(context.Background(), user, request, literalCoreGroup))
	assert.Equal(t, 3, sarCalls)
}

func TestK8sAuthorizer_MissingToken(t *testing.T) {
	fakeClient := fake.NewClientset()
	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	// No Authorization header

	_, err := authorizer.authenticate(context.Background(), req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "missing or invalid bearer token")
}

func TestK8sAuthorizer_InvalidToken(t *testing.T) {
	fakeClient := fake.NewClientset()
	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz") // Not Bearer token

	_, err := authorizer.authenticate(context.Background(), req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "missing or invalid bearer token")
}

func TestK8sAuthorizer_TokenAuthenticationFailed(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return unauthenticated
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: false,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer test-token")

	_, err := authorizer.authenticate(context.Background(), req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "token authentication failed")
}

func TestK8sAuthorizer_TokenReviewAPIError(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return API error
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("API server unavailable")
	})

	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer test-token")

	_, err := authorizer.authenticate(context.Background(), req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "performing token review")
	assert.Contains(t, err.Error(), "API server unavailable")
}

func TestK8sAuthorizer_TokenReviewStatusError(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock TokenReview to return status error
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: false,
				Error:         "token has expired",
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer test-token")

	_, err := authorizer.authenticate(context.Background(), req)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "token validation error")
	assert.Contains(t, err.Error(), "token has expired")
}

func TestK8sAuthorizer_AllPermissionsGranted_Namespace(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview - allow all
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: true,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "test-user",
		Groups:   []string{"test-group"},
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(stackroxNamespaceHeader, "test-namespace")

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.NoError(t, err)
}

func TestK8sAuthorizer_AllPermissionsGranted_ClusterWide(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview - allow all
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: true,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "cluster-admin",
		Groups:   []string{"system:masters"},
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	// Set cluster-wide scope header to trigger cluster-wide authorization check
	req.Header.Set(stackroxNamespaceHeader, FullClusterAccessScope)

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.NoError(t, err)
}

func TestK8sAuthorizer_MissingPermission_Namespace(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview - deny "list"
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		createAction := action.(k8sTesting.CreateAction)
		sar := createAction.GetObject().(*authv1.SubjectAccessReview)

		// Allow "get", deny "list" and "watch"
		allowed := sar.Spec.ResourceAttributes.Verb == "get"

		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: allowed,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "limited-user",
		Groups:   []string{"developers"},
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(stackroxNamespaceHeader, "my-namespace")

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.Error(t, err)
	// With parallel execution, any resource could fail first - check for the general pattern.
	assert.Contains(t, err.Error(), `user "limited-user" lacks LIST permission for resource`)
}

func TestK8sAuthorizer_MissingPermission_ClusterWide(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview - allow "get", deny "list"
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		createAction := action.(k8sTesting.CreateAction)
		sar := createAction.GetObject().(*authv1.SubjectAccessReview)

		// Allow "get", deny "list"
		allowed := sar.Spec.ResourceAttributes.Verb == "get"

		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: allowed,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "namespace-admin",
		Groups:   []string{"admins"},
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	// Set cluster-wide scope header to trigger cluster-wide authorization check
	req.Header.Set(stackroxNamespaceHeader, FullClusterAccessScope)

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.Error(t, err)
	// With parallel execution, any resource could fail first - check for the general pattern.
	assert.Contains(t, err.Error(), `user "namespace-admin" lacks cluster-wide LIST permission for resource`)
}

func TestK8sAuthorizer_SubjectAccessReviewError(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview to return error
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("API server unavailable")
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "test-user",
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(stackroxNamespaceHeader, "test-namespace")

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "API server unavailable")
}

func TestK8sAuthorizer_SubjectAccessReviewEvaluationError(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Mock SubjectAccessReview: Allowed = true but with an EvaluationError.
	// performSubjectAccessReview should return a 500 error instead of treating it as denial.
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed:         true,
				EvaluationError: "some evaluation error from API server",
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	userInfo := &authenticationv1.UserInfo{
		Username: "test-user",
		Groups:   []string{"test-group"},
	}

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(stackroxNamespaceHeader, "test-namespace")

	err := authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "authorization evaluation error")
	assert.Contains(t, err.Error(), "some evaluation error from API server")

	// Verify it's a 500 Internal Server Error
	httpErr, ok := err.(pkghttputil.HTTPError)
	assert.True(t, ok, "error should be an HTTPError")
	assert.Equal(t, http.StatusInternalServerError, httpErr.HTTPStatusCode())
}

func TestK8sAuthorizer_CachingBehavior(t *testing.T) {
	fakeClient := fake.NewClientset()

	sarCallCount := 0
	tokenReviewCallCount := 0

	// Mock TokenReview
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		tokenReviewCallCount++
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User: authenticationv1.UserInfo{
					Username: "test-user",
					UID:      "test-uid",
					Groups:   []string{"test-group"},
				},
			},
		}, nil
	})

	// Mock SubjectAccessReview - allow all and count calls
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCallCount++
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: true,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set(stackroxNamespaceHeader, "test-namespace")

	// First request - should perform TokenReview and SAR checks
	userInfo, err := authorizer.authenticate(context.Background(), req)
	assert.NoError(t, err)
	err = authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)
	assert.NoError(t, err)

	firstSARCallCount := sarCallCount
	firstTokenReviewCallCount := tokenReviewCallCount

	// Verify we made at least one SAR call on first authorization
	assert.Greater(t, firstSARCallCount, 0, "First authorization should perform at least one SAR call")

	// Second request with same token and namespace - should use cache
	userInfo, err = authorizer.authenticate(context.Background(), req)
	assert.NoError(t, err)
	err = authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)
	assert.NoError(t, err)

	// Both SAR and TokenReview calls should NOT increase (all cached)
	assert.Equal(t, firstSARCallCount, sarCallCount, "Second authorization should use cached SAR results")
	assert.Equal(t, firstTokenReviewCallCount, tokenReviewCallCount, "TokenReview should use cached results")
}

func TestK8sAuthorizer_CachingBehavior_Denied(t *testing.T) {
	fakeClient := fake.NewClientset()

	sarCallCount := 0
	tokenReviewCallCount := 0

	// Mock TokenReview
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		tokenReviewCallCount++
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User: authenticationv1.UserInfo{
					Username: "test-user",
					UID:      "test-uid",
					Groups:   []string{"test-group"},
				},
			},
		}, nil
	})

	// Mock SubjectAccessReview - deny all
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCallCount++
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{
				Allowed: false,
			},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set(stackroxNamespaceHeader, "test-namespace")

	// First request - should perform TokenReview and SAR checks, then be denied
	userInfo, err := authorizer.authenticate(context.Background(), req)
	assert.NoError(t, err)
	err = authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "lacks")

	firstSARCallCount := sarCallCount
	firstTokenReviewCallCount := tokenReviewCallCount

	// Verify we made at least one SAR call on first authorization
	assert.Greater(t, firstSARCallCount, 0, "First authorization should perform at least one SAR call")

	// Second request with same token and namespace - should use cached denial
	userInfo, err = authorizer.authenticate(context.Background(), req)
	assert.NoError(t, err)
	err = authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "lacks")

	// Both SAR and TokenReview calls should NOT increase (all cached)
	assert.Equal(t, firstSARCallCount, sarCallCount, "Second authorization should use cached SAR denial results")
	assert.Equal(t, firstTokenReviewCallCount, tokenReviewCallCount, "TokenReview should use cached results")
}

// TestK8sAuthorizer_CacheKeyIncludesUsername verifies that two users with identical
// groups and empty UIDs, as Kubernetes permits, never share a cached authorization
// decision: each username's RoleBindings must be evaluated by its own SAR.
func TestK8sAuthorizer_CacheKeyIncludesUsername(t *testing.T) {
	fakeClient := fake.NewClientset()

	// Two tokens authenticate as different usernames that share groups and lack a UID.
	users := map[string]authenticationv1.UserInfo{
		"alice-token": {Username: "alice", Groups: []string{"devs"}},
		"bob-token":   {Username: "bob", Groups: []string{"devs"}},
	}
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		review := action.(k8sTesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		return true, &authenticationv1.TokenReview{
			Status: authenticationv1.TokenReviewStatus{Authenticated: true, User: users[review.Spec.Token]},
		}, nil
	})

	// The SAR decision depends on the requesting username, as RoleBindings do.
	sarCalls := 0
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCalls++
		sar := action.(k8sTesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: sar.Spec.User == "alice"},
		}, nil
	})

	authorizer := newK8sAuthorizer(fakeClient)

	authorizeAs := func(token string) error {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(stackroxNamespaceHeader, "test-namespace")
		userInfo, err := authorizer.authenticate(context.Background(), req)
		require.NoError(t, err)
		return authorizer.authorize(context.Background(), userInfo, req, testK8sRequirements)
	}

	// Alice is allowed and cached under her identity; bob must not reuse her decision.
	require.NoError(t, authorizeAs("alice-token"))
	require.Error(t, authorizeAs("bob-token"), "bob must not inherit alice's cached authorization")

	firstRound := sarCalls
	require.NoError(t, authorizeAs("alice-token"))
	require.Error(t, authorizeAs("bob-token"))
	assert.Equal(t, firstRound, sarCalls, "repeated checks must hit the per-user cache")
}

func TestK8sAuthorizer_TokenReviewCaching(t *testing.T) {
	t.Run("successful TokenReview is cached", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		tokenReviewCallCount := 0

		// Mock TokenReview to return authenticated
		fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			tokenReviewCallCount++
			return true, &authenticationv1.TokenReview{
				Status: authenticationv1.TokenReviewStatus{
					Authenticated: true,
					User: authenticationv1.UserInfo{
						Username: "test-user",
						Groups:   []string{"test-group"},
					},
				},
			}, nil
		})

		authorizer := newK8sAuthorizer(fakeClient)

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer test-token")

		// First request
		_, err := authorizer.authenticate(context.Background(), req)
		assert.NoError(t, err)
		assert.Equal(t, 1, tokenReviewCallCount, "First request should perform TokenReview")

		// Second request with same token - should use cached TokenReview
		_, err = authorizer.authenticate(context.Background(), req)
		assert.NoError(t, err)
		assert.Equal(t, 1, tokenReviewCallCount, "Second request should use cached TokenReview")
	})

	t.Run("failed TokenReview is NOT cached", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		tokenReviewCallCount := 0

		// Mock TokenReview to return unauthenticated
		fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			tokenReviewCallCount++
			return true, &authenticationv1.TokenReview{
				Status: authenticationv1.TokenReviewStatus{
					Authenticated: false,
				},
			}, nil
		})

		authorizer := newK8sAuthorizer(fakeClient)

		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set("Authorization", "Bearer invalid-token")

		// First request - should fail
		_, err := authorizer.authenticate(context.Background(), req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "token authentication failed")
		assert.Equal(t, 1, tokenReviewCallCount, "First request should perform TokenReview")

		// Second request with same token - should perform TokenReview again (not cached)
		_, err = authorizer.authenticate(context.Background(), req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "token authentication failed")
		assert.Equal(t, 2, tokenReviewCallCount, "Second request should perform TokenReview again (failures not cached)")
	})
}

func TestK8sAuthorizer_TokenReviewCoalescing(t *testing.T) {
	t.Run("concurrent TokenReview requests for same token make only one API call", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		var callCount atomic.Int32
		var wg sync.WaitGroup

		// Barrier to keep the TokenReview in-flight while goroutines start.
		// This ensures deterministic coalescing behavior without relying on timing.
		barrier := make(chan struct{})

		fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			callCount.Add(1)
			// Block until test signals all goroutines have started
			<-barrier
			return true, &authenticationv1.TokenReview{
				Status: authenticationv1.TokenReviewStatus{
					Authenticated: true,
					User: authenticationv1.UserInfo{
						Username: "test-user",
						UID:      "test-uid",
						Groups:   []string{"test-group"},
					},
				},
			}, nil
		})

		authorizer := newK8sAuthorizer(fakeClient)

		const numGoroutines = 10
		results := make([]*authenticationv1.UserInfo, numGoroutines)
		errs := make([]error, numGoroutines)

		// Use a separate WaitGroup to track when all goroutines have started
		var startWg sync.WaitGroup
		startWg.Add(numGoroutines)

		// Launch concurrent requests with the same token
		for i := range numGoroutines {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				startWg.Done() // Signal this goroutine has started
				req := httptest.NewRequest(http.MethodGet, "/test", nil)
				req.Header.Set("Authorization", "Bearer same-token")
				results[idx], errs[idx] = authorizer.authenticate(context.Background(), req)
			}(i)
		}

		// Wait for all goroutines to start, then release the barrier
		startWg.Wait()
		close(barrier)
		wg.Wait()

		// Verify only ONE TokenReview API call was made
		assert.Equal(t, int32(1), callCount.Load(),
			"expected exactly 1 TokenReview call for %d concurrent requests", numGoroutines)

		// Verify all goroutines got the same result
		for i := range numGoroutines {
			require.NoError(t, errs[i])
			assert.Equal(t, "test-user", results[i].Username)
		}
	})
}

func TestK8sAuthorizer_AuthorizationCoalescing(t *testing.T) {
	t.Run("concurrent authorization requests for same user/namespace make only one set of SAR calls", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		var sarCallCount atomic.Int32
		var wg sync.WaitGroup

		// Barrier to keep the SAR in-flight while goroutines start.
		// This ensures deterministic coalescing behavior without relying on timing.
		barrier := make(chan struct{})

		fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			sarCallCount.Add(1)
			// Block until test signals all goroutines have started
			<-barrier
			return true, &authv1.SubjectAccessReview{
				Status: authv1.SubjectAccessReviewStatus{
					Allowed: true,
				},
			}, nil
		})

		// A single requirement keeps the expected SAR call count at one.
		requirements := []clientPolicyK8sRequirement{
			{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
		}
		authorizer := newK8sAuthorizer(fakeClient)

		userInfo := &authenticationv1.UserInfo{
			Username: "test-user",
			UID:      "test-uid",
			Groups:   []string{"test-group"},
		}

		const numGoroutines = 10
		errs := make([]error, numGoroutines)

		// Use a separate WaitGroup to track when all goroutines have started
		var startWg sync.WaitGroup
		startWg.Add(numGoroutines)

		// Launch concurrent authorize requests for the same user/namespace
		for i := range numGoroutines {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				startWg.Done() // Signal this goroutine has started
				req := httptest.NewRequest(http.MethodGet, "/test", nil)
				req.Header.Set(stackroxNamespaceHeader, "test-namespace")
				errs[idx] = authorizer.authorize(context.Background(), userInfo, req, requirements)
			}(i)
		}

		// Wait for all goroutines to start, then release the barrier
		startWg.Wait()
		close(barrier)
		wg.Wait()

		// Verify only ONE SubjectAccessReview API call was made (1 resource × 1 verb)
		// All concurrent requests share the same singleflight execution.
		assert.Equal(t, int32(1), sarCallCount.Load(),
			"expected exactly 1 SAR call for %d concurrent requests", numGoroutines)

		// Verify all goroutines got success
		for i := range numGoroutines {
			assert.NoError(t, errs[i])
		}
	})

	t.Run("forbidden responses are cached and coalesced", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		var sarCallCount atomic.Int32
		var wg sync.WaitGroup

		// Barrier to keep the SAR in-flight while goroutines start.
		barrier := make(chan struct{})

		fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			sarCallCount.Add(1)
			<-barrier
			// Return Forbidden: Allowed=false with no EvaluationError
			return true, &authv1.SubjectAccessReview{
				Status: authv1.SubjectAccessReviewStatus{
					Allowed: false,
					Denied:  true,
					Reason:  "forbidden by policy",
				},
			}, nil
		})

		// A single requirement keeps the expected SAR call count at one.
		requirements := []clientPolicyK8sRequirement{
			{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
		}
		authorizer := newK8sAuthorizer(fakeClient)

		userInfo := &authenticationv1.UserInfo{
			Username: "test-user",
			UID:      "test-uid",
			Groups:   []string{"test-group"},
		}

		const numGoroutines = 10
		errs := make([]error, numGoroutines)

		var startWg sync.WaitGroup
		startWg.Add(numGoroutines)

		for i := range numGoroutines {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				startWg.Done()
				req := httptest.NewRequest(http.MethodGet, "/test", nil)
				req.Header.Set(stackroxNamespaceHeader, "test-namespace")
				errs[idx] = authorizer.authorize(context.Background(), userInfo, req, requirements)
			}(i)
		}

		startWg.Wait()
		close(barrier)
		wg.Wait()

		// All concurrent callers should have shared a single SAR and observed Forbidden
		assert.Equal(t, int32(1), sarCallCount.Load(),
			"expected exactly 1 SAR call for %d concurrent forbidden requests", numGoroutines)

		for i := range numGoroutines {
			require.Errorf(t, errs[i], "expected forbidden error for goroutine %d", i)
			assert.Contains(t, errs[i].Error(), "lacks")
		}

		// Call authorize again for the same user/namespace - should use cached forbidden result
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set(stackroxNamespaceHeader, "test-namespace")
		err := authorizer.authorize(context.Background(), userInfo, req, requirements)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lacks")
		assert.Equal(t, int32(1), sarCallCount.Load(), "forbidden results should be cached; expected no new SAR calls")
	})

	t.Run("transient errors are not cached", func(t *testing.T) {
		fakeClient := fake.NewClientset()
		var sarCallCount atomic.Int32
		shouldFail := true

		fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
			sarCallCount.Add(1)
			if shouldFail {
				return true, nil, errors.New("transient authz backend error")
			}
			// Success path
			return true, &authv1.SubjectAccessReview{
				Status: authv1.SubjectAccessReviewStatus{
					Allowed: true,
				},
			}, nil
		})

		// A single requirement keeps the expected SAR call count at one.
		requirements := []clientPolicyK8sRequirement{
			{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
		}
		authorizer := newK8sAuthorizer(fakeClient)

		userInfo := &authenticationv1.UserInfo{
			Username: "test-user",
			UID:      "test-uid",
			Groups:   []string{"test-group"},
		}

		// First request fails with transient error
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set(stackroxNamespaceHeader, "test-namespace")
		err := authorizer.authorize(context.Background(), userInfo, req, requirements)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "transient authz backend error")

		firstCallCount := sarCallCount.Load()
		assert.Equal(t, int32(1), firstCallCount, "first request should make exactly 1 SAR call")

		// Second request - because transient errors should not be cached,
		// it should trigger another SAR call.
		shouldFail = false

		req = httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set(stackroxNamespaceHeader, "test-namespace")
		err = authorizer.authorize(context.Background(), userInfo, req, requirements)
		require.NoError(t, err, "expected success after transient error was resolved")

		// We should have observed at least one more SAR call, proving errors were not cached
		assert.Greater(t, sarCallCount.Load(), firstCallCount, "transient errors must not be cached")
	})
}

func TestAuthzCacheKeyStringDistinguishesIdentityFields(t *testing.T) {
	// With unquoted concatenation both keys render as "alice+++devs+payments".
	plusInName := authzCacheKey{username: "alice+", userGroups: "devs", namespace: "payments"}
	plusInGroups := authzCacheKey{username: "alice", userGroups: "+devs", namespace: "payments"}
	require.NotEqual(t, plusInName.String(), plusInGroups.String(),
		"distinct identities must not share a singleflight key")
}

// blockingSARClient blocks every SubjectAccessReview until released, tracking
// how many run concurrently. Overriding the typed interface is required because
// the fake clientset runs its reactors under a lock, which would serialize the
// checks and let a blocking reactor deadlock.
type blockingSARClient struct {
	kubernetes.Interface

	inflight    atomic.Int32
	maxInflight atomic.Int32
	totalCalls  atomic.Int32
	release     chan struct{}
}

func (c *blockingSARClient) AuthorizationV1() typedauthv1.AuthorizationV1Interface {
	return &blockingSARAuth{AuthorizationV1Interface: c.Interface.AuthorizationV1(), client: c}
}

type blockingSARAuth struct {
	typedauthv1.AuthorizationV1Interface
	client *blockingSARClient
}

func (a *blockingSARAuth) SubjectAccessReviews() typedauthv1.SubjectAccessReviewInterface {
	return &blockingSARs{SubjectAccessReviewInterface: a.AuthorizationV1Interface.SubjectAccessReviews(), client: a.client}
}

type blockingSARs struct {
	typedauthv1.SubjectAccessReviewInterface
	client *blockingSARClient
}

func (s *blockingSARs) Create(context.Context, *authv1.SubjectAccessReview, metav1.CreateOptions) (*authv1.SubjectAccessReview, error) {
	c := s.client
	c.totalCalls.Add(1)
	current := c.inflight.Add(1)
	for {
		observed := c.maxInflight.Load()
		if current <= observed || c.maxInflight.CompareAndSwap(observed, current) {
			break
		}
	}
	<-c.release
	c.inflight.Add(-1)
	return &authv1.SubjectAccessReview{
		Status: authv1.SubjectAccessReviewStatus{Allowed: true},
	}, nil
}

// manyRequirements builds a requirement set with count checks, exceeding the
// concurrency limit of checkAllPermissions.
func manyRequirements(count int) []clientPolicyK8sRequirement {
	requirements := make([]clientPolicyK8sRequirement, 0, count)
	for i := range count {
		requirements = append(requirements, clientPolicyK8sRequirement{
			Resource: fmt.Sprintf("resource%d", i), Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace,
		})
	}
	return requirements
}

// TestK8sAuthorizer_BoundedConcurrentSubjectAccessReviews verifies that
// checkAllPermissions keeps at most maxConcurrentAuthzChecks reviews in flight
// while still running every check.
func TestK8sAuthorizer_BoundedConcurrentSubjectAccessReviews(t *testing.T) {
	client := &blockingSARClient{Interface: fake.NewClientset(), release: make(chan struct{})}
	authorizer := newK8sAuthorizer(client)
	// The in-flight reviews ignore their context and block until release, so
	// every exit — including a failed scheduling assertion that never reaches
	// the explicit release — must free them.
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(client.release) }) }
	t.Cleanup(release)

	request := httptest.NewRequest(http.MethodGet, "/test", nil)
	request.Header.Set(stackroxNamespaceHeader, "test-namespace")

	errCh := make(chan error, 1)
	go func() {
		errCh <- authorizer.authorize(context.Background(), &authenticationv1.UserInfo{Username: "test-user"},
			request, manyRequirements(2*maxConcurrentAuthzChecks))
	}()

	// Blocked reviews accumulate up to the limit while the scheduler holds back
	// the rest.
	require.Eventually(t, func() bool {
		return client.inflight.Load() == maxConcurrentAuthzChecks
	}, 10*time.Second, 10*time.Millisecond, "the checks must reach the concurrency limit")
	require.Never(t, func() bool {
		return client.inflight.Load() > maxConcurrentAuthzChecks
	}, 100*time.Millisecond, time.Millisecond, "the concurrency limit must hold")

	release()
	require.NoError(t, <-errCh)
	assert.EqualValues(t, 2*maxConcurrentAuthzChecks, client.totalCalls.Load(), "every check must still run")
	assert.EqualValues(t, maxConcurrentAuthzChecks, client.maxInflight.Load())
}

// TestK8sAuthorizer_DenialShortCircuitsRemainingChecks verifies that a denial
// stops scheduling the remaining checks and remains the reported error, instead
// of being replaced by the context cancellation of the skipped checks.
func TestK8sAuthorizer_DenialShortCircuitsRemainingChecks(t *testing.T) {
	fakeClient := fake.NewClientset()
	sarCalls := &atomic.Int32{}
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCalls.Add(1)
		return true, &authv1.SubjectAccessReview{
			Status: authv1.SubjectAccessReviewStatus{Allowed: false},
		}, nil
	})

	request := httptest.NewRequest(http.MethodGet, "/test", nil)
	request.Header.Set(stackroxNamespaceHeader, "test-namespace")

	err := newK8sAuthorizer(fakeClient).authorize(context.Background(),
		&authenticationv1.UserInfo{Username: "denied-user"}, request, manyRequirements(2*maxConcurrentAuthzChecks))

	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, pkghttputil.StatusFromError(err))
	assert.Contains(t, err.Error(), `user "denied-user" lacks GET permission for resource`)
	// Scheduling stops once a denial is recorded, and errgroup cancels the group
	// context before freeing a scheduler slot, so the in-flight batch bounds the
	// total number of SubjectAccessReviews.
	assert.LessOrEqual(t, int(sarCalls.Load()), maxConcurrentAuthzChecks)
}
