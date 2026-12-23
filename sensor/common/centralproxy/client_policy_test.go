package centralproxy

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/env"
	pkghttputil "github.com/stackrox/rox/pkg/httputil"
	"github.com/stackrox/rox/pkg/pods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8sTesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

func policyConfigMap(t testing.TB, doc clientPolicyDocument) *corev1.ConfigMap {
	t.Helper()
	data, err := json.Marshal(doc)
	require.NoError(t, err)
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: ClientPolicyConfigMapName, Namespace: pods.GetPodNamespace()},
		Data:       map[string]string{ClientPolicyDataKey: string(data)},
	}
}

// testClientPolicyDocument returns a valid document with a certificate client
// and a wildcard bearer client.
func testClientPolicyDocument(t *testing.T) clientPolicyDocument {
	t.Helper()
	return clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{
		{AuthType: clientAuthMTLS, Subject: "custom-client", CARef: testClientCARef(t), Access: []clientPolicyAccess{{PermissionSetName: "Custom Reader"}}},
		{AuthType: clientAuthKubernetesBearer, Subject: "*",
			Access: []clientPolicyAccess{{
				PermissionSetID: accesscontrol.DefaultPermissionSetIDs[accesscontrol.ConsoleProxy],
				K8sRequirements: defaultConsoleK8sRequirements(),
			}}},
	}}
}

func updateClientPolicy(t testing.TB, client *fake.Clientset, doc clientPolicyDocument) {
	t.Helper()
	cm := policyConfigMap(t, doc)
	_, err := client.CoreV1().ConfigMaps(cm.Namespace).Update(t.Context(), cm, metav1.UpdateOptions{})
	require.NoError(t, err)
}

func waitForClientPolicy(t testing.TB, policy *ClientPolicy, doc clientPolicyDocument) {
	t.Helper()
	want, err := json.Marshal(doc)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot := policy.policy.Load()
		if snapshot == nil {
			return false
		}
		got, err := json.Marshal(snapshot.document)
		return err == nil && string(got) == string(want)
	}, 5*time.Second, 10*time.Millisecond)
}

func TestClientPolicyUpdatesAndDeletion(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "proxy-policy-test")
	doc := consoleClientPolicyFixture()
	cm := policyConfigMap(t, doc)
	client := fake.NewClientset(cm)
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	request := httptest.NewRequest(http.MethodGet, "/v1/metadata", nil)
	request.Header.Set("Authorization", "Bearer reviewed-token")
	user := &authenticationv1.UserInfo{Username: "alice"}
	_, err := policy.Authorize(t.Context(), request, user, nil)
	require.Error(t, err)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	grant, err := policy.Authorize(t.Context(), request, user, nil)
	require.NoError(t, err)
	require.Len(t, grant.PermissionSets, 1)
	assert.Empty(t, grant.AllowedPermissionSets, "metadata routes are served by the authentication-only grant")

	// First-match ordering applies, so the specific entry must precede the
	// wildcard entry it is meant to shadow.
	doc.Clients = append([]clientPolicyEntry{{
		AuthType: clientAuthKubernetesBearer, Subject: "alice", Access: []clientPolicyAccess{{PermissionSetName: "Alice Reader", k8sRequirementsAny: true}},
	}}, doc.Clients...)
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)
	grant, err = policy.Authorize(t.Context(), request, user, nil)
	require.NoError(t, err)
	assert.Equal(t, "Alice Reader", grant.PermissionSets[0].GetName())
	grant, err = policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "bob"}, nil)
	require.NoError(t, err)
	assert.Empty(t, grant.AllowedPermissionSets, "metadata routes are served by the authentication-only grant")

	doc.Version++
	updateClientPolicy(t, client, doc)
	require.Eventually(t, func() bool { return policy.policy.Load() == nil }, 5*time.Second, 10*time.Millisecond)
	_, err = policy.Authorize(t.Context(), request, user, nil)
	require.Error(t, err)
	doc.Version--
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)

	doc.Clients = []clientPolicyEntry{}
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)
	_, err = policy.Authorize(t.Context(), request, user, nil)
	require.Error(t, err)
	require.NoError(t, client.CoreV1().ConfigMaps(cm.Namespace).Delete(t.Context(), cm.Name, metav1.DeleteOptions{}))
	require.Eventually(t, func() bool {
		snapshot := policy.policy.Load()
		return snapshot != nil && len(snapshot.document.Clients) == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	_, err = client.CoreV1().ConfigMaps(cm.Namespace).Get(t.Context(), cm.Name, metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "deletion must not recreate the custom document")
	_, err = policy.Authorize(t.Context(), request, user, nil)
	require.Error(t, err)
}

// The "any" sentinel is recognized by its decoded JSON value, so escaped
// spellings such as "\u0061ny" declare an any-grant too.
func TestParseClientPolicyEscapedAny(t *testing.T) {
	doc, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","httpRequestScopes":{"/v1/example":["GET"]},"k8sRequirements":"\u0061ny"}]}]}`}})
	require.NoError(t, err)
	require.Len(t, doc.Clients, 1)
	assert.True(t, doc.Clients[0].Access[0].k8sRequirementsAny)
}

func TestClientPolicyAbsentDocument(t *testing.T) {
	doc, err := parseClientPolicy(nil)
	require.NoError(t, err)
	require.NotNil(t, doc)
	assert.Equal(t, clientPolicyVersion, doc.Version)
	assert.Empty(t, doc.Clients)
}

func TestClientPolicyPreservesExistingConfig(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "true")
	t.Setenv(env.CentralProxyEnabled.EnvVar(), "true")
	for name, data := range map[string]string{
		"valid":   `{"version":1,"clients":[]}`,
		"edited":  `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":"any"}]}]}`,
		"invalid": `{"version":2,"clients":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: ClientPolicyConfigMapName, Namespace: pods.GetPodNamespace()},
				Data:       map[string]string{ClientPolicyDataKey: data},
			}
			client := fake.NewClientset(cm)
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			err := policy.EnsureDefaults(t.Context())
			if name == "invalid" {
				require.Error(t, err)
				assert.False(t, policy.ready.Load())
			} else {
				require.NoError(t, err)
				parsed, parseErr := parseClientPolicy(cm)
				require.NoError(t, parseErr)
				waitForClientPolicy(t, policy, *parsed)
			}
			got, err := client.CoreV1().ConfigMaps(cm.Namespace).Get(t.Context(), cm.Name, metav1.GetOptions{})
			require.NoError(t, err)
			assert.Equal(t, data, got.Data[ClientPolicyDataKey])
			for _, action := range client.Actions() {
				assert.NotContains(t, []string{"create", "update", "patch", "delete"}, action.GetVerb())
			}
		})
	}
}

func TestClientPolicyRejectsMalformedConfig(t *testing.T) {
	for name, change := range map[string]func(*clientPolicyDocument){
		"auth-only without scopes":  func(p *clientPolicyDocument) { p.Clients[0].Access[0].PermissionSetName = "" },
		"both selectors":            func(p *clientPolicyDocument) { p.Clients[1].Access[0].PermissionSetName = accesscontrol.ConsoleProxy },
		"invalid ID":                func(p *clientPolicyDocument) { p.Clients[1].Access[0].PermissionSetID = "invalid" },
		"whitespace name":           func(p *clientPolicyDocument) { p.Clients[0].Access[0].PermissionSetName = " Reader " },
		"unsupported version":       func(p *clientPolicyDocument) { p.Version++ },
		"unknown auth":              func(p *clientPolicyDocument) { p.Clients[0].AuthType = "other" },
		"missing CA":                func(p *clientPolicyDocument) { p.Clients[0].CARef = nil },
		"null CA":                   func(p *clientPolicyDocument) { p.Clients[0].CARef = json.RawMessage(`null`) },
		"incomplete CA":             func(p *clientPolicyDocument) { p.Clients[0].CARef = json.RawMessage(`{"namespace":"ns"}`) },
		"bearer CA":                 func(p *clientPolicyDocument) { p.Clients[1].CARef = p.Clients[0].CARef },
		"empty subject":             func(p *clientPolicyDocument) { p.Clients[0].Subject = "" },
		"subject whitespace":        func(p *clientPolicyDocument) { p.Clients[0].Subject = " alice " },
		"malformed subject pattern": func(p *clientPolicyDocument) { p.Clients[0].Subject = "[" },
		"permission-set grant without requirements": func(p *clientPolicyDocument) {
			p.Clients[1].Access[0].K8sRequirements = nil
		},
		`"any" on certificate client`: func(p *clientPolicyDocument) {
			p.Clients[0].Access[0].k8sRequirementsAny = true
		},
		"requirements on certificate client": func(p *clientPolicyDocument) {
			p.Clients[0].Access[0].K8sRequirements = defaultConsoleK8sRequirements()
		},
		"invalid requirement scope": func(p *clientPolicyDocument) {
			p.Clients[1].Access[0].K8sRequirements[0].Scope = "everywhere"
		},
		"requirements without verbs": func(p *clientPolicyDocument) {
			p.Clients[1].Access[0].K8sRequirements[0].Verbs = nil
		},
		"whitespace requirement resource": func(p *clientPolicyDocument) {
			p.Clients[1].Access[0].K8sRequirements[0].Resource = " pods "
		},
		"too many clients": func(p *clientPolicyDocument) {
			p.Clients = nil
			for i := range maxClientPolicyEntries + 1 {
				p.Clients = append(p.Clients, clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: fmt.Sprintf("user-%d", i), Access: []clientPolicyAccess{{PermissionSetName: "Reader"}}})
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			doc := testClientPolicyDocument(t)
			change(&doc)
			_, err := parseClientPolicy(policyConfigMap(t, doc))
			require.Error(t, err)
		})
	}
	for name, data := range map[string]string{
		"unknown field":                                    `{"version":1,"clients":[],"other":true}`,
		"unknown nested field":                             `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","permissionSetName":"Reader","other":true}]}`,
		"duplicate top key":                                `{"version":1,"version":1,"clients":[]}`,
		"duplicate nested key":                             `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","subject":"bob","permissionSetName":"Reader"}]}`,
		"case alias duplicate":                             `{"version":1,"Version":1,"clients":[]}`,
		"duplicate CA key":                                 `{"version":1,"clients":[{"authType":"mtls","subject":"alice","permissionSetName":"Reader","caRef":{"namespace":"ns","namespace":"other","configMap":"ca","key":"ca"}}]}`,
		"unknown CA field":                                 `{"version":1,"clients":[{"authType":"mtls","subject":"alice","permissionSetName":"Reader","caRef":{"namespace":"ns","configMap":"ca","key":"ca","other":true}}]}`,
		"requirements as string":                           `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":"pods"}]}]}`,
		"requirements as object":                           `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":{"resource":"pods","verbs":["get"],"scope":"namespace"}}]}]}`,
		"requirements as boolean":                          `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":true}]}]}`,
		"requirements omitted":                             `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader"}]}]}`,
		"requirements empty":                               `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":[]}]}]}`,
		"requirements empty on certificate client":         `{"version":1,"clients":[{"authType":"mtls","subject":"custom-client","caRef":{"namespace":"ns","configMap":"ca","key":"ca"},"access":[{"permissionSetName":"Reader","k8sRequirements":[]}]}]}`,
		"explicit null requirements on certificate client": `{"version":1,"clients":[{"authType":"mtls","subject":"custom-client","caRef":{"namespace":"ns","configMap":"ca","key":"ca"},"access":[{"permissionSetName":"Reader","k8sRequirements":null}]}]}`,
		"flat selector rejected":                           `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","permissionSetName":"Reader"}]}`,
		"HTTP scopes rejected":                             `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","permissionSetName":"Reader","httpRequestScopes":{"/":["GET"]}}]}`,
		"trailing document":                                `{"version":1,"clients":[]} {}`,
		"null":                                             `null`,
		"malformed":                                        `{"version":`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: data}})
			require.Error(t, err)
		})
	}
}

func TestClientPolicyValidationErrorOmitsSubject(t *testing.T) {
	doc := testClientPolicyDocument(t)
	doc.Clients[0].Subject = "custom-client[" // unclosed character class: invalid glob
	_, err := parseClientPolicy(policyConfigMap(t, doc))
	require.ErrorContains(t, err, "invalid client subject pattern at entry 0")
	assert.NotContains(t, err.Error(), "custom-client[", "validation errors must not quote subject patterns")
}

func TestClientPolicyAllowsCaseDistinctScopePaths(t *testing.T) {
	doc := testClientPolicyDocument(t)
	doc.Clients[0].Access[0].HTTPScopes = tokens.HTTPRequestScopes{
		"/v1/Example": {http.MethodGet}, "/v1/example": {http.MethodGet},
	}
	_, err := parseClientPolicy(policyConfigMap(t, doc))
	require.NoError(t, err, "scope paths differing only in case are distinct")
}

func TestClientPolicyScopeKeyChecksAcceptFieldSpellingVariants(t *testing.T) {
	access := func(field string) string {
		return fmt.Sprintf(`{"permissionSetName":"Reader","k8sRequirements":"any",%q:{"/v1/Example":["GET"],"/v1/example":["GET"]}}`, field)
	}
	for name, scopesField := range map[string]string{
		"json tag":       "httpRequestScopes",
		"go field name":  "HTTPRequestScopes",
		"uppercased tag": "HTTPREQUESTSCOPES",
	} {
		t.Run(name, func(t *testing.T) {
			data := fmt.Sprintf(`{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[%s]}]}`, access(scopesField))
			_, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: data}})
			require.NoError(t, err, "encoding/json accepts this field spelling, so its scope paths keep map-key semantics")
		})
	}
	t.Run("duplicate scope path under an alternate spelling", func(t *testing.T) {
		data := fmt.Sprintf(`{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[%s]}]}`,
			`{"permissionSetName":"Reader","k8sRequirements":"any","HTTPRequestScopes":{"/v1/example":["GET"],"/v1/example":["POST"]}}`)
		_, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: data}})
		require.Error(t, err, "an exact scope path duplicate must be rejected under any accepted field spelling")
	})
	t.Run("field spelling duplicates are rejected", func(t *testing.T) {
		data := `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":"any","httpRequestScopes":{"/v1/example":["GET"]},"HTTPRequestScopes":{"/v1/images":["GET"]}}]}]}`
		_, err := parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: data}})
		require.Error(t, err, "field spellings that fold to the same member must be rejected like struct keys")
	})
}

func TestClientPolicyAcceptsExplicitAnyRequirements(t *testing.T) {
	// A permission-set grant declared "any" is reviewed like a grant without
	// requirements: no SubjectAccessReview runs for it, and explicitness is
	// its only distinction.
	policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
		AuthType: clientAuthKubernetesBearer, Subject: "alice",
		Access: []clientPolicyAccess{{
			PermissionSetName: "Custom Reader", k8sRequirementsAny: true,
			HTTPScopes: tokens.HTTPRequestScopes{"/custom/route": {http.MethodGet}},
		}},
	}}})
	req := httptest.NewRequest(http.MethodGet, "/custom/route", nil)
	req.Header.Set("Authorization", "Bearer reviewed")
	grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "alice"},
		func(grant *ClientPolicyGrant) error {
			require.Empty(t, grant.K8sRequirements, "declared \"any\" grants must run no checks")
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, "Custom Reader", grant.PermissionSets[0].GetName())

	_, err = parseClientPolicy(&corev1.ConfigMap{Data: map[string]string{ClientPolicyDataKey: `{"version":1,"clients":[{"authType":"kubernetesBearer","subject":"alice","access":[{"permissionSetName":"Reader","k8sRequirements":"any"}]}]}`}})
	require.NoError(t, err, "the raw string form must parse")
}

func TestClientPolicyAcceptsAuthOnlyGrants(t *testing.T) {
	consoleID := accesscontrol.DefaultPermissionSetIDs[accesscontrol.ConsoleProxy]
	t.Run("wildcard bearer client", func(t *testing.T) {
		policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
			AuthType: clientAuthKubernetesBearer, Subject: "*",
			Access: []clientPolicyAccess{
				{PermissionSetID: consoleID, HTTPScopes: tokens.HTTPRequestScopes{"/api/graphql": {http.MethodPost}},
					K8sRequirements: defaultConsoleK8sRequirements()},
				{HTTPScopes: tokens.HTTPRequestScopes{"/v1/metadata": {http.MethodGet}}},
			},
		}}})
		request := httptest.NewRequest(http.MethodGet, "/v1/metadata", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "alice"}, nil)
		require.NoError(t, err)
		assert.Empty(t, grant.AllowedPermissionSets, "the authentication-only grant serves metadata routes")
		require.Len(t, grant.PermissionSets, 1, "the console grant remains configured")
		request = httptest.NewRequest(http.MethodPost, "/api/graphql", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		grant, err = policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "bob"}, nil)
		require.NoError(t, err)
		require.Len(t, grant.AllowedPermissionSets, 1)
		assert.Equal(t, consoleID, grant.AllowedPermissionSets[0].GetId())
	})
	t.Run("exact bearer client", func(t *testing.T) {
		policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
			AuthType: clientAuthKubernetesBearer, Subject: "alice",
			Access: []clientPolicyAccess{
				{PermissionSetName: "Cluster Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/v1/images": {http.MethodGet}}},
				{HTTPScopes: tokens.HTTPRequestScopes{"/v1/metadata": {http.MethodGet}}},
			},
		}}})
		request := httptest.NewRequest(http.MethodGet, "/v1/metadata", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "alice"}, nil)
		require.NoError(t, err)
		assert.Empty(t, grant.AllowedPermissionSets)
	})
}

func TestClientPolicyCanonicalizesWildcardPermissionSetIDs(t *testing.T) {
	consoleID := accesscontrol.DefaultPermissionSetIDs[accesscontrol.ConsoleProxy]
	for name, id := range map[string]string{
		"uppercase": strings.ToUpper(consoleID),
		"braced":    "{" + consoleID + "}",
		"compact":   strings.ReplaceAll(consoleID, "-", ""),
	} {
		t.Run(name, func(t *testing.T) {
			doc := consoleClientPolicyFixture()
			doc.Clients[0].Access[0].PermissionSetID = id
			policy := newStaticClientPolicy(t, doc)
			request := httptest.NewRequest(http.MethodGet, "/v1/metadata", nil)
			request.Header.Set("Authorization", "Bearer reviewed")
			grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "alice"}, nil)
			require.NoError(t, err)
			require.Len(t, grant.PermissionSets, 1)
			assert.Equal(t, consoleID, grant.PermissionSets[0].GetId())
		})
	}
}

func TestClientPolicyRejectsEquivalentPermissionSetIDs(t *testing.T) {
	consoleID := accesscontrol.DefaultPermissionSetIDs[accesscontrol.ConsoleProxy]
	for name, id := range map[string]string{
		"uppercase": strings.ToUpper(consoleID),
		"braced":    "{" + consoleID + "}",
		"compact":   strings.ReplaceAll(consoleID, "-", ""),
	} {
		t.Run(name, func(t *testing.T) {
			doc := clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{{
				AuthType: clientAuthKubernetesBearer, Subject: "alice",
				Access: []clientPolicyAccess{{PermissionSetID: consoleID, k8sRequirementsAny: true}, {PermissionSetID: id, k8sRequirementsAny: true}},
			}}}
			_, err := parseClientPolicy(policyConfigMap(t, doc))
			require.ErrorContains(t, err, "duplicate permission set")
		})
	}
}

// TestDefaultConsoleK8sRequirements verifies the default console grant's
// Kubernetes mirror: the workload resources its data routes surface, with the
// OpenShift-only resource present on OpenShift alone.
func TestDefaultConsoleK8sRequirements(t *testing.T) {
	for name, openshift := range map[string]bool{"Kubernetes": false, "OpenShift": true} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env.OpenshiftAPI.EnvVar(), strconv.FormatBool(openshift))
			requirements := defaultConsoleK8sRequirements()
			resources := make([]string, 0, len(requirements))
			for _, requirement := range requirements {
				assert.Equal(t, []string{"get", "list"}, requirement.Verbs)
				assert.Equal(t, k8sRequirementScopeNamespace, requirement.Scope)
				resources = append(resources, requirement.String())
			}
			expected := []string{
				"pods.core", "replicationcontrollers.core", "daemonsets.apps", "deployments.apps",
				"replicasets.apps", "statefulsets.apps", "cronjobs.batch", "jobs.batch",
			}
			if openshift {
				expected = append(expected, "deploymentconfigs.apps.openshift.io")
			}
			assert.ElementsMatch(t, expected, resources)
		})
	}
}

// TestClientPolicyDuplicateEntriesFallThrough verifies that duplicate client
// entries form capability tiers: entries are evaluated in document order and
// the first one whose grants admit the request and whose requirements the user
// passes wins, with only permission denials falling through.
func TestClientPolicyDuplicateEntriesFallThrough(t *testing.T) {
	requirement := func(resource string) clientPolicyK8sRequirement {
		return clientPolicyK8sRequirement{Resource: resource, Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}
	}
	broad := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
		PermissionSetName: "Broad Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/deployments": {http.MethodGet}},
		K8sRequirements: []clientPolicyK8sRequirement{requirement("secrets")},
	}}}
	narrow := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
		PermissionSetName: "Narrow Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/deployments": {http.MethodGet}},
		K8sRequirements: []clientPolicyK8sRequirement{requirement("configmaps")},
	}}}
	authorizeAs := func(t *testing.T, doc clientPolicyDocument, allowedResource string) (*ClientPolicyGrant, error) {
		t.Helper()
		policy := newStaticClientPolicy(t, doc)
		request := httptest.NewRequest(http.MethodGet, "/v1/deployments", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		return policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "test-user"},
			func(grant *ClientPolicyGrant) error {
				for _, requirement := range grant.K8sRequirements {
					if requirement.Resource == allowedResource {
						return nil
					}
				}
				return pkghttputil.NewError(http.StatusForbidden, "user lacks requirements")
			})
	}
	tiered := clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{broad, narrow}}

	t.Run("capable user matches the first entry", func(t *testing.T) {
		grant, err := authorizeAs(t, tiered, "secrets")
		require.NoError(t, err)
		assert.Equal(t, "Broad Reader", grant.PermissionSets[0].GetName())
	})
	t.Run("less capable user falls through to the narrower entry", func(t *testing.T) {
		grant, err := authorizeAs(t, tiered, "configmaps")
		require.NoError(t, err)
		assert.Equal(t, "Narrow Reader", grant.PermissionSets[0].GetName())
	})
	t.Run("denial of every tier rejects with the first denial", func(t *testing.T) {
		_, err := authorizeAs(t, tiered, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "user lacks requirements")
	})
	t.Run("evaluation errors fail closed", func(t *testing.T) {
		policy := newStaticClientPolicy(t, tiered)
		request := httptest.NewRequest(http.MethodGet, "/v1/deployments", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		_, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "test-user"},
			func(grant *ClientPolicyGrant) error {
				return errors.New("SubjectAccessReview unavailable")
			})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SubjectAccessReview unavailable")
	})
	t.Run("exact entries shadow the wildcard", func(t *testing.T) {
		// The wildcard precedes the exact entry and its requirements pass, but a
		// denying exact entry must not fall back to the wildcard default.
		wildcard := consoleClientPolicyFixture().Clients[0]
		_, err := authorizeAs(t, clientPolicyDocument{Version: clientPolicyVersion,
			Clients: []clientPolicyEntry{wildcard, narrow}}, "pods")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "user lacks requirements")
	})
	t.Run("entries that do not admit the route run no requirements", func(t *testing.T) {
		otherRoute := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "test-user", Access: []clientPolicyAccess{{
			PermissionSetName: "Other Reader", HTTPScopes: tokens.HTTPRequestScopes{"/v1/secrets": {http.MethodGet}},
			K8sRequirements: []clientPolicyK8sRequirement{requirement("secrets")},
		}}}
		policy := newStaticClientPolicy(t, clientPolicyDocument{Version: clientPolicyVersion,
			Clients: []clientPolicyEntry{otherRoute, narrow}})
		request := httptest.NewRequest(http.MethodGet, "/v1/deployments", nil)
		request.Header.Set("Authorization", "Bearer reviewed")
		var checked []string
		grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "test-user"},
			func(grant *ClientPolicyGrant) error {
				for _, requirement := range grant.K8sRequirements {
					checked = append(checked, requirement.Resource)
				}
				return nil
			})
		require.NoError(t, err)
		assert.Equal(t, "Narrow Reader", grant.PermissionSets[0].GetName())
		assert.Equal(t, []string{"configmaps"}, checked)
	})
}

// TestClientPolicyCertificateTierEvaluationErrorsFailClosed pins the
// certificate counterpart of the tier fall-through semantics: an unavailable
// CA is an evaluation error, not a permission denial, so it must fail closed
// instead of falling through to a later entry whose CA would serve the
// request. Definitive certificate denials keep falling through.
func TestClientPolicyCertificateTierEvaluationErrorsFailClosed(t *testing.T) {
	narrowCA, narrowKey := testProxyCA(t)
	cert := signedTestCertificate(t, narrowCA, narrowKey, "custom-client", x509.ExtKeyUsageClientAuth)
	narrowRef, err := json.Marshal(clientPolicyCARef{
		Namespace: env.SecureMetricsClientCANamespace.Setting(),
		ConfigMap: env.SecureMetricsClientCAConfigMap.Setting() + "-narrow",
		Key:       env.SecureMetricsClientCAKey.Setting(),
	})
	require.NoError(t, err)
	entry := func(name string, caRef json.RawMessage) clientPolicyEntry {
		return clientPolicyEntry{AuthType: clientAuthMTLS, Subject: "custom-client", CARef: caRef,
			Access: []clientPolicyAccess{{PermissionSetName: name}}}
	}
	doc := clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{
		entry("Broad Reader", testClientCARef(t)), entry("Narrow Reader", narrowRef),
	}}
	narrowCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: env.SecureMetricsClientCANamespace.Setting(),
			Name:      env.SecureMetricsClientCAConfigMap.Setting() + "-narrow",
		},
		Data: map[string]string{env.SecureMetricsClientCAKey.Setting(): string(
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: narrowCA.Raw}))},
	}
	request := httptest.NewRequest(http.MethodGet, "/custom", nil)
	request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert.Leaf}}

	t.Run("unavailable CA of an earlier tier fails closed", func(t *testing.T) {
		// The broad tier's CA watch never synchronized while the narrow tier's
		// synced CA trusts the certificate, so falling through would serve the
		// request under a grant the evaluation never conclusively allowed.
		policy := newStaticClientPolicy(t, doc, narrowCM)
		_, err := policy.Authorize(t.Context(), request, nil, nil)
		require.Error(t, err)
		assert.Equal(t, http.StatusServiceUnavailable, pkghttputil.StatusFromError(err),
			"the unavailable CA must fail closed instead of falling through to the narrower tier")
	})
	t.Run("certificate denial of an earlier tier falls through", func(t *testing.T) {
		broadCA, _ := testProxyCA(t)
		policy := newStaticClientPolicy(t, doc, clientCAConfigMap(broadCA), narrowCM)
		grant, err := policy.Authorize(t.Context(), request, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "Narrow Reader", grant.PermissionSets[0].GetName(),
			"a certificate the earlier tier's CA rejects must still match the later tier that trusts it")
	})
}

// TestK8sRequirementsIdentityIsUnambiguous verifies that structurally distinct
// requirements never share an identity for deduplication or cache keys.
func TestK8sRequirementsIdentityIsUnambiguous(t *testing.T) {
	core := clientPolicyK8sRequirement{Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}
	literalCoreGroup := core
	literalCoreGroup.Group = "core"
	dotted := clientPolicyK8sRequirement{Resource: "deployments.apps", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}
	split := clientPolicyK8sRequirement{Resource: "deployments", Group: "apps", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace}
	assert.NotEqual(t, core.key(), literalCoreGroup.key(),
		`the empty group and a literal "core" group build different SubjectAccessReviews`)
	assert.NotEqual(t, dotted.key(), split.key(), "a dotted resource must not collide with a resource and group pair")
	grant := clientPolicyAccess{K8sRequirements: []clientPolicyK8sRequirement{core, literalCoreGroup, core, split, dotted}}
	assert.Len(t, unionK8sRequirements([]clientPolicyAccess{grant}), 4, "only exact duplicates collapse")
}

func TestClientPolicyExactBearerOverridesWildcard(t *testing.T) {
	for name, exactFirst := range map[string]bool{"exact first": true, "wildcard first": false} {
		t.Run(name, func(t *testing.T) {
			exact := clientPolicyEntry{AuthType: clientAuthKubernetesBearer, Subject: "alice", Access: []clientPolicyAccess{{PermissionSetName: "Custom Reader", k8sRequirementsAny: true}}}
			wildcard := consoleClientPolicyFixture().Clients[0]
			doc := clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{wildcard, exact}}
			if exactFirst {
				doc.Clients = []clientPolicyEntry{exact, wildcard}
			}
			policy := newStaticClientPolicy(t, doc)
			req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
			req.Header.Set("Authorization", "Bearer reviewed")
			grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "alice"}, nil)
			require.NoError(t, err)
			assert.Equal(t, exact.Access[0].PermissionSetName, grant.PermissionSets[0].GetName())
			req.Method = http.MethodGet
			req.URL.Path = "/v1/metadata"
			grant, err = policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "bob"}, nil)
			require.NoError(t, err)
			assert.Empty(t, grant.AllowedPermissionSets, "metadata routes are served by the authentication-only grant")
			_, err = policy.Authorize(t.Context(), req, nil, nil)
			require.Error(t, err)
			_, err = policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{}, nil)
			require.Error(t, err)
			req.Header.Del("Authorization")
			_, err = policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "alice"}, nil)
			require.Error(t, err)
		})
	}
}

func TestClientPolicyGlobSubjects(t *testing.T) {
	for name, tc := range map[string]struct {
		pattern   string
		username  string
		wantMatch bool
	}{
		"partial glob matches":           {pattern: "system:serviceaccount:ci:*", username: "system:serviceaccount:ci:bot", wantMatch: true},
		"partial glob rejects outsiders": {pattern: "system:serviceaccount:ci:*", username: "kube:admin"},
		"metacharacter-free is literal":  {pattern: "system:serviceaccount:ci:bot", username: "system:serviceaccount:ci:other"},
		"alternation matches a branch":   {pattern: "client-{alice,bob}", username: "client-bob", wantMatch: true},
		"alternation rejects its text":   {pattern: "client-{alice,bob}", username: "client-{alice,bob}"},
		"escaped metacharacters are literal": {
			pattern: `client-\{alice,bob\}`, username: "client-{alice,bob}", wantMatch: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{{
				AuthType: clientAuthKubernetesBearer, Subject: tc.pattern,
				Access: []clientPolicyAccess{{PermissionSetName: "CI Reader", k8sRequirementsAny: true}},
			}}})
			req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
			req.Header.Set("Authorization", "Bearer reviewed")
			grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: tc.username}, nil)
			if tc.wantMatch {
				require.NoError(t, err)
				assert.Equal(t, "CI Reader", grant.PermissionSets[0].GetName())
			} else {
				require.Error(t, err)
			}
		})
	}
}

// TestClientPolicyMetacharacterSubjectIsNotAnIdentity verifies that a subject
// with unescaped metacharacters is a pattern, not an identity: a client
// presenting the pattern's literal text never exact-matches the entry, so the
// entry cannot shadow broad entries for that client.
func TestClientPolicyMetacharacterSubjectIsNotAnIdentity(t *testing.T) {
	alternation := clientPolicyEntry{
		AuthType: clientAuthKubernetesBearer, Subject: "client-{alice,bob}",
		Access: []clientPolicyAccess{{PermissionSetName: "Alternation Reader", k8sRequirementsAny: true}},
	}
	fallback := clientPolicyEntry{
		AuthType: clientAuthKubernetesBearer, Subject: "client-*",
		Access: []clientPolicyAccess{{PermissionSetName: "Fallback Reader", k8sRequirementsAny: true}},
	}
	policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{alternation, fallback}})
	for name, tc := range map[string]struct {
		username string
		wantSet  string
	}{
		"branch subject gets the alternation entry": {username: "client-alice", wantSet: "Alternation Reader"},
		"literal pattern text gets the fallback":    {username: "client-{alice,bob}", wantSet: "Fallback Reader"},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
			req.Header.Set("Authorization", "Bearer reviewed")
			grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: tc.username}, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.wantSet, grant.PermissionSets[0].GetName())
		})
	}

	t.Run("glob self-match is not exact identity", func(t *testing.T) {
		// The second entry's glob matches its own text, but that must not
		// make it exact: the client named client-* stays with the first
		// entry in pattern order instead of being shadowed by the text-equal
		// pattern.
		first := clientPolicyEntry{
			AuthType: clientAuthKubernetesBearer, Subject: `client-?*`,
			Access: []clientPolicyAccess{{PermissionSetName: "Question Reader", k8sRequirementsAny: true}},
		}
		textEqual := clientPolicyEntry{
			AuthType: clientAuthKubernetesBearer, Subject: "client-*",
			Access: []clientPolicyAccess{{PermissionSetName: "Fallback Reader", k8sRequirementsAny: true}},
		}
		policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{first, textEqual}})
		req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
		req.Header.Set("Authorization", "Bearer reviewed")
		grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "client-*"}, nil)
		require.NoError(t, err)
		assert.Equal(t, "Question Reader", grant.PermissionSets[0].GetName())
	})

	t.Run("escaped metacharacters grant an exact identity", func(t *testing.T) {
		// An entry that escapes its metacharacters names a literal identity,
		// and so shadows a patterned entry for that subject regardless of
		// document order — the README's escape hatch for such subjects.
		patterned := clientPolicyEntry{
			AuthType: clientAuthKubernetesBearer, Subject: "client-?*",
			Access: []clientPolicyAccess{{PermissionSetName: "Question Reader", k8sRequirementsAny: true}},
		}
		escaped := clientPolicyEntry{
			AuthType: clientAuthKubernetesBearer, Subject: `client-\*`,
			Access: []clientPolicyAccess{{PermissionSetName: "Literal Reader", k8sRequirementsAny: true}},
		}
		policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{patterned, escaped}})
		req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
		req.Header.Set("Authorization", "Bearer reviewed")
		grant, err := policy.Authorize(t.Context(), req, &authenticationv1.UserInfo{Username: "client-*"}, nil)
		require.NoError(t, err)
		assert.Equal(t, "Literal Reader", grant.PermissionSets[0].GetName())
	})
}

func TestClientPolicyGlobCertificateSubjects(t *testing.T) {
	ca, key := testProxyCA(t)
	for name, tc := range map[string]struct {
		pattern   string
		cn        string
		wantMatch bool
	}{
		"globbed common name":               {pattern: "custom-*", cn: "custom-client", wantMatch: true},
		"wildcard trusts the referenced CA": {pattern: "*", cn: "any-client", wantMatch: true},
		"unmatched common name":             {pattern: "custom-*", cn: "console-client"},
		"alternation matches a branch":      {pattern: "custom-{a,b}", cn: "custom-b", wantMatch: true},
		"alternation rejects its text":      {pattern: "custom-{a,b}", cn: "custom-{a,b}"},
	} {
		t.Run(name, func(t *testing.T) {
			policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{{
				AuthType: clientAuthMTLS, Subject: tc.pattern, CARef: testClientCARef(t),
				Access: []clientPolicyAccess{{PermissionSetName: "Custom Reader"}},
			}}}, clientCAConfigMap(ca))
			cert := signedTestCertificate(t, ca, key, tc.cn, x509.ExtKeyUsageClientAuth)
			req := httptest.NewRequest(http.MethodDelete, "/custom/route", nil)
			req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert.Leaf}}
			grant, err := policy.Authorize(t.Context(), req, nil, nil)
			if tc.wantMatch {
				require.NoError(t, err)
				assert.Equal(t, "Custom Reader", grant.PermissionSets[0].GetName())
				assert.Equal(t, tc.cn, grant.Subject, "the resolved common name, not the pattern, identifies the client")
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestClientPolicyAuthorizeSplitsConfiguredAndAllowedGrants(t *testing.T) {
	for name, tc := range map[string]struct {
		access      []clientPolicyAccess
		method      string
		path        string
		wantAllowed []string
	}{
		"only the route-matching grant is allowed": {
			access: []clientPolicyAccess{
				{PermissionSetName: "Deployment Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/api/graphql": {http.MethodPost}}},
				{PermissionSetName: "Image Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/v1/images": {http.MethodGet}}},
			},
			method: http.MethodPost, path: "/api/graphql",
			wantAllowed: []string{"Deployment Reader"},
		},
		"unrestricted grant stays available on every route": {
			access: []clientPolicyAccess{
				{PermissionSetName: "Deployment Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/api/graphql": {http.MethodPost}}},
				{PermissionSetName: "Cluster Reader", k8sRequirementsAny: true},
			},
			method: http.MethodGet, path: "/v1/namespaces",
			wantAllowed: []string{"Cluster Reader"},
		},
		"console grant is matched by its route alone": {
			access: []clientPolicyAccess{
				{PermissionSetName: accesscontrol.ConsoleProxy, k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/v1/metadata": {http.MethodGet}}},
				{PermissionSetName: "Image Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/v1/images": {http.MethodGet}}},
			},
			method: http.MethodGet, path: "/v1/metadata",
			wantAllowed: []string{accesscontrol.ConsoleProxy},
		},
		"authentication-only grant carries no permission set": {
			access: []clientPolicyAccess{
				{HTTPScopes: tokens.HTTPRequestScopes{"/v1/metadata": {http.MethodGet}}},
				{PermissionSetName: "Image Reader", k8sRequirementsAny: true, HTTPScopes: tokens.HTTPRequestScopes{"/v1/images": {http.MethodGet}}},
			},
			method: http.MethodGet, path: "/v1/metadata",
			wantAllowed: []string{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			policy := newStaticClientPolicy(t, clientPolicyDocument{Version: 1, Clients: []clientPolicyEntry{{
				AuthType: clientAuthKubernetesBearer, Subject: "alice", Access: tc.access,
			}}})
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request.Header.Set("Authorization", "Bearer reviewed-token")
			grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "alice"}, nil)
			require.NoError(t, err)
			configured := 0
			for _, access := range tc.access {
				if access.PermissionSetID != "" || access.PermissionSetName != "" {
					configured++
				}
			}
			require.Len(t, grant.PermissionSets, configured, "authentication-only grants select no permission set")
			allowed := make([]string, 0, len(grant.AllowedPermissionSets))
			for _, set := range grant.AllowedPermissionSets {
				allowed = append(allowed, set.GetName())
			}
			assert.Equal(t, tc.wantAllowed, allowed)
		})
	}
}

func TestClientPolicyPerEntryCAAndNoRequestAPIReads(t *testing.T) {
	firstCA, firstKey := testProxyCA(t)
	secondCA, secondKey := testProxyCA(t)
	firstCM := clientCAConfigMap(firstCA)
	secondCM := clientCAConfigMap(secondCA)
	secondCM.Name = "second-client-ca"
	doc := consoleClientPolicyFixture()
	firstRef := clientPolicyCARef{Namespace: firstCM.Namespace, ConfigMap: firstCM.Name, Key: env.SecureMetricsClientCAKey.Setting()}
	firstRefJSON, err := json.Marshal(firstRef)
	require.NoError(t, err)
	ref := clientPolicyCARef{Namespace: secondCM.Namespace, ConfigMap: secondCM.Name, Key: env.SecureMetricsClientCAKey.Setting()}
	refJSON, err := json.Marshal(ref)
	require.NoError(t, err)
	doc.Clients = append(doc.Clients,
		clientPolicyEntry{AuthType: clientAuthMTLS, Subject: "first-client", CARef: firstRefJSON, Access: []clientPolicyAccess{{PermissionSetName: "Custom Reader"}}},
		clientPolicyEntry{AuthType: clientAuthMTLS, Subject: "second-client", CARef: refJSON, Access: []clientPolicyAccess{{PermissionSetName: "Custom Reader"}}},
	)
	client := fake.NewClientset(firstCM, secondCM, policyConfigMap(t, consoleClientPolicyFixture()))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)
	// Both CA watches publish roots independently, and the reassignment below
	// immediately relies on the first CA's roots, so wait for both.
	require.Eventually(t, func() bool {
		snapshot := policy.policy.Load()
		return snapshot != nil &&
			snapshot.caRoots[firstRef] != nil && snapshot.caRoots[firstRef].roots.Load() != nil &&
			snapshot.caRoots[ref] != nil && snapshot.caRoots[ref].roots.Load() != nil
	}, 5*time.Second, 10*time.Millisecond)
	client.PrependReactor("get", "configmaps", func(k8sTesting.Action) (bool, runtime.Object, error) {
		t.Error("authorization must use watched ConfigMaps")
		return true, nil, errors.New("API unavailable")
	})
	good := signedTestCertificate(t, secondCA, secondKey, "second-client", x509.ExtKeyUsageClientAuth)
	wrongCA := signedTestCertificate(t, firstCA, firstKey, "second-client", x509.ExtKeyUsageClientAuth)
	for name, cert := range map[string]tls.Certificate{"matching CA": good, "other trusted CA": wrongCA} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/custom", nil)
			request.Header.Set("Authorization", "Bearer reviewed")
			request.TLS = &tls.ConnectionState{
				PeerCertificates: []*x509.Certificate{cert.Leaf},
				VerifiedChains:   [][]*x509.Certificate{{cert.Leaf, firstCA}},
			}
			grant, err := policy.authorizeRequest(t.Context(), request, func() (*authenticationv1.UserInfo, error) {
				t.Fatal("certificate must prevent bearer fallback")
				return nil, nil
			}, nil)
			if name == "other trusted CA" {
				require.Error(t, err)
				assert.Nil(t, grant)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "Custom Reader", grant.PermissionSets[0].GetName())
			}
		})
	}
	oldWatch := policy.policy.Load().caRoots[ref]
	doc.Clients[2].CARef = doc.Clients[1].CARef
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)
	assert.NotContains(t, policy.policy.Load().caRoots, ref)
	select {
	case <-oldWatch.stop:
	default:
		t.Fatal("removed CA reference is still watched")
	}
	request := httptest.NewRequest(http.MethodGet, "/custom", nil)
	request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{wrongCA.Leaf}}
	_, err = policy.Authorize(t.Context(), request, nil, nil)
	require.NoError(t, err, "the updated entry must use its newly referenced CA")
	request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{good.Leaf}}
	_, err = policy.Authorize(t.Context(), request, nil, nil)
	require.Error(t, err, "the old entry CA must no longer authorize this identity")
}

func TestClientCARootsAndWatchInvalidation(t *testing.T) {
	ca, _ := testProxyCA(t)
	cm := clientCAConfigMap(ca)
	ref := clientPolicyCARef{Namespace: cm.Namespace, ConfigMap: cm.Name, Key: env.SecureMetricsClientCAKey.Setting()}
	for name, data := range map[string]string{
		"empty": "", "malformed": "invalid", "trailing junk": cm.Data[ref.Key] + "junk",
		"leading junk":            "junk" + cm.Data[ref.Key],
		"wrong block":             strings.ReplaceAll(cm.Data[ref.Key], "CERTIFICATE", "PRIVATE KEY"),
		"skipped malformed block": "-----BEGIN CERTIFICATE-----\n!!!\n-----END CERTIFICATE-----\n" + cm.Data[ref.Key],
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseClientCARoots([]byte(data))
			require.Error(t, err)
		})
	}
	// A bundle of several valid CA blocks must remain accepted.
	bundle, err := parseClientCARoots([]byte(cm.Data[ref.Key] + cm.Data[ref.Key]))
	require.NoError(t, err)
	require.NotNil(t, bundle)
	watch := &clientCAWatch{}
	watch.update(cm, ref)
	require.NotNil(t, watch.roots.Load())
	other := cm.DeepCopy()
	other.Name = "other"
	other.Data[ref.Key] = "invalid"
	watch.update(other, ref)
	assert.NotNil(t, watch.roots.Load())
	assert.Nil(t, watchedConfigMap(cache.DeletedFinalStateUnknown{Obj: other}, ref.Namespace, ref.ConfigMap))
	assert.Same(t, cm, watchedConfigMap(cache.DeletedFinalStateUnknown{Obj: cm}, ref.Namespace, ref.ConfigMap))
	delete(cm.Data, ref.Key)
	watch.update(cm, ref)
	assert.Nil(t, watch.roots.Load())
}

func TestUnavailableCADoesNotBlockStartup(t *testing.T) {
	t.Setenv("POD_NAMESPACE", "proxy-policy-test")
	// The custom client's CA ConfigMap lives in a namespace the Sensor service
	// account cannot watch, so its CA watch never synchronizes.
	client := fake.NewClientset(policyConfigMap(t, testClientPolicyDocument(t)))
	client.PrependReactor("list", "configmaps", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() == env.SecureMetricsClientCANamespace.Setting() {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", errors.New("unreadable namespace"))
		}
		return false, nil, nil
	})
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.NoError(t, policy.EnsureDefaults(t.Context()))

	snapshot := policy.policy.Load()
	require.NotNil(t, snapshot)
	ref := clientPolicyCARef{
		Namespace: env.SecureMetricsClientCANamespace.Setting(),
		ConfigMap: env.SecureMetricsClientCAConfigMap.Setting(),
		Key:       env.SecureMetricsClientCAKey.Setting(),
	}
	caWatch := snapshot.caRoots[ref]
	require.NotNil(t, caWatch, "the unavailable CA watch must still be started")
	assert.Nil(t, caWatch.roots.Load(), "the unavailable CA must not have roots")

	bearer := httptest.NewRequest(http.MethodGet, "/v1/featureflags", nil)
	bearer.Header.Set("Authorization", "Bearer console-token")
	grant, err := policy.Authorize(t.Context(), bearer, &authenticationv1.UserInfo{Username: "alice"}, nil)
	require.NoError(t, err, "unrelated clients must remain available")
	assert.Equal(t, clientAuthKubernetesBearer, grant.AuthType)

	ca, key := testProxyCA(t)
	cert := signedTestCertificate(t, ca, key, "custom-client", x509.ExtKeyUsageClientAuth)
	request := httptest.NewRequest(http.MethodGet, "/custom", nil)
	request.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert.Leaf}}
	_, err = policy.Authorize(t.Context(), request, nil, nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, pkghttputil.StatusFromError(err), "the custom client must fail closed")
}
