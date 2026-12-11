package centralproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	centralv1 "github.com/stackrox/rox/generated/internalapi/central/v1"
	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/glob"
	"github.com/stackrox/rox/pkg/grpc/requestinfo"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/pods"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/uuid"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
)

const (
	// ClientPolicyConfigMapName is the Sensor namespace ConfigMap holding client policy.
	ClientPolicyConfigMapName = "sensor-central-proxy-clients"
	// ClientPolicyDefaultsConfigMapName holds installation-rendered client policy.
	ClientPolicyDefaultsConfigMapName = "sensor-central-proxy-defaults"
	// ClientPolicyDataKey contains the versioned JSON document.
	ClientPolicyDataKey    = "clients.json"
	clientPolicyVersion    = 1
	maxClientPolicyEntries = 64
)

// Initialization pacing. clientPolicyTimeout bounds a single initialization
// attempt; failed attempts back off from clientPolicyRetryDelay, doubling up
// to clientPolicyMaxRetryDelay. Package variables so tests can shorten them.
var (
	clientPolicyTimeout       = 10 * time.Second
	clientPolicyRetryDelay    = time.Second
	clientPolicyMaxRetryDelay = 30 * time.Second
)

var clientPolicyVariable = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// httpRequestScopesJSONKey names the HTTPRequestScopes JSON field. Its object
// members are map keys, which the scope matcher compares case-sensitively.
const httpRequestScopesJSONKey = "httpRequestScopes"

type clientPolicyDocument struct {
	Version int                 `json:"version"`
	Clients []clientPolicyEntry `json:"clients"`
}

type clientPolicyEntry struct {
	AuthType string               `json:"authType"`
	Subject  string               `json:"subject"`
	CARef    json.RawMessage      `json:"caRef,omitempty"`
	Access   []clientPolicyAccess `json:"access"`
	caRef    clientPolicyCARef
}

type clientPolicyAccess struct {
	PermissionSetID   string                   `json:"permissionSetId,omitempty"`
	PermissionSetName string                   `json:"permissionSetName,omitempty"`
	HTTPScopes        tokens.HTTPRequestScopes `json:"httpRequestScopes"`
	// K8sRequirements holds the Kubernetes permissions the authenticated user
	// must hold for this grant's routes, verified with SubjectAccessReview.
	// Every bearer permission-set grant declares either these or the explicit
	// "any" form below; absence alone is not a valid declaration.
	K8sRequirements []clientPolicyK8sRequirement `json:"k8sRequirements,omitempty"`
	// k8sRequirementsAny holds the explicit "any" declaration, written as the
	// JSON string "any": a grant reviewed without Kubernetes checks. Runtime
	// behavior equals an absent declaration; only the shape differs.
	k8sRequirementsAny bool
}

// clientPolicyAccessJSON mirrors clientPolicyAccess on the wire, routing
// k8sRequirements through RawMessage so the requirements array and the
// explicit "any" string both round-trip.
type clientPolicyAccessJSON struct {
	PermissionSetID   string                   `json:"permissionSetId,omitempty"`
	PermissionSetName string                   `json:"permissionSetName,omitempty"`
	HTTPScopes        tokens.HTTPRequestScopes `json:"httpRequestScopes"`
	K8sRequirements   json.RawMessage          `json:"k8sRequirements,omitempty"`
}

// UnmarshalJSON accepts k8sRequirements as a requirements array, as the string
// "any", or as absent. Every other shape, unknown field, or trailing data is
// an error, mirroring the strictness of the document-level decoding.
func (a *clientPolicyAccess) UnmarshalJSON(data []byte) error {
	var raw clientPolicyAccessJSON
	if err := decodeStrictJSON(data, &raw); err != nil {
		return err
	}
	*a = clientPolicyAccess{
		PermissionSetID:   raw.PermissionSetID,
		PermissionSetName: raw.PermissionSetName,
		HTTPScopes:        raw.HTTPScopes,
	}
	switch string(raw.K8sRequirements) {
	case "", "null":
		return nil
	case `"any"`:
		a.k8sRequirementsAny = true
		return nil
	}
	var requirements []clientPolicyK8sRequirement
	if err := decodeStrictJSON(raw.K8sRequirements, &requirements); err != nil {
		return fmt.Errorf("invalid kubernetes requirements: %w", err)
	}
	a.K8sRequirements = requirements
	return nil
}

func (a clientPolicyAccess) MarshalJSON() ([]byte, error) {
	raw := clientPolicyAccessJSON{
		PermissionSetID:   a.PermissionSetID,
		PermissionSetName: a.PermissionSetName,
		HTTPScopes:        a.HTTPScopes,
	}
	switch {
	case len(a.K8sRequirements) > 0:
		data, err := json.Marshal(a.K8sRequirements)
		if err != nil {
			return nil, fmt.Errorf("encoding kubernetes requirements: %w", err)
		}
		raw.K8sRequirements = data
	case a.k8sRequirementsAny:
		// A struct carrying both declarations cannot express the mix on the
		// wire; the requirements take precedence and "any" is dropped.
		raw.K8sRequirements = json.RawMessage(`"any"`)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encoding access grant: %w", err)
	}
	return data, nil
}

const (
	// k8sRequirementScopeNamespace reviews the requirement in the namespace named
	// by the request's namespace header, or cluster-wide for the full-cluster scope.
	k8sRequirementScopeNamespace = "namespace"
	// k8sRequirementScopeCluster reviews the requirement cluster-wide, matching
	// access to cluster-scoped resources such as nodes.
	k8sRequirementScopeCluster = "cluster"
)

// clientPolicyK8sRequirement is one Kubernetes permission a grant's routes
// assume of the authenticated user.
type clientPolicyK8sRequirement struct {
	Resource string   `json:"resource"`
	Group    string   `json:"group,omitempty"`
	Verbs    []string `json:"verbs"`
	Scope    string   `json:"scope"`
}

// String returns the qualified resource name in "resource.group" format.
// For core API resources (empty group), it returns "resource.core".
func (r clientPolicyK8sRequirement) String() string {
	if r.Group == "" {
		return fmt.Sprintf("%s.core", r.Resource)
	}
	return fmt.Sprintf("%s.%s", r.Resource, r.Group)
}

// key returns an unambiguous identity of the requirement for deduplication
// and authorization cache keys. Every component is quoted, so no value can
// cross a field boundary: the empty group stays distinct from a literal
// "core" group, dotted resource names stay distinct from resource and group
// pairs, and verbs cannot collide through their separator, matching the
// SubjectAccessReviews the requirements build. String(), which aliases the
// empty group to "core" for readability, is for diagnostic messages only.
func (r clientPolicyK8sRequirement) key() string {
	verbs := make([]string, 0, len(r.Verbs))
	for _, verb := range r.Verbs {
		verbs = append(verbs, strconv.Quote(verb))
	}
	return fmt.Sprintf("%s %s %s %s", strconv.Quote(r.Resource), strconv.Quote(r.Group),
		strconv.Quote(r.Scope), strings.Join(verbs, " "))
}

// k8sRequirementsFingerprint returns a stable identity of a requirement set
// for authorization cache keys, independent of the requirements' order and
// fixed in size: policy documents do not cap the number or length of
// requirements, and the fingerprint is stored verbatim in every cache entry.
func k8sRequirementsFingerprint(requirements []clientPolicyK8sRequirement) string {
	keys := make([]string, 0, len(requirements))
	for _, requirement := range requirements {
		keys = append(keys, requirement.key())
	}
	slices.Sort(keys)
	digest := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return string(digest[:])
}

type clientPolicyCARef struct {
	Namespace string `json:"namespace"`
	ConfigMap string `json:"configMap"`
	Key       string `json:"key"`
}

// ClientPolicy authenticates clients using watched policy and CA ConfigMaps.
// The proxy handler initializes the policy with EnsureDefaults at startup and,
// when that attempt fails, with EnsureDefaultsUntilReady in the background;
// requests fail closed until initialization succeeds.
type ClientPolicy struct {
	client    kubernetes.Interface
	once      sync.Once
	ready     atomic.Bool
	err       error
	stop      chan struct{}
	stopOnce  sync.Once
	watchMu   sync.Mutex
	caWatches map[clientPolicyCARef]*clientCAWatch
	documents map[string]*clientPolicyDocument
	policy    atomic.Pointer[clientPolicySnapshot]
}

// NewClientPolicy constructs a policy backed by Kubernetes ConfigMap watches.
func NewClientPolicy(client kubernetes.Interface) *ClientPolicy {
	return &ClientPolicy{
		client: client, stop: make(chan struct{}),
		caWatches: make(map[clientPolicyCARef]*clientCAWatch),
		documents: make(map[string]*clientPolicyDocument),
	}
}

// EnsureDefaults seeds custom clients only on OpenShift with the proxy enabled,
// when their ConfigMap is absent at startup, then watches both policy documents.
// It performs a single bounded attempt: invalid existing policy is never
// repaired, and transient failures are reported to the caller, which may retry
// with EnsureDefaultsUntilReady.
func (p *ClientPolicy) EnsureDefaults(ctx context.Context) error {
	p.once.Do(func() {
		p.err = p.ensureDefaults(ctx)
		p.ready.Store(p.err == nil)
	})
	return p.err
}

// EnsureDefaultsUntilReady retries the EnsureDefaults attempt with capped
// backoff until an attempt succeeds, Stop is called, or ctx is done. A valid
// policy becomes available as soon as any attempt succeeds, so a transient
// Kubernetes API failure does not disable the proxy until Sensor restarts:
// requests fail closed until then. It returns nil after initialization, and
// the error of the last attempt otherwise.
func (p *ClientPolicy) EnsureDefaultsUntilReady(ctx context.Context) error {
	if p.ready.Load() {
		return nil
	}
	delay := clientPolicyRetryDelay
	var err error
	for {
		err = p.ensureDefaults(ctx)
		if err == nil {
			p.err = nil
			p.ready.Store(true)
			return nil
		}
		log.Warnf("Retrying Sensor proxy client policy initialization in %v: %v", delay, err)
		select {
		case <-p.stop:
			return err
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay = min(delay*2, clientPolicyMaxRetryDelay)
	}
}

func (p *ClientPolicy) ensureDefaults(ctx context.Context) error {
	if p.client == nil {
		return errors.New("client policy: Kubernetes client is nil")
	}
	ctx, cancel := context.WithTimeout(ctx, clientPolicyTimeout)
	defer cancel()
	configMaps := p.client.CoreV1().ConfigMaps(pods.GetPodNamespace())
	cm, err := configMaps.Get(ctx, ClientPolicyConfigMapName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) && env.OpenshiftAPI.BooleanSetting() && env.CentralProxyEnabled.BooleanSetting() {
		data, marshalErr := json.Marshal(seedClientPolicy())
		if marshalErr != nil {
			return fmt.Errorf("encoding default client policy: %w", marshalErr)
		}
		cm, err = configMaps.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: ClientPolicyConfigMapName, Namespace: pods.GetPodNamespace()},
			Data:       map[string]string{ClientPolicyDataKey: string(data)},
		}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			cm, err = configMaps.Get(ctx, ClientPolicyConfigMapName, metav1.GetOptions{})
		}
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("loading client policy: %w", err)
	}
	if apierrors.IsNotFound(err) {
		cm = nil
	}
	if _, err := parseClientPolicy(cm); err != nil {
		return err
	}
	// Watches started by this attempt stop with the attempt, not with the
	// whole policy: a retry may launch fresh watches on the same instance.
	// The watched document state is reset with the attempt, because entries
	// observed by an earlier attempt can be stale against the API state the
	// new informers list.
	watchStop := newAttemptWatchStop(p.stop)
	p.resetDocumentsForAttempt()
	if err := p.startPolicyWatch(ctx, watchStop.Done()); err != nil {
		watchStop.Close()
		return err
	}
	return nil
}

func seedClientPolicy() clientPolicyDocument {
	return clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
		AuthType: clientAuthMTLS,
		Subject:  "${ROX_SECURE_METRICS_CLIENT_CERT_CN}",
		CARef: json.RawMessage(`{"namespace":"${ROX_SECURE_METRICS_CLIENT_CA_NS}",` +
			`"configMap":"${ROX_SECURE_METRICS_CLIENT_CA_CFG}","key":"${ROX_SECURE_METRICS_CLIENT_CA_KEY}"}`),
		Access: []clientPolicyAccess{{
			PermissionSetName: "OpenShift Prometheus Metrics Reader",
			HTTPScopes:        tokens.HTTPRequestScopes{"/metrics": {http.MethodGet}},
		}},
	}}}
}

func (p *ClientPolicy) authorizeRequest(ctx context.Context, r *http.Request,
	authenticate func() (*authenticationv1.UserInfo, error),
	checkK8s func(*ClientPolicyGrant) error,
) (*ClientPolicyGrant, error) {
	var user *authenticationv1.UserInfo
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		var err error
		user, err = authenticate()
		if err != nil {
			return nil, err
		}
	}
	return p.Authorize(ctx, r, user, checkK8s)
}

func (p *ClientPolicy) configureTLS(config *tls.Config) {
	// Trust is verified per request against only the matched client's current CA.
	config.ClientAuth = tls.RequestClientCert
	config.ClientCAs = nil
}

// isReady reports whether the policy finished initializing; requests fail
// closed with 503 until then. The proxy handler checks it ahead of bearer
// authentication, whose TokenReview could not succeed against the same
// unavailable API anyway.
func (p *ClientPolicy) isReady() bool {
	return p != nil && p.ready.Load()
}

// Authorize matches a certificate or TokenReview-validated user to one client.
// Candidate entries are ordered in tiers: entries whose metacharacter-free
// subject equals the observed subject, and only when none does, entries whose
// subject pattern matches, each tier in document order with custom clients
// before installation defaults. Subjects are glob patterns that match
// literally without metacharacters, so an exact entry can restrict a subject
// that a broad patterned entry would otherwise admit. The first candidate whose grants
// admit the request and whose checks pass wins; permission denials fall
// through to later candidates and the first is reported when none succeeds,
// evaluation errors fail closed. The returned grant lists every configured
// permission-set grant and, separately, only the grants whose HTTP scope
// admits this request; tokens are requested for the allowed grants alone, and
// authentication-only grants contribute no permission set. checkK8s verifies
// a bearer grant's Kubernetes requirements. A presented certificate always
// prevents fallback to bearer authentication.
func (p *ClientPolicy) Authorize(_ context.Context, r *http.Request, user *authenticationv1.UserInfo,
	checkK8s func(*ClientPolicyGrant) error,
) (*ClientPolicyGrant, error) {
	if p == nil || !p.ready.Load() {
		return nil, pkghttputil.NewError(http.StatusServiceUnavailable, "client policy is not initialized")
	}
	if r == nil || r.URL == nil {
		return nil, pkghttputil.NewError(http.StatusBadRequest, "invalid proxy request")
	}
	snapshot := p.policy.Load()
	if snapshot == nil {
		return nil, pkghttputil.NewError(http.StatusServiceUnavailable, "client policy is missing or invalid")
	}
	var authType, subject string
	var certificate *x509.Certificate
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		certificate = r.TLS.PeerCertificates[0]
		if certificate == nil {
			return nil, pkghttputil.NewError(http.StatusUnauthorized, "invalid client certificate")
		}
		authType, subject = clientAuthMTLS, certificate.Subject.CommonName
	} else if user != nil && user.Username != "" {
		if _, err := extractBearerToken(r); err != nil {
			return nil, err
		}
		authType, subject = clientAuthKubernetesBearer, user.Username
	} else {
		return nil, pkghttputil.NewError(http.StatusUnauthorized, "client authentication required")
	}
	var k8sDenied, certDenied error
	for _, entry := range clientPolicyCandidates(snapshot.document, authType, subject) {
		allowed := allowedGrants(entry, r)
		if len(allowed) == 0 {
			continue
		}
		grant := &ClientPolicyGrant{
			AuthType: entry.AuthType, Subject: subject,
			PermissionSets:        clientPolicyAccessToProto(entry.Access),
			AllowedPermissionSets: clientPolicyAccessToProto(allowed),
			K8sRequirements:       unionK8sRequirements(allowed),
		}
		if certificate != nil {
			if err := verifyClientCertificate(r, snapshot.caRoots[entry.caRef]); err != nil {
				if pkghttputil.StatusFromError(err) != http.StatusUnauthorized {
					return nil, err
				}
				if certDenied == nil {
					certDenied = err
				}
				continue
			}
		} else if checkK8s != nil {
			if err := checkK8s(grant); err != nil {
				if pkghttputil.StatusFromError(err) != http.StatusForbidden {
					return nil, err
				}
				if k8sDenied == nil {
					k8sDenied = err
				}
				continue
			}
		}
		return grant, nil
	}
	switch {
	case k8sDenied != nil:
		return nil, k8sDenied
	case certDenied != nil:
		return nil, certDenied
	default:
		return nil, pkghttputil.NewError(http.StatusForbidden, "client policy does not allow request")
	}
}

// clientPolicyCandidates returns the entries that may serve the identity, in
// evaluation order: entries whose subject is metacharacter-free and equals
// the observed subject, in document order, then, only when no exact entry
// exists, entries whose subject pattern matches in document order. Exact
// entries shadow patterned entries so a subject-specific entry can restrict a
// client below a broad entry instead of falling back to it. A subject with
// unescaped metacharacters is a pattern even when its text equals the
// observed subject: a client presenting that literal text matches only by
// pattern, and an exact entry for such a subject must escape its
// metacharacters per the README section "Subjects".
func clientPolicyCandidates(document *clientPolicyDocument, authType, subject string) []*clientPolicyEntry {
	var exact, patterned []*clientPolicyEntry
	for i := range document.Clients {
		entry := &document.Clients[i]
		if entry.AuthType != authType {
			continue
		}
		text, isLiteral := literalSubjectText(entry.Subject)
		switch {
		case isLiteral && text == subject:
			exact = append(exact, entry)
		case subjectMatches(entry.Subject, subject):
			patterned = append(patterned, entry)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return patterned
}

// literalSubjectText decodes an entry subject with every metacharacter
// escaped into the identity it names; isLiteral is false when the subject
// contains an unescaped metacharacter or a trailing escape, making it a
// pattern rather than an identity.
func literalSubjectText(subject string) (text string, isLiteral bool) {
	var decoded strings.Builder
	for i := 0; i < len(subject); i++ {
		switch subject[i] {
		case '\\':
			// gobwas/glob, which compiles the subjects, escapes via backslash.
			if i+1 >= len(subject) {
				return "", false
			}
			i++
			decoded.WriteByte(subject[i])
		case '*', '?', '[', '{':
			return "", false
		default:
			decoded.WriteByte(subject[i])
		}
	}
	return decoded.String(), true
}

// allowedGrants returns the entry's grants whose HTTP scope admits the request,
// or an empty list when no grant of the entry admits it.
func allowedGrants(entry *clientPolicyEntry, r *http.Request) []clientPolicyAccess {
	groups := make([]tokens.HTTPRequestScopes, 0, len(entry.Access))
	for _, access := range entry.Access {
		groups = append(groups, access.HTTPScopes)
	}
	path := tokens.MostSpecificHTTPPath(groups, requestinfo.RequestInfo{
		HTTPRequest: &requestinfo.HTTPRequest{Method: r.Method, URL: r.URL},
	})
	allowed := make([]clientPolicyAccess, 0, len(entry.Access))
	for _, access := range entry.Access {
		if access.HTTPScopes == nil || (path != "" && slices.Contains(access.HTTPScopes[path], r.Method)) {
			allowed = append(allowed, access)
		}
	}
	return allowed
}

// unionK8sRequirements merges the Kubernetes requirements of the given grants,
// preserving first-seen order and dropping duplicates.
func unionK8sRequirements(access []clientPolicyAccess) []clientPolicyK8sRequirement {
	var requirements []clientPolicyK8sRequirement
	seen := make(map[string]struct{})
	for _, grant := range access {
		for _, requirement := range grant.K8sRequirements {
			key := requirement.key()
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			requirements = append(requirements, requirement)
		}
	}
	return requirements
}

// subjectMatches reports whether an observed client subject matches a policy
// entry subject. Subjects are glob patterns, so a metacharacter-free subject
// matches literally and `*` matches any subject of that authentication type.
func subjectMatches(pattern, subject string) bool {
	g := glob.Pattern(pattern)
	return g.Match(subject)
}

func clientPolicyAccessToProto(access []clientPolicyAccess) []*centralv1.PermissionSetSelection {
	result := make([]*centralv1.PermissionSetSelection, 0, len(access))
	for _, grant := range access {
		// Authentication-only grants select no permission set and contribute
		// nothing to token requests.
		if grant.PermissionSetID == "" && grant.PermissionSetName == "" {
			continue
		}
		set := &centralv1.PermissionSetSelection{}
		if grant.PermissionSetID != "" {
			set.Selector = &centralv1.PermissionSetSelection_Id{Id: grant.PermissionSetID}
		} else {
			set.Selector = &centralv1.PermissionSetSelection_Name{Name: grant.PermissionSetName}
		}
		result = append(result, set)
	}
	return result
}

func parseClientPolicy(cm *corev1.ConfigMap) (*clientPolicyDocument, error) {
	if cm == nil {
		return &clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{}}, nil
	}
	data, ok := cm.Data[ClientPolicyDataKey]
	if !ok {
		return nil, fmt.Errorf("missing client policy data key %q", ClientPolicyDataKey)
	}
	if err := rejectDuplicateJSONKeys([]byte(data)); err != nil {
		return nil, fmt.Errorf("invalid client policy JSON: %w", err)
	}
	var policy clientPolicyDocument
	if err := decodeStrictJSON([]byte(data), &policy); err != nil {
		return nil, fmt.Errorf("invalid client policy JSON: %w", err)
	}
	if err := expandClientPolicy(&policy, cm.Name != ClientPolicyDefaultsConfigMapName); err != nil {
		return nil, err
	}
	return validateClientPolicy(&policy)
}

func validateClientPolicy(policy *clientPolicyDocument) (*clientPolicyDocument, error) {
	if policy.Version != clientPolicyVersion {
		return nil, errors.New("unsupported client policy version")
	}
	if len(policy.Clients) > maxClientPolicyEntries {
		return nil, errors.New("too many client policy entries")
	}
	for i := range policy.Clients {
		entry := &policy.Clients[i]
		if invalidClientPolicyValue(entry.Subject) {
			return nil, fmt.Errorf("invalid client identity at entry %d", i)
		}
		pattern := glob.Pattern(entry.Subject)
		if err := pattern.Compile(); err != nil {
			// The compile error quotes the pattern, which after variable
			// expansion may hold an environment value that must not be logged.
			return nil, fmt.Errorf("invalid client subject pattern at entry %d", i)
		}
		switch entry.AuthType {
		case clientAuthMTLS:
			if len(entry.CARef) == 0 || string(entry.CARef) == "null" {
				return nil, fmt.Errorf("invalid mTLS CA reference at entry %d", i)
			}
			if err := decodeStrictJSON(entry.CARef, &entry.caRef); err != nil {
				return nil, fmt.Errorf("invalid CA reference at entry %d: %w", i, err)
			}
			if slices.ContainsFunc([]string{entry.caRef.Namespace, entry.caRef.ConfigMap, entry.caRef.Key}, invalidClientPolicyValue) {
				return nil, fmt.Errorf("incomplete or malformed CA reference at entry %d", i)
			}
			if len(validation.IsDNS1123Label(entry.caRef.Namespace)) != 0 ||
				len(validation.IsDNS1123Subdomain(entry.caRef.ConfigMap)) != 0 ||
				len(validation.IsConfigMapKey(entry.caRef.Key)) != 0 {
				return nil, fmt.Errorf("invalid CA reference at entry %d", i)
			}
		case clientAuthKubernetesBearer:
			if len(entry.CARef) != 0 {
				return nil, fmt.Errorf("unexpected CA reference for bearer client at entry %d", i)
			}
		default:
			return nil, fmt.Errorf("unsupported client auth type at entry %d", i)
		}
		if len(entry.Access) == 0 || len(entry.Access) > 32 {
			return nil, fmt.Errorf("client %d must have between 1 and 32 access grants", i)
		}
		groups := make([]tokens.HTTPRequestScopes, 0, len(entry.Access))
		selectors := make(map[string]struct{})
		for j := range entry.Access {
			grant := &entry.Access[j]
			id, name := grant.PermissionSetID, grant.PermissionSetName
			if name == "" && id == "" {
				// Authentication-only grant: its tokens carry no resource
				// permissions, so the routes it admits must be explicit.
				if grant.HTTPScopes == nil {
					return nil, fmt.Errorf("authentication-only grant requires HTTP scopes at entry %d", i)
				}
			} else {
				if (name == "") == (id == "") || strings.TrimSpace(name) != name || strings.TrimSpace(id) != id {
					return nil, fmt.Errorf("invalid permission set selector at entry %d", i)
				}
				if id != "" {
					parsedID, err := uuid.FromString(id)
					if err != nil {
						return nil, fmt.Errorf("invalid permission set ID at entry %d: %w", i, err)
					}
					id = parsedID.String()
					grant.PermissionSetID = id
				}
				key := "name:" + name
				if id != "" {
					key = "id:" + id
				}
				if _, exists := selectors[key]; exists {
					return nil, fmt.Errorf("duplicate permission set at entry %d", i)
				}
				selectors[key] = struct{}{}
			}
			if (grant.k8sRequirementsAny || len(grant.K8sRequirements) > 0) && entry.AuthType != clientAuthKubernetesBearer {
				return nil, fmt.Errorf("kubernetes requirements require bearer authentication at entry %d", i)
			}
			for k := range grant.K8sRequirements {
				requirement := &grant.K8sRequirements[k]
				if requirement.Resource == "" || strings.TrimSpace(requirement.Resource) != requirement.Resource ||
					strings.TrimSpace(requirement.Group) != requirement.Group {
					return nil, fmt.Errorf("invalid kubernetes requirement resource at entry %d grant %d", i, j)
				}
				switch requirement.Scope {
				case k8sRequirementScopeNamespace, k8sRequirementScopeCluster:
				default:
					return nil, fmt.Errorf("invalid kubernetes requirement scope at entry %d grant %d", i, j)
				}
				if len(requirement.Verbs) == 0 {
					return nil, fmt.Errorf("kubernetes requirements require verbs at entry %d grant %d", i, j)
				}
				for _, verb := range requirement.Verbs {
					if verb == "" || strings.TrimSpace(verb) != verb {
						return nil, fmt.Errorf("invalid kubernetes requirement verb at entry %d grant %d", i, j)
					}
				}
				slices.Sort(requirement.Verbs)
				requirement.Verbs = slices.Compact(requirement.Verbs)
			}
			if entry.AuthType == clientAuthKubernetesBearer && (name != "" || id != "") &&
				len(grant.K8sRequirements) == 0 && !grant.k8sRequirementsAny {
				// A bearer permission-set grant names its Kubernetes trust
				// explicitly: requirements the user must hold, or "any" for a
				// grant reviewed without Kubernetes checks. Certificate grants
				// entrust the entry's CA reference instead.
				return nil, fmt.Errorf("bearer permission-set grants must declare kubernetes requirements or \"any\" at entry %d grant %d", i, j)
			}
			groups = append(groups, grant.HTTPScopes)
		}
		if err := tokens.ValidateHTTPRequestScopeGroups(groups); err != nil {
			return nil, fmt.Errorf("invalid HTTP scopes at entry %d: %w", i, err)
		}
	}
	return policy, nil
}

// validateClientPolicyUnion validates the combined document. Identity
// uniqueness is deliberately not checked anywhere: tiered evaluation in
// document order assigns duplicate identities a meaning, within one document
// and across documents alike, so repeats layer capabilities instead of
// conflicting.
func validateClientPolicyUnion(policy *clientPolicyDocument) error {
	if len(policy.Clients) > maxClientPolicyEntries {
		return errors.New("too many client policy entries")
	}
	return nil
}

func invalidClientPolicyValue(value string) bool {
	return value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00")
}

func expandClientPolicy(policy *clientPolicyDocument, custom bool) error {
	for i := range policy.Clients {
		entry := &policy.Clients[i]
		forbidden := []string{entry.AuthType}
		for _, grant := range entry.Access {
			forbidden = append(forbidden, grant.PermissionSetID, grant.PermissionSetName)
			for path, methods := range grant.HTTPScopes {
				forbidden = append(forbidden, path)
				forbidden = append(forbidden, methods...)
			}
			for _, requirement := range grant.K8sRequirements {
				forbidden = append(forbidden, requirement.Resource, requirement.Group, requirement.Scope)
				forbidden = append(forbidden, requirement.Verbs...)
			}
		}
		for _, value := range forbidden {
			if strings.Contains(value, "${") {
				return fmt.Errorf("variable reference in non-expandable field at entry %d", i)
			}
		}
		fields := []*string{&entry.Subject}
		var ref clientPolicyCARef
		if len(entry.CARef) != 0 {
			if err := decodeStrictJSON(entry.CARef, &ref); err != nil {
				return fmt.Errorf("invalid CA reference at entry %d", i)
			}
			fields = append(fields, &ref.Namespace, &ref.ConfigMap, &ref.Key)
		}
		changed := false
		for _, field := range fields {
			if !strings.Contains(*field, "${") {
				continue
			}
			if !custom {
				return fmt.Errorf("variable reference in defaults document at entry %d", i)
			}
			matches := clientPolicyVariable.FindStringSubmatch(*field)
			if matches == nil {
				return fmt.Errorf("invalid variable reference at entry %d", i)
			}
			value, err := resolveClientPolicyVariable(matches[1])
			if err != nil {
				return fmt.Errorf("entry %d: %w", i, err)
			}
			*field = value
			changed = true
		}
		if changed && len(entry.CARef) != 0 {
			data, err := json.Marshal(ref)
			if err != nil {
				return fmt.Errorf("encoding CA reference at entry %d", i)
			}
			entry.CARef = data
		}
	}
	return nil
}

func resolveClientPolicyVariable(name string) (string, error) {
	if setting, ok := env.SettingByName(name); ok {
		return setting.Setting(), nil
	}
	if value, ok := os.LookupEnv(name); ok {
		return value, nil
	}
	return "", fmt.Errorf("unknown client policy variable %q", name)
}

func verifyClientCertificate(r *http.Request, ca *clientCAWatch) error {
	if ca == nil {
		return pkghttputil.NewError(http.StatusServiceUnavailable, "client CA is missing or invalid")
	}
	roots := ca.roots.Load()
	if roots == nil {
		return pkghttputil.NewError(http.StatusServiceUnavailable, "client CA is missing or invalid")
	}
	intermediates := x509.NewCertPool()
	for _, cert := range r.TLS.PeerCertificates[1:] {
		if cert == nil {
			return pkghttputil.NewError(http.StatusUnauthorized, "invalid client certificate chain")
		}
		intermediates.AddCert(cert)
	}
	if _, err := r.TLS.PeerCertificates[0].Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return pkghttputil.NewError(http.StatusUnauthorized, "client certificate is not trusted for this identity")
	}
	return nil
}

// pemCertificateBeginMarker opens the certificate block at the start of the
// remaining CA bundle bytes; parsing requires this exact spelling.
var pemCertificateBeginMarker = []byte("-----BEGIN CERTIFICATE-----")

func parseClientCARoots(data []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	count := 0
	data = bytes.TrimSpace(data)
	for len(data) > 0 {
		if !bytes.HasPrefix(data, pemCertificateBeginMarker) {
			return nil, errors.New("invalid CA PEM bundle")
		}
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, errors.New("invalid CA PEM bundle")
		}
		// pem.Decode skips malformed blocks and can return a later valid one.
		// The input begins with a certificate marker, so the region the decoder
		// consumed must contain exactly one; more means a malformed block was
		// silently skipped.
		if bytes.Count(data[:len(data)-len(rest)], pemCertificateBeginMarker) != 1 {
			return nil, errors.New("invalid CA PEM bundle")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, errors.New("invalid CA certificate")
		}
		pool.AddCert(cert)
		count++
		data = bytes.TrimSpace(rest)
	}
	if count == 0 {
		return nil, errors.New("empty CA bundle")
	}
	return pool, nil
}

func decodeStrictJSON(data []byte, dest any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return fmt.Errorf("decoding JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := checkJSONValue(decoder, false); err != nil {
		return fmt.Errorf("checking JSON keys: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

// checkJSONValue checks one decoded JSON value for duplicate object keys.
// Keys of objects that encoding/json decodes into structs are folded before
// comparison, matching the case-insensitive struct field lookup. The
// httpRequestScopes field name is matched with the same fold, so every
// spelling encoding/json accepts gets the map-key treatment; keys inside that
// field decode into a map and are compared exactly, like the request paths
// they name.
func checkJSONValue(decoder *json.Decoder, mapKeys bool) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("reading JSON value: %w", err)
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		keys := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return fmt.Errorf("reading JSON object key: %w", err)
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("invalid JSON object key")
			}
			canonicalKey := key
			if !mapKeys {
				// encoding/json matches struct fields case-insensitively.
				canonicalKey = strings.ToLower(key)
			}
			if _, exists := keys[canonicalKey]; exists {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			keys[canonicalKey] = struct{}{}
			if err := checkJSONValue(decoder, strings.EqualFold(key, httpRequestScopesJSONKey)); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := checkJSONValue(decoder, false); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	if _, err := decoder.Token(); err != nil {
		return fmt.Errorf("reading closing JSON delimiter: %w", err)
	}
	return nil
}
