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

The operator enables the proxy by default on OpenShift, where the service CA
issues the serving certificate, and disables it on non-OpenShift clusters. On
such clusters, create the Secret above and enable
`sensor.centralProxy.enabled=true` in Helm or `spec.sensor.centralProxy.enabled:
true` in the SecuredCluster resource. Setting either to `false` disables the
proxy, and with it the OpenShift console plugin, whose backend the proxy
serves. Add a NetworkPolicy allowing
your clients to reach Sensor on TCP 9444; the default proxy policy grants
ingress only to enabled OpenShift integrations.
Configure clients and any referenced client CA ConfigMaps separately from
this serving certificate.

The chart and operator pass the resolved proxy enablement value as
`ROX_CENTRAL_PROXY_ENABLED`. The serving-certificate mount is optional: when
the Secret is missing at startup, Sensor still starts and monitoring
continues. The proxy then retries its start until the serving certificate
becomes readable — on OpenShift the service CA provisions the Secret shortly
after the sensor-proxy Service exists — and comes up without a Sensor
restart; retries stop when Sensor stops. A missing or broken serving
certificate must not wedge the core Sensor workload.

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
Entries match in that order, so custom entries take precedence over
installation defaults, and duplicate identities (`authType`, `subject`) are
valid within and across documents; matching entries form capability tiers in
this combined order. An absent document is valid and contributes no clients.
An invalid present document or more than 64 clients in total invalidates the
entire effective policy.
Startup initialization makes one bounded attempt; when it fails, the policy
keeps retrying in the background with capped backoff — stopping the watches
each failed attempt started — and every proxy request fails closed with 503
until a valid policy becomes available, so a transient Kubernetes API outage
no longer disables the proxy until Sensor restarts. Invalid updates deny all
proxy requests once observed.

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
          "permissionSetName": "OpenShift Prometheus Metrics Reader",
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
          "permissionSetName": "OpenShift Secured Cluster Console Proxy",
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
JSON fields, malformed selectors, malformed subject patterns, malformed CA
references or requirements,
unsupported versions, and more than 64 clients reject the entire policy.
Each client may have at most 32 grants and 32 HTTP paths and methods in total.
Duplicate selectors within a client are invalid; Central also rejects aliases
that resolve multiple grants to the same permission set. Duplicate client
identities are valid and form capability tiers.

Subjects are glob patterns ([`pkg/glob`](../../../pkg/glob/pattern.go)): a
metacharacter-free subject matches literally, and `*` matches every subject.
Every bearer permission-set grant declares its Kubernetes trust explicitly, as
`k8sRequirements`, or as the string `"any"` for a grant reviewed without
Kubernetes checks; an omitted declaration is invalid, and `"any"` cannot
combine with a requirements array. Certificate entries match the
certificate common name, which must additionally chain to the entry's CA
reference, and reject `k8sRequirements`, which have no user to review.

Entries whose subject equals the observed subject and matches it as a glob
shadow entries matched only by pattern, regardless of document or entry order:
if any exact match exists, patterned entries are never consulted, even if all
exact matches deny the request. Glob matching decides, so a subject containing
unescaped metacharacters is a pattern, not an identity: a client presenting
that literal text matches only by pattern, and metacharacters must be escaped
with `\` to match them literally. Among the remaining matching entries, evaluation follows document
order, custom entries before defaults entries. The first entry whose grants
admit the request and whose certificate verification or Kubernetes checks pass
wins. Order capability tiers from most to least privileged. Kubernetes
permission denials, and permission-set grants that require a namespace header
the request did not carry, fall through to later matching entries; evaluation
errors fail closed.

A presented
certificate prevents bearer fallback. Each request verifies the certificate against **only
its matched entry's current CA roots**, including on reused TLS connections.
Missing, deleted, empty, or malformed CA data denies that client's requests.
Temporary watch failures retain the last observed snapshot. A CA ConfigMap the
Sensor service account cannot watch, such as the metrics CA on clusters without
the monitoring RBAC, never blocks startup; only the clients it verifies are
denied. Policy and CA
authorization uses watch snapshots without per-request ConfigMap API reads;
bearer TokenReview and SubjectAccessReview retain their existing caching.

## Request authorization and HTTP scopes

The explicit HTTP maps define local route checks. The seeded Prometheus metrics
grant permits only exact `GET /metrics`. The installation's console client
permits the routes and methods shown above: the data and permissions routes
through the console grant and the remaining routes through an
authentication-only grant.
Administrators can configure different maps for any permission set.

Bearer requests with any allowed permission-set grant require the
`ACS-AUTH-NAMESPACE-SCOPE` header; a request without the header falls
through to later matching entries before failing. The union of `k8sRequirements` from the
grants admitting the request must pass SubjectAccessReview; grants declared
`"any"` contribute no checks. Namespace-scoped
requirements are reviewed in the header's namespace, or cluster-wide when the
header is `*`; cluster-scoped requirements, such as nodes, are always reviewed
cluster-wide. Grants without requirements, including grants declared `"any"`,
perform no review, so an
administrator-configured exact subject can be trusted without corresponding
Kubernetes permissions.
Requests matched only by authentication-only grants may omit the header:
the minted token carries no permissions and
no scope. A request without the header still reviews its grants'
cluster-scoped requirements cluster-wide; namespace-scoped requirements, which
cannot bind to a namespace without the header, contribute no review.
With a header, any configured requirements still apply.
For older console bundles, `GET /v1/mypermissions` also accepts a missing
namespace header and uses an empty access scope that confines its token to that
route; it enforces only cluster-scoped requirements, of which the console grant
declares none.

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

Permission-set tokens require `CentralProxyPermissionSetTokens`.
Older Centrals serve the two original grant forms of bearer clients instead:
authentication-only grants request no permissions and console grants request
the legacy Deployment/Image read permissions. Issuance errors never trigger a
fallback. The `legacyEligible` check in `policy.go` retains knowledge of the
console permission set solely for this old-Central token compatibility.
Certificate clients require the permission-set token capability.

Central resolves each permission set separately, requires read-only and
cluster/namespace constraints and matching grants, and limits requested scopes
to the authenticated Sensor's cluster. Sensor replaces the incoming Authorization
header and removes the namespace header before forwarding. Each token request
carries only the grants whose HTTP scope allows the current request, so grants
scoped to other routes never widen a forwarded request. Tokens are cached by
identity, the allowed grants, cluster/namespace scope, cluster, and legacy mode
for 55 minutes, with a one-hour lifetime. Permission reductions can take up to one hour
to affect issued tokens. The signed requester is an audit attribute, not proof
of possession. Tokens carry resource permissions and cluster/namespace scopes,
not HTTP restrictions; local route checks do not constrain direct replay of a
stolen token. A read-only permission set does not establish that every HTTP
route is side-effect-free.

Policy and referenced CA ConfigMaps are trusted administrative configuration;
their write access should be limited to trusted administrators and the
responsible Sensor or installation service accounts.
