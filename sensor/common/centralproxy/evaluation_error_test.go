package centralproxy

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stackrox/rox/pkg/auth/tokens"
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

// delayedEvaluationClient fails SubjectAccessReviews for one resource with an
// evaluation error, but only once the request context is cancelled. The errgroup
// context used by checkAllPermissions cancels exactly when its first error is
// recorded, so the delayed failure deterministically loses the race against a
// concurrent denial instead of relying on scheduler ordering.
type delayedEvaluationClient struct {
	kubernetes.Interface
	resource string
}

func (c *delayedEvaluationClient) AuthorizationV1() typedauthv1.AuthorizationV1Interface {
	return &delayedEvaluationAuth{AuthorizationV1Interface: c.Interface.AuthorizationV1(), resource: c.resource}
}

type delayedEvaluationAuth struct {
	typedauthv1.AuthorizationV1Interface
	resource string
}

func (a *delayedEvaluationAuth) SubjectAccessReviews() typedauthv1.SubjectAccessReviewInterface {
	return &delayedEvaluationSARs{SubjectAccessReviewInterface: a.AuthorizationV1Interface.SubjectAccessReviews(), resource: a.resource}
}

type delayedEvaluationSARs struct {
	typedauthv1.SubjectAccessReviewInterface
	resource string
}

func (s *delayedEvaluationSARs) Create(ctx context.Context, sar *authv1.SubjectAccessReview, _ metav1.CreateOptions) (*authv1.SubjectAccessReview, error) {
	if sar.Spec.ResourceAttributes.Resource != s.resource {
		return s.SubjectAccessReviewInterface.Create(ctx, sar, metav1.CreateOptions{})
	}
	<-ctx.Done()
	return &authv1.SubjectAccessReview{
		Status: authv1.SubjectAccessReviewStatus{EvaluationError: "evaluation failed after the denial"},
	}, nil
}

// TestDeniedTierSuppressingEvaluationErrorFallsThrough pins what happens when
// one tier's SubjectAccessReview checks mix a denial with an evaluation error:
// errgroup keeps the first error, so a denial recorded before a failing check
// suppresses the evaluation error, and the cached denial alone rejects the tier.
// The request then falls through to a narrower tier, which is safe because
// errgroup reports success only when every check of the matched tier evaluated
// allowed: the suppressed error belonged to a tier that the denial already
// conclusively rejected under the requirements' AND semantics.
func TestDeniedTierSuppressingEvaluationErrorFallsThrough(t *testing.T) {
	broad := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
		PermissionSetName: "Broad Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/deployments": {http.MethodGet}},
		// The secrets denial conclusively rejects this tier; the nodes check
		// fails with an evaluation error only after the denial is recorded.
		K8sRequirements: []clientPolicyK8sRequirement{
			{Resource: "secrets", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
			{Resource: "nodes", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
		},
	}}}
	narrow := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
		PermissionSetName: "Narrow Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/deployments": {http.MethodGet}},
		K8sRequirements: []clientPolicyK8sRequirement{
			{Resource: "configmaps", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
		},
	}}}
	policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion,
		Clients: []clientPolicyEntry{broad, narrow}})

	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{Status: authenticationv1.TokenReviewStatus{
			Authenticated: true, User: authenticationv1.UserInfo{Username: "test-user"},
		}}, nil
	})
	sarCalls := &atomic.Int32{}
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCalls.Add(1)
		sar := action.(k8sTesting.CreateAction).GetObject().(*authv1.SubjectAccessReview)
		return true, &authv1.SubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{
			Allowed: sar.Spec.ResourceAttributes.Resource == "configmaps",
		}}, nil
	})
	authorizer := newK8sAuthorizer(&delayedEvaluationClient{Interface: fakeClient, resource: "nodes"})
	fixture, client := policyHandlerFixture(t, authorizer, policy)
	headers := map[string]string{"Authorization": "Bearer kube-token", stackroxNamespaceHeader: "prod"}

	response := fixture.serveHTTP(t, http.MethodGet, "/v1/deployments", headers)
	assert.Equal(t, http.StatusOK, response.Code, "the denied tier falls through to the narrower tier")
	assert.True(t, fixture.proxyCalled)
	require.NotNil(t, client.lastRequest)
	require.Len(t, client.lastRequest.GetPermissionSets(), 1)
	assert.Equal(t, "Narrow Reader", client.lastRequest.GetPermissionSets()[0].GetName(),
		"the request is served only by the tier whose requirements fully evaluated")

	// The denial is cached under the denied tier's requirement set, so the
	// repeat request performs no new SubjectAccessReviews.
	callsAfterFirst := sarCalls.Load()
	response = fixture.serveHTTP(t, http.MethodGet, "/v1/deployments", headers)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, callsAfterFirst, sarCalls.Load(), "the cached denial must serve the repeat request")
}

// TestEvaluationErrorWithoutDenialFailsClosed is the complement of
// TestDeniedTierSuppressingEvaluationErrorFallsThrough: when an evaluation
// error is the tier's only failure, no denial exists to reject the tier, the
// request fails closed, and the error is not cached.
func TestEvaluationErrorWithoutDenialFailsClosed(t *testing.T) {
	policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
		AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
			PermissionSetName: "Custom Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/deployments": {http.MethodGet}},
			K8sRequirements: []clientPolicyK8sRequirement{
				{Resource: "nodes", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace},
			},
		}},
	}}})
	fakeClient := fake.NewClientset()
	fakeClient.PrependReactor("create", "tokenreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{Status: authenticationv1.TokenReviewStatus{
			Authenticated: true, User: authenticationv1.UserInfo{Username: "test-user"},
		}}, nil
	})
	sarCalls := &atomic.Int32{}
	fakeClient.PrependReactor("create", "subjectaccessreviews", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		sarCalls.Add(1)
		return true, &authv1.SubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{
			EvaluationError: "authorizer unavailable",
		}}, nil
	})
	fixture, _ := policyHandlerFixture(t, newK8sAuthorizer(fakeClient), policy)
	headers := map[string]string{"Authorization": "Bearer kube-token", stackroxNamespaceHeader: "prod"}

	response := fixture.serveHTTP(t, http.MethodGet, "/v1/deployments", headers)
	assert.Equal(t, http.StatusInternalServerError, response.Code, "evaluation errors must fail closed")
	assert.False(t, fixture.proxyCalled)
	assert.EqualValues(t, 1, sarCalls.Load())
	response = fixture.serveHTTP(t, http.MethodGet, "/v1/deployments", headers)
	assert.Equal(t, http.StatusInternalServerError, response.Code)
	assert.EqualValues(t, 2, sarCalls.Load(), "evaluation errors must not be cached")
}
