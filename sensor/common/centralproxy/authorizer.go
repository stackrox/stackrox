package centralproxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/coalescer"
	"github.com/stackrox/rox/pkg/expiringcache"
	"github.com/stackrox/rox/pkg/grpc/authn"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/telemetry/phonehome"
	"golang.org/x/sync/errgroup"
	authenticationv1 "k8s.io/api/authentication/v1"
	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	stackroxNamespaceHeader = "ACS-AUTH-NAMESPACE-SCOPE"
	defaultCacheTTL         = 3 * time.Minute
	// k8sAPITimeout is the maximum time allowed for Kubernetes API calls (TokenReview, SubjectAccessReview).
	// This ensures that API calls don't hang indefinitely when all callers have cancelled.
	k8sAPITimeout = 30 * time.Second
	// maxConcurrentAuthzChecks bounds the parallel SubjectAccessReview checks of a
	// single authorization. The default console policy issues 18 checks and stays
	// fully parallel; the bound keeps larger administrator-configured policies from
	// spawning goroutines that would mostly queue on the client's rate limiter.
	maxConcurrentAuthzChecks = 20
)

// authzCacheKey uniquely identifies an authorization check for caching.
// It includes username, UID, and groups to avoid over-permissive cache hits when
// different tokens for the same username have different group memberships.
// Kubernetes permits an empty UID, so the username is required to keep users with
// identical groups from sharing an authorization decision. The requirements
// fingerprint keeps grants with different Kubernetes requirements from sharing
// a decision.
type authzCacheKey struct {
	username     string
	uid          string
	userGroups   string // Joined group names
	namespace    string
	requirements string // Fingerprint of the checked requirement set
}

// String returns a string representation of the cache key for use with singleflight.
// Each field is quoted so an identity containing the '+' separator cannot
// render the same key as different field values.
func (k authzCacheKey) String() string {
	return fmt.Sprintf("%q+%q+%q+%q+%q", k.username, k.uid, k.userGroups, k.namespace, k.requirements)
}

// authzResult wraps the authorization result for caching.
// The zero value (nil error) represents successful authorization.
type authzResult struct {
	err error
}

// k8sAuthorizer verifies that a bearer token has the required Kubernetes permissions.
// It validates tokens using TokenReview and checks the client policy's Kubernetes
// requirements using SubjectAccessReview.
type k8sAuthorizer struct {
	client     kubernetes.Interface
	tokenCache expiringcache.Cache[string, *authenticationv1.UserInfo]
	authzCache expiringcache.Cache[authzCacheKey, authzResult]
	// tokenReviewGroup coalesces concurrent authentication requests for the same token.
	tokenReviewGroup *coalescer.Coalescer[*authenticationv1.UserInfo]
	// authzGroup coalesces concurrent authorization requests for the same user/namespace.
	authzGroup *coalescer.Coalescer[authzResult]
}

// newK8sAuthorizer creates a new Kubernetes-based authorizer with TokenReview and
// SubjectAccessReview caching.
func newK8sAuthorizer(client kubernetes.Interface) *k8sAuthorizer {
	return &k8sAuthorizer{
		client:           client,
		tokenCache:       expiringcache.NewExpiringCache[string, *authenticationv1.UserInfo](defaultCacheTTL),
		authzCache:       expiringcache.NewExpiringCache[authzCacheKey, authzResult](defaultCacheTTL),
		tokenReviewGroup: coalescer.New[*authenticationv1.UserInfo](),
		authzGroup:       coalescer.New[authzResult](),
	}
}

// formatForbiddenErr creates a consistent forbidden error message for authorization failures.
func formatForbiddenErr(user, verb string, requirement clientPolicyK8sRequirement, namespace string) error {
	// Uppercase the verb for readability.
	verb = strings.ToUpper(verb)

	if requirement.Scope == k8sRequirementScopeCluster || namespace == FullClusterAccessScope {
		return pkghttputil.Errorf(
			http.StatusForbidden,
			"user %q lacks cluster-wide %s permission for resource %q",
			user, verb, requirement.String(),
		)
	}
	return pkghttputil.Errorf(
		http.StatusForbidden,
		"user %q lacks %s permission for resource %q in namespace %q",
		user, verb, requirement.String(), namespace,
	)
}

// authenticate validates the bearer token using TokenReview and returns user information.
// Successful authentications are cached and concurrent requests are coalesced to reduce load
// on the Kubernetes API server.
func (a *k8sAuthorizer) authenticate(ctx context.Context, r *http.Request) (*authenticationv1.UserInfo, error) {
	token, err := extractBearerToken(r)
	if err != nil {
		incrementAuthentication(authnResultError)
		return nil, err
	}

	// Fast path: check cache first.
	if userInfo, ok := a.tokenCache.Get(token); ok {
		incrementAuthentication(authnResultCacheHit)
		return userInfo, nil
	}

	// Slow path: coalesce concurrent authentication requests for the same token.
	return a.tokenReviewGroup.Coalesce(ctx, token, func() (*authenticationv1.UserInfo, error) { //nolint:wrapcheck
		// Double-check cache inside coalesce to avoid redundant API calls.
		if userInfo, ok := a.tokenCache.Get(token); ok {
			incrementAuthentication(authnResultCacheHit)
			return userInfo, nil
		}

		// Use a background context with timeout to ensure the shared function is independent
		// of the initial request context while still having a bounded lifetime.
		ctx, cancel := context.WithTimeout(context.Background(), k8sAPITimeout)
		defer cancel()
		userInfo, err := a.validateToken(ctx, token)
		if err != nil {
			incrementAuthentication(authnResultError)
			return nil, err
		}

		a.tokenCache.Add(token, userInfo)
		incrementAuthentication(authnResultSuccess)
		return userInfo, nil
	})
}

func extractBearerToken(r *http.Request) (string, error) {
	headers := phonehome.Headers(r.Header)
	token := authn.ExtractToken(&headers, "Bearer")
	if token == "" {
		return "", pkghttputil.NewError(http.StatusUnauthorized, "missing or invalid bearer token")
	}
	return token, nil
}

// validateToken validates the bearer token using TokenReview and returns user information.
func (a *k8sAuthorizer) validateToken(ctx context.Context, token string) (*authenticationv1.UserInfo, error) {
	tokenReview := &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{
			Token: token,
		},
	}

	result, err := a.client.AuthenticationV1().TokenReviews().Create(ctx, tokenReview, metav1.CreateOptions{})
	if err != nil {
		return nil, pkghttputil.Errorf(http.StatusInternalServerError, "performing token review: %v", err)
	}

	if result.Status.Error != "" {
		return nil, pkghttputil.Errorf(http.StatusUnauthorized, "token validation error: %s", result.Status.Error)
	}

	if !result.Status.Authenticated {
		return nil, pkghttputil.NewError(http.StatusUnauthorized, "token authentication failed")
	}

	return &result.Status.User, nil
}

// authorize checks that the authenticated user passes the requirements of the
// grants that admit the request. The namespace header selects the review scope:
//   - Empty (permission discovery): cluster-scoped requirements are reviewed
//     cluster-wide; namespace-scoped requirements cannot bind to a namespace
//     and contribute no review.
//   - Specific namespace: namespace-scoped requirements are reviewed in the
//     namespace.
//   - FullClusterAccessScope ("*"): all requirements are reviewed cluster-wide.
//
// Cluster-scoped requirements are always reviewed cluster-wide, mirroring access
// to cluster-scoped resources such as nodes. Grants without requirements perform
// no review. Successful authorizations are cached and concurrent requests are
// coalesced to reduce load on the Kubernetes API server.
func (a *k8sAuthorizer) authorize(ctx context.Context, userInfo *authenticationv1.UserInfo, r *http.Request,
	requirements []clientPolicyK8sRequirement,
) error {
	namespace := r.Header.Get(stackroxNamespaceHeader)
	if len(requirements) == 0 {
		if namespace == "" {
			incrementAuthorization(authzResultSkipped)
		}
		return nil
	}
	if namespace == "" {
		// Without a namespace header the request is permission discovery, and
		// only cluster-scoped requirements can still gate it: namespace-scoped
		// requirements have no namespace to be reviewed in.
		requirements = clusterScopedRequirements(requirements)
		if len(requirements) == 0 {
			incrementAuthorization(authzResultSkipped)
			return nil
		}
	}

	// Fast path: check cache first.
	cacheKey := a.buildAuthzCacheKey(userInfo, namespace, requirements)
	if cached, ok := a.authzCache.Get(cacheKey); ok {
		incrementAuthorization(authzResultCacheHit)
		return cached.err
	}

	// Slow path: coalesce concurrent authorization requests for the same user/namespace.
	cached, err := a.authzGroup.Coalesce(ctx, cacheKey.String(), func() (authzResult, error) {
		// Double-check cache inside coalesce to avoid redundant API calls.
		if cached, ok := a.authzCache.Get(cacheKey); ok {
			incrementAuthorization(authzResultCacheHit)
			return cached, nil
		}

		log.Debugf("Authorization cache miss for user %q (uid=%q) in namespace %q", userInfo.Username, userInfo.UID, namespace)

		// Use a background context with timeout to ensure the shared function is independent
		// of the initial request context while still having a bounded lifetime.
		ctx, cancel := context.WithTimeout(context.Background(), k8sAPITimeout)
		defer cancel()
		result := a.checkAllPermissions(ctx, userInfo, namespace, requirements)
		// Only cache successful authorizations and permission denials (403 Forbidden).
		// Transient errors should not be cached so callers can retry.
		switch pkghttputil.StatusFromError(result.err) {
		case http.StatusOK:
			a.authzCache.Add(cacheKey, result)
			incrementAuthorization(authzResultSuccess)
		case http.StatusForbidden:
			a.authzCache.Add(cacheKey, result)
			incrementAuthorization(authzResultDenied)
		default:
			incrementAuthorization(authzResultError)
		}

		return result, nil
	})
	if err != nil {
		return err //nolint:wrapcheck
	}
	return cached.err
}

// clusterScopedRequirements drops the requirements that need a namespace to be
// reviewed in, leaving the ones a scope-less request can still gate on.
func clusterScopedRequirements(requirements []clientPolicyK8sRequirement) []clientPolicyK8sRequirement {
	scoped := make([]clientPolicyK8sRequirement, 0, len(requirements))
	for _, requirement := range requirements {
		if requirement.Scope == k8sRequirementScopeCluster {
			scoped = append(scoped, requirement)
		}
	}
	return scoped
}

// buildAuthzCacheKey creates a cache key for authorization based on user identity,
// namespace, and the checked requirement set.
func (a *k8sAuthorizer) buildAuthzCacheKey(userInfo *authenticationv1.UserInfo, namespace string,
	requirements []clientPolicyK8sRequirement,
) authzCacheKey {
	// Sort groups to make the cache key order-independent.
	sortedGroups := append([]string(nil), userInfo.Groups...)
	slices.Sort(sortedGroups)

	return authzCacheKey{
		username:     userInfo.Username,
		uid:          userInfo.UID,
		userGroups:   strings.Join(sortedGroups, "|"),
		namespace:    namespace,
		requirements: k8sRequirementsFingerprint(requirements),
	}
}

// checkAllPermissions runs all SubjectAccessReview checks in parallel, with at
// most maxConcurrentAuthzChecks running at a time.
func (a *k8sAuthorizer) checkAllPermissions(ctx context.Context, userInfo *authenticationv1.UserInfo,
	namespace string, requirements []clientPolicyK8sRequirement,
) authzResult {
	// Use errgroup with context cancellation to short-circuit on first error/denial.
	g, groupCtx := errgroup.WithContext(ctx)
	g.SetLimit(maxConcurrentAuthzChecks)

	for _, requirement := range requirements {
		for _, verb := range requirement.Verbs {
			// A check already failed or the sweep deadline expired; stop
			// scheduling and keep the original error rather than reporting the
			// context cancellation.
			if groupCtx.Err() != nil {
				err := g.Wait()
				if err == nil {
					// Every started check can succeed before the deadline ends
					// the sweep with checks still unscheduled; an incomplete
					// sweep must not authorize.
					err = groupCtx.Err()
				}
				return authzResult{err: err}
			}
			g.Go(func() error {
				// A slot may free only after cancellation, in which case the
				// check is moot; errgroup keeps the first (original) error.
				if groupCtx.Err() != nil {
					return groupCtx.Err()
				}
				allowed, err := a.performSubjectAccessReview(groupCtx, userInfo, verb, namespace, requirement)
				if err != nil {
					return pkghttputil.Errorf(http.StatusInternalServerError,
						"checking %s permission for %q: %v", verb, requirement, err)
				}
				if !allowed {
					return formatForbiddenErr(userInfo.Username, verb, requirement, namespace)
				}
				return nil
			})
		}
	}

	return authzResult{err: g.Wait()}
}

// performSubjectAccessReview performs a SubjectAccessReview API call.
func (a *k8sAuthorizer) performSubjectAccessReview(ctx context.Context, userInfo *authenticationv1.UserInfo,
	verb, namespace string, requirement clientPolicyK8sRequirement,
) (bool, error) {
	// In SubjectAccessReview an empty namespace means full cluster access.
	// Cluster-scoped requirements always review cluster-wide.
	namespaceScope := namespace
	if requirement.Scope == k8sRequirementScopeCluster || namespace == FullClusterAccessScope {
		namespaceScope = ""
	}

	sar := &authv1.SubjectAccessReview{
		Spec: authv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			Groups: userInfo.Groups,
			UID:    userInfo.UID,
			ResourceAttributes: &authv1.ResourceAttributes{
				Namespace: namespaceScope,
				Verb:      verb,
				Resource:  requirement.Resource,
				Group:     requirement.Group,
			},
		},
	}

	result, err := a.client.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, errors.Wrap(err, "performing subject access review")
	}

	if result.Status.EvaluationError != "" {
		return false, errors.Errorf("authorization evaluation error: %s", result.Status.EvaluationError)
	}

	return result.Status.Allowed, nil
}
