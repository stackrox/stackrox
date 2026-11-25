# Sensor Central proxy client policy

Sensor serves `/proxy/central/` on Kubernetes and OpenShift.
OpenShift supplies its service-CA serving certificate. On native Kubernetes,
create a `kubernetes.io/tls` Secret named `sensor-proxy-tls` in Sensor's namespace
before enabling the proxy. Its `tls.crt` and `tls.key` must serve
`sensor-proxy.<namespace>.svc` (or the DNS name used by clients), and clients
must trust the issuing CA. For example:

```sh
kubectl -n stackrox create secret tls sensor-proxy-tls --cert=server.crt --key=server.key
```

The proxy is enabled by default on OpenShift, where the service CA issues the
serving certificate. On native Kubernetes, create the Secret above and enable
`sensor.centralProxy.enabled=true` in Helm or `spec.sensor.centralProxy.enabled:
true` in the SecuredCluster resource. Setting either to `false` disables the
proxy, and with it the OpenShift console plugin, whose backend the proxy
serves. Add a NetworkPolicy allowing
your clients to reach Sensor on TCP 9444; the default proxy policy grants
ingress only to enabled OpenShift integrations.
Configure clients and any referenced client CA ConfigMaps separately from
this serving certificate.

The ConfigMap `sensor-central-proxy-clients` in Sensor's namespace contains a
versioned `clients.json` policy. Sensor creates defaults only when the ConfigMap
is absent at startup. An invalid existing policy prevents startup. Subsequent
invalid updates or deletion deny requests once observed by the watch; Sensor
does not recreate a deleted policy until restart. An empty `clients` array
disables every client.

The built-in clients are OpenShift integrations. On OpenShift the default
policy is:

```json
{
  "version": 1,
  "clients": [
    {
      "authType": "kubernetesBearer",
      "subject": "*",
      "access": [
        {
          "permissionSetId": "ffffffff-ffff-fff4-f5ff-fffffffffff2",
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
    },
    {
      "authType": "mtls",
      "subject": "system:serviceaccount:openshift-monitoring:prometheus-k8s",
      "caRef": {
        "namespace": "kube-system",
        "configMap": "extension-apiserver-authentication",
        "key": "client-ca-file"
      },
      "access": [{
        "permissionSetName": "OpenShift Prometheus",
        "httpRequestScopes": {"/metrics": ["GET"]}
      }]
    }
  ]
}
```

On other clusters the default policy has no clients: Sensor admits no client
until one is configured.

The Prometheus identity and CA defaults come from `SecureMetricsClientCertCN`
and `SecureMetricsClientCA*` settings. This policy shape uses a nonempty `access`
array on each client. Each grant selects exactly one nonempty `permissionSetId`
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
and leaves both permission sets unchanged. Existing policy ConfigMaps are
never overwritten with new defaults: update any `permissionSetName` selector using
the original name to `OpenShift Prometheus` after the rename. Selectors using the
unchanged ID `b3070020-ecc3-4f34-a3f6-ad28ffc9b80e` remain valid.

Bearer subjects are exact TokenReview usernames or `*`. Wildcard entries may
only combine authentication-only grants with grants selecting the console
permission set, and every wildcard permission-set grant must declare
`k8sRequirements`, so the default-open client keeps a Kubernetes mirror.
Kubernetes requirements are rejected on certificate clients, which have no user
to review. Entries are evaluated in document order, exact-subject entries
before wildcard entries: the first entry whose grants admit the request, whose
client certificate verifies (certificate clients), and whose Kubernetes
requirements the user passes (bearer clients) wins. Order tiers from the most
to the least privileged, because a user failing an entry's requirements falls
through to later entries; only permission denials fall through, evaluation
errors fail closed. Exact entries shadow the wildcard regardless of order:
when any exact entry matches the identity, wildcard entries are never
consulted, so a subject-specific entry can restrict a client below the wildcard
default. Certificate
subjects are exact common names and require `caRef`. A presented certificate
prevents bearer fallback. Each request verifies the certificate against **only
its matched entry's current CA roots**, including on reused TLS connections.
Missing, deleted, empty, or malformed CA data denies that client's requests.
Temporary watch failures retain the last observed snapshot. A CA ConfigMap the
Sensor service account cannot watch, such as the metrics CA on clusters without
the monitoring RBAC, never blocks startup; only the clients it verifies are
denied. Policy and CA
authorization uses watch snapshots without per-request ConfigMap API reads;
bearer TokenReview and SubjectAccessReview retain their existing caching.

The explicit HTTP maps define local route checks and the restrictions signed
into each role. The default metrics grant permits only exact `GET /metrics`;
the default console client permits the routes and methods shown above: the
data and permissions routes through the console grant and the remaining
routes through an authentication-only grant. Administrators can configure
different maps for any permission set. The console feature flag applies to
clients whose grants select only the console permission set, identified by
the fixed ID or the name `Kubernetes Secured Cluster User`; adding
any other permission set turns the client into a custom client the flag does
not gate.

Bearer requests whose matched grants all carry permission sets require a
namespace header, and every matched grant's `k8sRequirements` must pass
SubjectAccessReview before the request is forwarded; the union of the
requirements of the grants admitting the request is checked. Namespace-scoped
requirements are reviewed in the header's namespace, or cluster-wide when the
header is `*`; cluster-scoped requirements, such as nodes, are always reviewed
cluster-wide. Grants without requirements perform no review, so an
operator-configured exact subject can be trusted without a Kubernetes mirror.
Requests matched only by authentication-only grants may omit the header:
SubjectAccessReview is skipped and the minted token carries no permissions and
no scope. The permission-discovery route keeps its headerless form for older
plugin bundles and is served with an empty access scope that confines its
token to that route. Certificate
clients are not Kubernetes subjects and perform no TokenReview or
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

Grants carrying permission sets require `CentralProxyPerAccessTokens`, even
when they omit HTTP restrictions. Older Centrals serve the two original grant
forms of bearer clients instead: authentication-only grants request no
permissions, and console grants with explicit scopes contained in the default
console routes/methods use the single-selector API when
`CentralProxyPermissionSetTokens` is available and the legacy Deployment/Image
token flow otherwise. Advertised legacy console paths are also checked. These
older Centrals cannot enforce HTTP claims. Issuance errors never trigger a
fallback.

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

The chart and the operator default `sensor.centralProxy.enabled` and
`spec.sensor.centralProxy.enabled` to true on OpenShift and to false on native
Kubernetes, where the serving-certificate Secret is provisioned manually, and
always pass the resolved value as `ROX_CENTRAL_PROXY_ENABLED`; `false`
disables the proxy, and with it the OpenShift console plugin. The secured-cluster monitoring
setting installs the OpenShift monitoring objects (ServiceMonitor and network
policy) but does not configure proxy clients. Additional clients need
their own ingress and client setup. Policy and referenced CA ConfigMaps should be writable
only by trusted administrators and Sensor's service account.
