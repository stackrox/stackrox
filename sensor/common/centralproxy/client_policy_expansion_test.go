package centralproxy

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func unsetPolicyTestEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

func TestSeedClientPolicy(t *testing.T) {
	t.Setenv(env.SecureMetricsClientCertCN.EnvVar(), "overridden-subject")
	t.Setenv(env.SecureMetricsClientCANamespace.EnvVar(), "overridden-namespace")
	t.Setenv(env.SecureMetricsClientCAConfigMap.EnvVar(), "overridden-configmap")
	t.Setenv(env.SecureMetricsClientCAKey.EnvVar(), "overridden-key")
	doc := seedClientPolicy()
	require.Equal(t, clientPolicyVersion, doc.Version)
	require.Len(t, doc.Clients, 1)
	entry := doc.Clients[0]
	assert.Equal(t, clientAuthMTLS, entry.AuthType)
	assert.Equal(t, "${ROX_SECURE_METRICS_CLIENT_CERT_CN}", entry.Subject)
	assert.JSONEq(t, `{
		"namespace":"${ROX_SECURE_METRICS_CLIENT_CA_NS}",
		"configMap":"${ROX_SECURE_METRICS_CLIENT_CA_CFG}",
		"key":"${ROX_SECURE_METRICS_CLIENT_CA_KEY}"
	}`, string(entry.CARef))
	require.Len(t, entry.Access, 1)
	assert.Empty(t, entry.Access[0].PermissionSetID)
	assert.Equal(t, accesscontrol.OpenShiftPrometheusMetricsReader, entry.Access[0].PermissionSetName)
	assert.Equal(t, tokens.HTTPRequestScopes{"/metrics": {http.MethodGet}}, entry.Access[0].HTTPScopes)
}

func TestClientPolicyExpandsRegisteredDefaults(t *testing.T) {
	for _, setting := range []env.Setting{
		env.SecureMetricsClientCertCN, env.SecureMetricsClientCANamespace,
		env.SecureMetricsClientCAConfigMap, env.SecureMetricsClientCAKey,
	} {
		unsetPolicyTestEnv(t, setting.EnvVar())
	}
	parsed, err := parseClientPolicy(policyConfigMap(t, seedClientPolicy()))
	require.NoError(t, err)
	require.Len(t, parsed.Clients, 1)
	assert.Equal(t, "system:serviceaccount:openshift-monitoring:prometheus-k8s", parsed.Clients[0].Subject)
	assert.Equal(t, clientPolicyCARef{
		Namespace: "kube-system", ConfigMap: "extension-apiserver-authentication", Key: "client-ca-file",
	}, parsed.Clients[0].caRef)
}

func TestClientPolicyVariableResolution(t *testing.T) {
	for name, tc := range map[string]struct {
		variable string
		value    string
		unset    bool
		wantErr  bool
	}{
		"registered override": {variable: env.SecureMetricsClientCertCN.EnvVar(), value: "custom-subject"},
		"raw environment":     {variable: "CLIENT_POLICY_TEST_SUBJECT", value: "raw-subject"},
		"unknown variable":    {variable: "CLIENT_POLICY_TEST_UNKNOWN", unset: true, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.unset {
				unsetPolicyTestEnv(t, tc.variable)
			} else {
				t.Setenv(tc.variable, tc.value)
			}
			doc := testClientPolicyDocument(t)
			doc.Clients[0].Subject = "${" + tc.variable + "}"
			for configMapName := range map[string]struct{}{
				ClientPolicyConfigMapName: {}, "another-custom-document": {}, "": {},
			} {
				cm := policyConfigMap(t, doc)
				cm.Name = configMapName
				parsed, err := parseClientPolicy(cm)
				if tc.wantErr {
					require.ErrorContains(t, err, tc.variable)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, tc.value, parsed.Clients[0].Subject)
			}
		})
	}
}

func TestClientPolicyExpandsCAReferences(t *testing.T) {
	t.Setenv(env.SecureMetricsClientCANamespace.EnvVar(), "metrics-namespace")
	t.Setenv(env.SecureMetricsClientCAConfigMap.EnvVar(), "metrics-ca.example")
	t.Setenv(env.SecureMetricsClientCAKey.EnvVar(), "ca.crt")
	parsed, err := parseClientPolicy(policyConfigMap(t, seedClientPolicy()))
	require.NoError(t, err)
	assert.Equal(t, clientPolicyCARef{
		Namespace: "metrics-namespace", ConfigMap: "metrics-ca.example", Key: "ca.crt",
	}, parsed.Clients[0].caRef)
}

func TestClientPolicyDefaultsDoNotExpandVariables(t *testing.T) {
	t.Setenv("CLIENT_POLICY_TEST_SUBJECT", "expanded-subject")
	doc := consoleClientPolicyFixture()
	doc.Clients[0].Subject = "${CLIENT_POLICY_TEST_SUBJECT}"
	cm := policyConfigMap(t, doc)
	cm.Name = ClientPolicyDefaultsConfigMapName
	_, err := parseClientPolicy(cm)
	require.ErrorContains(t, err, "defaults")
	assert.NotContains(t, err.Error(), "expanded-subject")
}

func TestClientPolicyRejectsVariablesInForbiddenFields(t *testing.T) {
	t.Setenv("CLIENT_POLICY_TEST_VALUE", "Reader")
	for name, change := range map[string]func(*clientPolicyEntry){
		"auth type": func(entry *clientPolicyEntry) { entry.AuthType = "${CLIENT_POLICY_TEST_VALUE}" },
		"permission set name": func(entry *clientPolicyEntry) {
			entry.Access[0].PermissionSetName = "prefix-${CLIENT_POLICY_TEST_VALUE}"
		},
		"permission set ID": func(entry *clientPolicyEntry) {
			entry.Access[0].PermissionSetName = ""
			entry.Access[0].PermissionSetID = "${CLIENT_POLICY_TEST_VALUE}"
		},
		"HTTP path": func(entry *clientPolicyEntry) {
			entry.Access[0].HTTPScopes = tokens.HTTPRequestScopes{"/${CLIENT_POLICY_TEST_VALUE}": {http.MethodGet}}
		},
		"HTTP method": func(entry *clientPolicyEntry) {
			entry.Access[0].HTTPScopes = tokens.HTTPRequestScopes{"/metrics": {"${CLIENT_POLICY_TEST_VALUE}"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			doc := testClientPolicyDocument(t)
			change(&doc.Clients[0])
			_, err := parseClientPolicy(policyConfigMap(t, doc))
			require.Error(t, err)
		})
	}
}

func TestClientPolicyRejectsMalformedVariableTokens(t *testing.T) {
	t.Setenv("CLIENT_POLICY_TEST_VALUE", "valid")
	for name, value := range map[string]string{
		"prefix":        "prefix-${CLIENT_POLICY_TEST_VALUE}",
		"suffix":        "${CLIENT_POLICY_TEST_VALUE}-suffix",
		"multiple":      "${CLIENT_POLICY_TEST_VALUE}${CLIENT_POLICY_TEST_VALUE}",
		"unterminated":  "${CLIENT_POLICY_TEST_VALUE",
		"empty":         "${}",
		"nested":        "${${CLIENT_POLICY_TEST_VALUE}}",
		"shell default": "${CLIENT_POLICY_TEST_VALUE:-fallback}",
		"whitespace":    "${ CLIENT_POLICY_TEST_VALUE }",
	} {
		t.Run(name, func(t *testing.T) {
			for field, set := range expandablePolicyTestFields() {
				t.Run(field, func(t *testing.T) {
					doc := testClientPolicyDocument(t)
					set(t, &doc.Clients[0], value)
					_, err := parseClientPolicy(policyConfigMap(t, doc))
					require.Error(t, err)
				})
			}
		})
	}
}

func TestClientPolicyRejectsVariablesInK8sRequirements(t *testing.T) {
	t.Setenv("CLIENT_POLICY_TEST_VALUE", "pods")
	for name, change := range map[string]func(*clientPolicyK8sRequirement){
		"resource": func(requirement *clientPolicyK8sRequirement) {
			requirement.Resource = "${CLIENT_POLICY_TEST_VALUE}"
		},
		"group": func(requirement *clientPolicyK8sRequirement) {
			requirement.Group = "${CLIENT_POLICY_TEST_VALUE}"
		},
		"scope": func(requirement *clientPolicyK8sRequirement) {
			requirement.Scope = "${CLIENT_POLICY_TEST_VALUE}"
		},
		"verbs": func(requirement *clientPolicyK8sRequirement) {
			requirement.Verbs = []string{"get", "${CLIENT_POLICY_TEST_VALUE}"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			doc := bearerPolicyFixture("alice")
			requirement := clientPolicyK8sRequirement{
				Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace,
			}
			change(&requirement)
			doc.Clients[0].Access[0].K8sRequirements = []clientPolicyK8sRequirement{requirement}
			_, err := parseClientPolicy(policyConfigMap(t, doc))
			require.ErrorContains(t, err, "non-expandable")
		})
	}
}

func expandablePolicyTestFields() map[string]func(*testing.T, *clientPolicyEntry, string) {
	caField := func(field string) func(*testing.T, *clientPolicyEntry, string) {
		return func(t *testing.T, entry *clientPolicyEntry, value string) {
			t.Helper()
			var ref map[string]string
			require.NoError(t, json.Unmarshal(entry.CARef, &ref))
			ref[field] = value
			data, err := json.Marshal(ref)
			require.NoError(t, err)
			entry.CARef = data
		}
	}
	return map[string]func(*testing.T, *clientPolicyEntry, string){
		"subject":   func(_ *testing.T, entry *clientPolicyEntry, value string) { entry.Subject = value },
		"namespace": caField("namespace"),
		"configMap": caField("configMap"),
		"key":       caField("key"),
	}
}

func TestClientPolicyRejectsInvalidExpandedValues(t *testing.T) {
	for name, value := range map[string]string{
		"empty": "", "multiline": "first\nsecond", "carriage return": "first\rsecond",
		"leading whitespace": " value", "trailing whitespace": "value ",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLIENT_POLICY_TEST_VALUE", value)
			for field, set := range expandablePolicyTestFields() {
				t.Run(field, func(t *testing.T) {
					doc := testClientPolicyDocument(t)
					set(t, &doc.Clients[0], "${CLIENT_POLICY_TEST_VALUE}")
					_, err := parseClientPolicy(policyConfigMap(t, doc))
					require.Error(t, err)
					if value != "" {
						assert.NotContains(t, err.Error(), value)
					}
				})
			}
		})
	}
}

func TestClientPolicyRejectsInvalidCANames(t *testing.T) {
	for name, value := range map[string]string{
		"uppercase": "INVALID", "underscore": "invalid_name", "slash": "invalid/name",
		"leading dash": "-invalid", "trailing dash": "invalid-", "too long": strings.Repeat("a", 254),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CLIENT_POLICY_TEST_VALUE", value)
			for field, set := range expandablePolicyTestFields() {
				if field != "namespace" && field != "configMap" {
					continue
				}
				t.Run(field, func(t *testing.T) {
					for form, input := range map[string]string{"literal": value, "expanded": "${CLIENT_POLICY_TEST_VALUE}"} {
						t.Run(form, func(t *testing.T) {
							doc := testClientPolicyDocument(t)
							set(t, &doc.Clients[0], input)
							_, err := parseClientPolicy(policyConfigMap(t, doc))
							require.Error(t, err)
							assert.NotContains(t, err.Error(), value)
						})
					}
				})
			}
		})
	}
}

func TestClientPolicyAcceptsWildcardGrants(t *testing.T) {
	for name, grant := range map[string]clientPolicyAccess{
		"custom name":         {PermissionSetName: "Custom Reader"},
		"non-console ID":      {PermissionSetID: accesscontrol.OpenShiftPrometheusMetricsReaderID},
		"authentication only": {HTTPScopes: tokens.HTTPRequestScopes{"/metrics": {http.MethodGet}}},
	} {
		t.Run(name, func(t *testing.T) {
			if grant.PermissionSetName != "" || grant.PermissionSetID != "" {
				grant.K8sRequirements = []clientPolicyK8sRequirement{{
					Resource: "pods", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace,
				}}
			}
			doc := clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
				AuthType: clientAuthKubernetesBearer, Subject: "*", Access: []clientPolicyAccess{grant},
			}}}
			_, err := parseClientPolicy(policyConfigMap(t, doc))
			require.NoError(t, err)
		})
	}
}
