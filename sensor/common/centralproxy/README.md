# Sensor Central proxy client policy

## Listener and serving TLS

Sensor serves `/proxy/central/` on OpenShift and other Kubernetes distributions.
OpenShift supplies its service-CA serving certificate. On non-OpenShift clusters,
create a `kubernetes.io/tls` Secret named `sensor-proxy-tls` in Sensor's namespace
before enabling the proxy. Its `tls.crt` and `tls.key` must serve
`sensor-proxy.<namespace>.svc` (or the DNS name used by clients), and clients
must trust the issuing CA. For example:

```sh
kubectl -n stackrox create secret tls sensor-proxy-tls --cert=server.crt --key=server.key
```

The proxy is enabled by default on OpenShift, where the service CA issues the
serving certificate, and disabled by default on non-OpenShift clusters. On such
clusters, create the Secret above and enable
`sensor.centralProxy.enabled=true` in Helm or `spec.sensor.centralProxy.enabled:
true` in the SecuredCluster resource. Setting either to `false` disables the
proxy, and with it the OpenShift console plugin, whose backend the proxy
serves. Add a NetworkPolicy allowing
your clients to reach Sensor on TCP 9444; the default proxy policy grants
ingress only to enabled OpenShift integrations.
Configure clients and any referenced client CA ConfigMaps separately from
this serving certificate.

The chart and operator pass the resolved proxy enablement value as
`ROX_CENTRAL_PROXY_ENABLED`.

The secured-cluster monitoring setting installs the OpenShift monitoring
objects (ServiceMonitor and network policy) but does not configure proxy
clients. Additional clients need their own ingress and client setup.

## Two watched policy documents

Sensor watches two ConfigMaps in its namespace, each containing a versioned
`clients.json` document. Neither policy is read from a volume mount.

| ConfigMap | Owner | Contents |
| --- | --- | --- |
| `sensor-central-proxy-clients` | Administrator; initially seeded by Sensor | Custom clients, initially the Prometheus client on OpenShift. |
| `sensor-central-proxy-defaults` | Installation (Helm/operator) | Installation-rendered clients, including the console client when OpenShift and console integration are enabled. |

The effective policy combines custom entries followed by defaults entries.
Duplicate identities (`authType`, `subject`) are valid within and across
documents; matching entries are evaluated in this combined order.
An absent document is valid and contributes no clients. An invalid present
document or more than 64 clients in total invalidates the entire effective policy.
Invalid policy prevents proxy initialization at startup; invalid updates deny
all proxy requests once observed.

### Custom clients

On OpenShift with the proxy enabled, Sensor creates
`sensor-central-proxy-clients` only if absent at startup. It seeds the
Prometheus entry below, then never writes the document again. Existing
documents, including edited or empty ones, are left untouched. Native
Kubernetes installations are not seeded.

To disable custom clients persistently, keep the ConfigMap with:

```json
{"version": 1, "clients": []}
```

This disables **only custom clients**; clients from the defaults document
remain available. Deleting the custom ConfigMap removes its clients as soon as
the watch observes the deletion. Sensor does not recreate it during that
process's lifetime; on restart, an eligible OpenShift installation seeds it
again if it is still absent.

The seed stores variable references, not expanded values:

```json
{
  "version": 1,
  "clients": [
    {
      "authType": "mtls",
      "subject": "${ROX_SECURE_METRICS_CLIENT_CERT_CN}",
      "caRef": {
        "namespace": "${ROX_SECURE_METRICS_CLIENT_CA_NS}",
        "configMap": "${ROX_SECURE_METRICS_CLIENT_CA_CFG}",
        "key": "${ROX_SECURE_METRICS_CLIENT_CA_KEY}"
      },
      "access": [
        {
          "permissionSetName": "OpenShift Prometheus",
          "httpRequestScopes": {
            "/metrics": ["GET"]
          }
        }
      ]
    }
  ]
}
```

With no environment overrides, the effective values from
[`pkg/env/metrics.go`](../../../pkg/env/metrics.go) are:

| Reference | Effective default |
| --- | --- |
| `${ROX_SECURE_METRICS_CLIENT_CERT_CN}` | `system:serviceaccount:openshift-monitoring:prometheus-k8s` |
| `${ROX_SECURE_METRICS_CLIENT_CA_NS}` | `kube-system` |
| `${ROX_SECURE_METRICS_CLIENT_CA_CFG}` | `extension-apiserver-authentication` |
| `${ROX_SECURE_METRICS_CLIENT_CA_KEY}` | `client-ca-file` |

The permission-set name and `/metrics` GET scope are literals.

### Installation defaults

The installation renders `sensor-central-proxy-defaults` using the same
template for Helm and operator installations. The console entry is gated by
OpenShift detection and the console-integration value. The operator derives
that value from its feature flag and live console-plugin API discovery.
The console entry uses the permission-set name, explicit route scopes, and
Kubernetes workload requirements:

```json
{
  "version": 1,
  "clients": [
    {
      "authType": "kubernetesBearer",
      "subject": "*",
      "access": [
        {
          "permissionSetName": "Kubernetes Secured Cluster User",
          "httpRequestScopes": {
            "/api/graphql": ["POST"],
            "/v1/deployments": ["GET"],
            "/v1/mypermissions": ["GET"]
          },
          "k8sRequirements": [
            {"resource": "pods", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "replicationcontrollers", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "daemonsets", "group": "apps", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "deployments", "group": "apps", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "replicasets", "group": "apps", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "statefulsets", "group": "apps", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "cronjobs", "group": "batch", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "jobs", "group": "batch", "verbs": ["get", "list"], "scope": "namespace"},
            {"resource": "deploymentconfigs", "group": "apps.openshift.io", "verbs": ["get", "list"], "scope": "namespace"}
          ]
        },
        {
          "httpRequestScopes": {
            "/static/ocp-plugin/": ["GET"],
            "/v1/config/public": ["GET"],
            "/v1/featureflags": ["GET"],
            "/v1/metadata": ["GET"],
            "/v1/telemetry/": ["GET"]
          }
        }
      ]
    }
  ]
}
```

Edits take effect when observed, but the next operator reconciliation or Helm
apply can restore the installation-rendered contents. Deleting this ConfigMap
removes its clients, including the console client, until the installation
recreates it. Custom clients remain available. Use the installation's
console-integration value to disable the console integration persistently;
manual edits and deletions are the administrator's responsibility.

### Variable expansion

Expansion is supported only in the custom document, and only in `subject` and
`caRef.namespace`, `caRef.configMap`, and `caRef.key`. A reference must occupy
the whole string as `${NAME}`, where `NAME` matches
`[A-Za-z_][A-Za-z0-9_]*`. Interpolation such as `prefix-${NAME}` is invalid.
`${` in any other string field (including permission-set selectors, HTTP paths,
methods, and `k8sRequirements` resources, groups, verbs, and scopes), or anywhere
in the defaults document's string fields, is a parse error.

After strict JSON decoding and before validation, Sensor resolves each name
using `env.SettingByName(name).Setting()` if registered (the environment value
or registered default), otherwise `os.LookupEnv(name)`. An unknown name is an
error naming the variable. There is no required variable-name prefix.
Expansion is single-pass, and expanded values are never logged.

Literal and expanded values undergo the same validation. Subjects and CA
reference fields must be nonempty, without surrounding whitespace, newlines,
or NUL characters. Before any CA watch starts, `caRef.namespace` must be a
DNS-1123 label and `caRef.configMap` a DNS-1123 subdomain; `caRef.key` must be a
valid ConfigMap data key. Validation errors do not include expanded values.

The `ROX_SECURE_METRICS_*` settings also configure direct secure-metrics
endpoints through [`pkg/metrics/tls.go`](../../../pkg/metrics/tls.go). That
listener configuration is independent of the proxy policy. The four explicit
references in the seed reuse those settings; they do not enable the proxy or
configure its serving certificate. Direct-endpoint settings such as
`ROX_SECURE_METRICS_PORT` and `ROX_SECURE_METRICS_CERT_DIR` do not control the
proxy listener.

## Generic client and grant rules

The engine validates and authorizes configured clients generically. It does
not gate grants on a console feature flag or restrict wildcard clients to the
console permission set. Console enablement belongs to installation rendering.

Each client uses a nonempty `access` array.
Each grant selects exactly one nonempty `permissionSetId`
or `permissionSetName`, or selects neither to become an authentication-only
grant whose tokens carry no resource permissions; authentication-only grants
must specify `httpRequestScopes`. Grants selecting a set may specify
`httpRequestScopes`. Bearer grants may also specify `k8sRequirements`, the
Kubernetes permissions the authenticated user must hold for the grant's routes;
each requirement names a `resource`, optional `group` (empty for the core
group), nonempty `verbs`, and a `scope` of `namespace` or `cluster`. Names are portable but must
track permission-set renames; IDs bind to a specific set. Unknown or duplicate
JSON fields, malformed selectors/CA references/requirements,
unsupported versions, and more than 64 clients reject the entire policy.
Each client may have at most 32 grants and 32 HTTP paths and methods in total.
Duplicate selectors within a client are invalid; Central also rejects aliases
that resolve multiple grants to the same permission set. Duplicate client
identities are valid and form capability tiers.

Central updates the seeded metrics permission-set name from `OpenShift Prometheus Metrics Reader`
to `OpenShift Prometheus`, preserving its ID and administrator-managed
fields. Administrator-chosen names are preserved. A conflicting new name is logged
and leaves both permission sets unchanged. Sensor never overwrites the existing
custom policy ConfigMap with a new seed: update any `permissionSetName` selector using
the original name to `OpenShift Prometheus` after the rename. Selectors using the
unchanged ID `b3070020-ecc3-4f34-a3f6-ad28ffc9b80e` remain valid.

Bearer subjects are exact TokenReview usernames or `*`. Wildcard entries may
use any otherwise-valid grant, but every wildcard permission-set grant must
declare nonempty `k8sRequirements`.
Kubernetes requirements are rejected on certificate clients, which have no user
to review.

Exact-subject entries shadow wildcard entries regardless of document or entry
order: if any exact entry matches the identity, wildcard entries are never
consulted, even if all exact entries deny the request. Among the remaining
matching entries, evaluation follows document order, custom entries before
defaults entries. The first entry whose grants admit the request and whose
certificate verification or Kubernetes checks pass wins. Order capability tiers
from most to least privileged. Kubernetes permission denials fall through to
later matching entries; evaluation errors fail closed.

Certificate subjects are exact common names and require `caRef`. A presented certificate
prevents bearer fallback. Each request verifies the certificate against **only
its matched entry's current CA roots**, including on reused TLS connections.
Missing, deleted, empty, or malformed CA data denies that client's requests.
Temporary watch failures retain the last observed snapshot. A CA ConfigMap the
Sensor service account cannot watch, such as the metrics CA on clusters without
the monitoring RBAC, never blocks startup; only the clients it verifies are
denied. Policy and CA
authorization uses watch snapshots without per-request ConfigMap API reads;
bearer TokenReview and SubjectAccessReview retain their existing caching.

## Request authorization and HTTP scopes

The explicit HTTP maps define local route checks and the restrictions signed
into each role. The seeded Prometheus metrics grant permits only exact
`GET /metrics`. The installation's console client permits the routes and methods
shown above: the data and permissions routes through the console grant and the
remaining routes through an authentication-only grant. Administrators can
configure different maps for any permission set.

Bearer requests with any allowed permission-set grant require the
`ACS-AUTH-NAMESPACE-SCOPE` header. The union of `k8sRequirements` from the
grants admitting the request must pass SubjectAccessReview. Namespace-scoped
requirements are reviewed in the header's namespace, or cluster-wide when the
header is `*`; cluster-scoped requirements, such as nodes, are always reviewed
cluster-wide. Grants without requirements perform no review, so an
administrator-configured exact subject can be trusted without corresponding
Kubernetes permissions.
Requests matched only by authentication-only grants may omit the header:
SubjectAccessReview is skipped and the minted token carries no permissions and
no scope. With a header, any configured requirements still apply.
For older console bundles, `GET /v1/mypermissions` also accepts a missing
namespace header, skips SubjectAccessReview, and uses an empty access scope
that confines its token to that route.

Certificate clients are not Kubernetes subjects and perform no TokenReview or
SubjectAccessReview: the certificate authorizes the client, every request
receives cluster-wide scope, and the namespace header does not narrow it. Every
grant in a client receives the same cluster/namespace scope.

`httpRequestScopes` maps canonical paths to uppercase HTTP methods. A trailing
slash matches descendants; other paths match exactly. An empty or null method
list denies that path. The most specific matching path across the client's
scoped grants determines which methods can apply; a broader prefix cannot
override a more specific denial. Multiple grants may permit the same path and
method. Omitting a grant's HTTP map, or setting it to null, imposes no HTTP
restriction on that grant. An explicitly empty map is invalid. Unrestricted
grants remain available on every route, including routes denied by scoped grants.
Canonical-path checks reject ambiguous/encoded paths for scoped grants.

## Token issuance and compatibility

Grants carrying permission sets require `CentralProxyPerAccessTokens`, even
when they omit HTTP restrictions. Older Centrals serve the two original grant
forms of bearer clients instead: authentication-only grants request no
permissions, and console grants with explicit scopes contained in the default
console routes/methods use the single-selector API when
`CentralProxyPermissionSetTokens` is available and the legacy Deployment/Image
token flow otherwise. Advertised legacy console paths are also checked. These
older Centrals cannot enforce HTTP claims. Issuance errors never trigger a
fallback. The `legacyEligible` check in `policy.go` retains knowledge of the
console permission set and routes solely for this old-Central token
compatibility. Certificate clients require `CentralProxyPerAccessTokens`.

Central resolves each permission set separately, requires read-only and
cluster/namespace constraints and matching grants, and limits requested scopes
to the authenticated Sensor's cluster. It signs a separate internal role for each
grant. The token uses audience
`https://stackrox.io/jwt-sources#internal-rox-tokens-http-scoped` when any role has
HTTP scopes; older Centrals reject this unknown audience. Tokens whose roles all
omit HTTP restrictions retain the ordinary internal-token audience. On each
HTTP request Central exposes only unrestricted roles and roles allowed for the
most specific matching path and method. Direct gRPC may use only unrestricted
roles. Any token-wide HTTP restriction also applies independently to all roles.

The internal token API retains legacy resource permissions and the single
selector fields for older Sensors. New requests use repeated `permission_sets`
at field 7; mixing these forms is rejected.

Sensor replaces the incoming Authorization
header and removes the namespace header before forwarding. Each token request
carries only the grants whose HTTP scope allows the current request, so grants
scoped to other routes never widen a forwarded request. Tokens are cached by
identity, the allowed grants and their HTTP scopes, cluster/namespace scope,
cluster, and fallback mode for 55 minutes, with a one-hour
lifetime. Permission reductions can take up to one hour to affect issued tokens.
The signed requester is an audit attribute, not proof of possession. A stolen
token can be replayed until expiry within its signed restrictions. A read-only
permission set does not establish that every HTTP route is side-effect-free.

Policy and referenced CA ConfigMaps are trusted administrative configuration;
their write access should be limited to trusted administrators and the
responsible Sensor or installation service accounts.
