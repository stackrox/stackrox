package centralproxy

import (
	"context"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/centralsensor"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/k8sutil"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/retryablehttp"
	"github.com/stackrox/rox/pkg/urlfmt"
	"github.com/stackrox/rox/sensor/common"
	"github.com/stackrox/rox/sensor/common/centralcaps"
	"google.golang.org/grpc"
	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/client-go/kubernetes"
)

var (
	log            = logging.LoggerForModule()
	k8sClientQPS   = 50.0
	k8sClientBurst = 100

	_ common.Notifiable           = (*Handler)(nil)
	_ common.CentralGRPCConnAware = (*Handler)(nil)
)

// proxyErrorHandler is the error handler for the reverse proxy.
// It returns 503 for service unavailable errors and 500 for other errors.
func proxyErrorHandler(w http.ResponseWriter, _ *http.Request, err error) {
	log.Errorf("Proxy error: %v", err)
	if errors.Is(err, errServiceUnavailable) {
		http.Error(w, fmt.Sprintf("proxy temporarily unavailable: %v", err), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, fmt.Sprintf("failed to contact central: %v", err), http.StatusInternalServerError)
}

// Handler handles HTTP proxy requests to Central.
type Handler struct {
	centralReachable atomic.Bool
	authorizer       *k8sAuthorizer
	policy           *ClientPolicy
	transport        *scopedTokenTransport
	proxy            *httputil.ReverseProxy
}

// NewProxyHandler creates a new proxy handler that forwards requests to Central.
// Client policy initialization failures do not fail construction: the policy
// retries in the background, and requests fail closed with 503 until a valid
// policy becomes available.
func NewProxyHandler(centralEndpoint string, centralCertificates []*x509.Certificate, clusterIDGetter clusterIDGetter) (*Handler, error) {
	centralBaseURL, err := url.Parse(
		urlfmt.FormatURL(centralEndpoint, urlfmt.HTTPS, urlfmt.NoTrailingSlash),
	)
	if err != nil {
		return nil, errors.Wrap(err, "parsing endpoint")
	}

	baseTransport, err := createBaseTransport(centralBaseURL, centralCertificates)
	if err != nil {
		return nil, errors.Wrap(err, "creating base transport")
	}

	transport := newScopedTokenTransport(baseTransport, clusterIDGetter)

	proxy := &httputil.ReverseProxy{
		Transport:    transport,
		Rewrite:      func(r *httputil.ProxyRequest) { r.SetURL(centralBaseURL) },
		ErrorHandler: proxyErrorHandler,
	}

	restConfig, err := k8sutil.GetK8sInClusterConfig()
	if err != nil {
		return nil, errors.Wrap(err, "getting in-cluster config")
	}
	// Set QPS and Burst to avoid client-side throttling.
	// The default k8s client-go values (QPS=5, Burst=10) are quite conservative
	// and can cause "client-side throttling, not priority and fairness" warnings.
	restConfig.QPS = float32(k8sClientQPS)
	restConfig.Burst = k8sClientBurst
	retryablehttp.ConfigureRESTConfig(restConfig)

	k8sClient, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, errors.Wrap(err, "creating kubernetes client")
	}
	policy := NewClientPolicy(k8sClient)
	if err := policy.EnsureDefaults(context.Background()); err != nil {
		// The initial attempt may hit a transient Kubernetes API outage, and a
		// permanently disabled console proxy must not be its consequence:
		// initialization retries in the background until it succeeds or
		// Sensor teardown, and requests fail closed until then.
		go func() {
			if err := policy.EnsureDefaultsUntilReady(context.Background()); err != nil {
				log.Infof("Stopped retrying proxy client policy initialization: %v", err)
			}
		}()
	}

	return &Handler{
		authorizer: newK8sAuthorizer(k8sClient),
		policy:     policy,
		transport:  transport,
		proxy:      proxy,
	}, nil
}

// SetCentralGRPCClient implements common.CentralGRPCConnAware.
// It sets the gRPC connection used by the token provider to request tokens from Central.
func (h *Handler) SetCentralGRPCClient(cc grpc.ClientConnInterface) {
	h.transport.SetClient(cc)
}

// Notify reacts to sensor going into online/offline mode.
func (h *Handler) Notify(e common.SensorComponentEvent) {
	log.Info(common.LogSensorComponentEvent(e, "Central proxy handler"))
	switch e {
	case common.SensorComponentEventCentralReachable:
		h.centralReachable.Store(true)
	case common.SensorComponentEventOfflineMode:
		h.centralReachable.Store(false)
	}
}

// Stop releases the handler-owned client policy watches. Sensor calls it during
// teardown, after the proxy server has stopped serving requests.
func (h *Handler) Stop() {
	// ClientPolicy.Stop tolerates a nil policy.
	h.policy.Stop()
}

// validateRequest validates the incoming request and returns an error if validation fails.
func (h *Handler) validateRequest(request *http.Request) error {
	if !h.centralReachable.Load() {
		return pkghttputil.NewError(http.StatusServiceUnavailable, "central not reachable")
	}
	return nil
}

// checkInternalTokenAPISupport checks if Central supports the internal token API capability.
// The proxy requires this capability to function; all requests are rejected if unsupported.
func checkInternalTokenAPISupport() error {
	if !centralcaps.Has(centralsensor.InternalTokenAPISupported) {
		return pkghttputil.NewError(http.StatusNotImplemented,
			"proxy to Central is not available; Central does not support the internal token API required by this proxy")
	}
	return nil
}

// permissionDiscoveryPath is the console plugin's permission-discovery route.
// Plugin bundles that predate namespace-scoped permission responses request it
// without the namespace header, so a new Sensor serving an older Central's
// bundle must keep answering it: the request is served with an empty access
// scope, which confines the token it mints to that single route.
const permissionDiscoveryPath = "/v1/mypermissions"

// isPermissionDiscoveryRequest reports whether the request is the console
// plugin's permission-discovery request, which stays compatible with the
// headerless form sent by older plugin bundles.
func isPermissionDiscoveryRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == permissionDiscoveryPath
}

// ServeHTTP handles incoming HTTP requests and proxies them to Central.
func (h *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	start := time.Now()
	result := requestResultSuccess
	defer func() {
		observeProxyRequest(result, time.Since(start))
	}()

	if err := checkInternalTokenAPISupport(); err != nil {
		result = requestResultNotImplemented
		http.Error(writer, err.Error(), pkghttputil.StatusFromError(err))
		return
	}

	if err := h.validateRequest(request); err != nil {
		result = requestResultValidationError
		http.Error(writer, err.Error(), pkghttputil.StatusFromError(err))
		return
	}

	if h.policy == nil {
		result = requestResultConfigError
		http.Error(writer, "proxy policy not configured", http.StatusInternalServerError)
		return
	}
	if !h.policy.isReady() {
		// Checked before bearer authentication: while the policy is still
		// initializing, a TokenReview would usually hit the same unavailable
		// API, answer 500 instead of the promised 503, and spend an API call
		// on every request. The later check inside authorization still fails
		// closed when an update turns the policy invalid mid-flight.
		result = requestResultAuthzError
		http.Error(writer, "client policy is not initialized", http.StatusServiceUnavailable)
		return
	}
	var userInfo *authenticationv1.UserInfo
	grant, err := h.policy.authorizeRequest(request.Context(), request, func() (*authenticationv1.UserInfo, error) {
		if h.authorizer == nil {
			result = requestResultConfigError
			return nil, pkghttputil.NewError(http.StatusInternalServerError, "authorizer not configured")
		}
		var err error
		userInfo, err = h.authorizer.authenticate(request.Context(), request)
		if err != nil {
			result = requestResultAuthnError
		}
		return userInfo, err
	}, func(grant *ClientPolicyGrant) error {
		if h.authorizer == nil {
			return pkghttputil.NewError(http.StatusInternalServerError, "authorizer not configured")
		}
		// A permission-set grant cannot mint a scoped token without the
		// namespace header. Reporting that as a denial lets the evaluation
		// fall through to later entries instead of selecting one the handler
		// must refuse afterwards.
		if request.Header.Get(stackroxNamespaceHeader) == "" && len(grant.AllowedPermissionSets) > 0 &&
			!isPermissionDiscoveryRequest(request) {
			return pkghttputil.NewError(http.StatusForbidden, "namespace scope is required for requests with permission grants")
		}
		return h.authorizer.authorize(request.Context(), userInfo, request, grant.K8sRequirements)
	})
	if err != nil {
		if result == requestResultSuccess {
			result = requestResultAuthzError
			if pkghttputil.StatusFromError(err) == http.StatusUnauthorized {
				result = requestResultAuthnError
			}
		}
		http.Error(writer, err.Error(), pkghttputil.StatusFromError(err))
		return
	}
	permissionSetSupported := centralcaps.Has(centralsensor.CentralProxyPermissionSetTokens)
	legacy := grant.legacyEligible()
	if !permissionSetSupported && !legacy {
		result = requestResultNotImplemented
		http.Error(writer, "Central does not support this proxy client", http.StatusNotImplemented)
		return
	}
	profile := &proxyTokenProfile{
		identity:       grant.AuthType + ":" + grant.Subject,
		permissionSets: grant.AllowedPermissionSets,
		legacy:         !permissionSetSupported && legacy,
	}
	if userInfo == nil {
		profile.clusterScope = FullClusterAccessScope
	} else {
		profile.clusterScope = request.Header.Get(stackroxNamespaceHeader)
	}
	request = request.WithContext(withProxyTokenProfile(request.Context(), profile))

	tracker := pkghttputil.NewStatusTrackingWriter(writer)
	h.proxy.ServeHTTP(tracker, request)

	if statusCode := tracker.GetStatusCode(); statusCode != nil && *statusCode >= http.StatusBadRequest {
		result = requestResultProxyError
	}
}
