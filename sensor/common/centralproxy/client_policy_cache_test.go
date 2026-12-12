package centralproxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
	"k8s.io/client-go/kubernetes/fake"
	k8sTesting "k8s.io/client-go/testing"
)

func defaultsPolicyConfigMap(t testing.TB, doc clientPolicyDocument) *corev1.ConfigMap {
	t.Helper()
	cm := policyConfigMap(t, doc)
	cm.Name = ClientPolicyDefaultsConfigMapName
	return cm
}

func bearerPolicyFixture(subject string) clientPolicyDocument {
	return clientPolicyDocument{Version: clientPolicyVersion, Clients: []clientPolicyEntry{{
		AuthType: clientAuthKubernetesBearer, Subject: subject,
		Access: []clientPolicyAccess{{PermissionSetName: subject + " Reader"}},
	}}}
}

func TestClientPolicyBootstrap(t *testing.T) {
	for name, tc := range map[string]struct {
		openshift string
		enabled   string
		wantSeed  bool
	}{
		"OpenShift enabled":  {openshift: "true", enabled: "true", wantSeed: true},
		"boolean aliases":    {openshift: "1", enabled: "1", wantSeed: true},
		"OpenShift disabled": {openshift: "true", enabled: "false"},
		"non-OpenShift":      {openshift: "false", enabled: "true"},
		"both disabled":      {openshift: "false", enabled: "false"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env.OpenshiftAPI.EnvVar(), tc.openshift)
			t.Setenv(env.CentralProxyEnabled.EnvVar(), tc.enabled)
			client := fake.NewClientset()
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.NoError(t, policy.EnsureDefaults(t.Context()))
			assert.True(t, policy.ready.Load())
			require.NotNil(t, policy.policy.Load())
			cm, err := client.CoreV1().ConfigMaps(pods.GetPodNamespace()).Get(t.Context(), ClientPolicyConfigMapName, metav1.GetOptions{})
			if tc.wantSeed {
				require.NoError(t, err)
				want, marshalErr := json.Marshal(seedClientPolicy())
				require.NoError(t, marshalErr)
				assert.JSONEq(t, string(want), cm.Data[ClientPolicyDataKey])
				parsed, parseErr := parseClientPolicy(cm)
				require.NoError(t, parseErr)
				waitForClientPolicy(t, policy, *parsed)
			} else {
				require.True(t, apierrors.IsNotFound(err))
				assert.Empty(t, policy.policy.Load().document.Clients)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "create" {
					require.True(t, tc.wantSeed, "disabled bootstrap must not create ConfigMaps")
					cm := action.(k8sTesting.CreateAction).GetObject().(*corev1.ConfigMap)
					assert.Equal(t, ClientPolicyConfigMapName, cm.Name)
				}
			}
			_, err = client.CoreV1().ConfigMaps(pods.GetPodNamespace()).Get(t.Context(), ClientPolicyDefaultsConfigMapName, metav1.GetOptions{})
			assert.True(t, apierrors.IsNotFound(err), "installation defaults are never created by Sensor")
		})
	}
}

func TestClientPolicyUnionUpdatesAndDeletion(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	custom := bearerPolicyFixture("custom")
	defaults := bearerPolicyFixture("default")
	client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	union := clientPolicyDocument{Version: clientPolicyVersion, Clients: append(custom.Clients, defaults.Clients...)}
	waitForClientPolicy(t, policy, union)

	custom = bearerPolicyFixture("updated-custom")
	updateClientPolicy(t, client, custom)
	union.Clients = append(custom.Clients, defaults.Clients...)
	waitForClientPolicy(t, policy, union)

	defaults = bearerPolicyFixture("updated-default")
	cm := defaultsPolicyConfigMap(t, defaults)
	_, err := client.CoreV1().ConfigMaps(cm.Namespace).Update(t.Context(), cm, metav1.UpdateOptions{})
	require.NoError(t, err)
	union.Clients = append(custom.Clients, defaults.Clients...)
	waitForClientPolicy(t, policy, union)

	require.NoError(t, client.CoreV1().ConfigMaps(cm.Namespace).Delete(t.Context(), ClientPolicyConfigMapName, metav1.DeleteOptions{}))
	waitForClientPolicy(t, policy, defaults)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	_, err = client.CoreV1().ConfigMaps(cm.Namespace).Get(t.Context(), ClientPolicyConfigMapName, metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))

	_, err = client.CoreV1().ConfigMaps(cm.Namespace).Create(t.Context(), policyConfigMap(t, custom), metav1.CreateOptions{})
	require.NoError(t, err)
	waitForClientPolicy(t, policy, union)
	require.NoError(t, client.CoreV1().ConfigMaps(cm.Namespace).Delete(t.Context(), ClientPolicyDefaultsConfigMapName, metav1.DeleteOptions{}))
	waitForClientPolicy(t, policy, custom)
	require.NoError(t, client.CoreV1().ConfigMaps(cm.Namespace).Delete(t.Context(), ClientPolicyConfigMapName, metav1.DeleteOptions{}))
	require.Eventually(t, func() bool {
		snapshot := policy.policy.Load()
		return snapshot != nil && len(snapshot.document.Clients) == 0
	}, 5*time.Second, 10*time.Millisecond)
}

func TestClientPolicyDefaultsWithoutCustomDocument(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	for name, haveDefaults := range map[string]bool{"existing defaults": true, "defaults added later": false} {
		t.Run(name, func(t *testing.T) {
			client := fake.NewClientset()
			defaults := bearerPolicyFixture("default")
			cm := defaultsPolicyConfigMap(t, defaults)
			if haveDefaults {
				_, err := client.CoreV1().ConfigMaps(cm.Namespace).Create(t.Context(), cm, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.NoError(t, policy.EnsureDefaults(t.Context()))
			if !haveDefaults {
				require.NotNil(t, policy.policy.Load())
				assert.Empty(t, policy.policy.Load().document.Clients)
				_, err := client.CoreV1().ConfigMaps(cm.Namespace).Create(t.Context(), cm, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			waitForClientPolicy(t, policy, defaults)
			_, err := client.CoreV1().ConfigMaps(cm.Namespace).Get(t.Context(), ClientPolicyConfigMapName, metav1.GetOptions{})
			assert.True(t, apierrors.IsNotFound(err))
		})
	}
}

func TestClientPolicyInvalidDocumentFailsEntireUnion(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	for name, invalidName := range map[string]string{
		"custom": ClientPolicyConfigMapName, "defaults": ClientPolicyDefaultsConfigMapName,
	} {
		t.Run(name, func(t *testing.T) {
			custom := bearerPolicyFixture("custom")
			defaults := bearerPolicyFixture("default")
			client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.NoError(t, policy.EnsureDefaults(t.Context()))
			maps := client.CoreV1().ConfigMaps(pods.GetPodNamespace())
			cm, err := maps.Get(t.Context(), invalidName, metav1.GetOptions{})
			require.NoError(t, err)
			cm.Data[ClientPolicyDataKey] = `{"version":2,"clients":[]}`
			_, err = maps.Update(t.Context(), cm, metav1.UpdateOptions{})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return policy.policy.Load() == nil }, 5*time.Second, 10*time.Millisecond)
			for _, subject := range []string{"custom", "default"} {
				request := httptest.NewRequest(http.MethodGet, "/custom", nil)
				request.Header.Set("Authorization", "Bearer reviewed")
				_, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: subject})
				require.Error(t, err)
				assert.Equal(t, http.StatusServiceUnavailable, pkghttputil.StatusFromError(err))
			}
			require.NoError(t, maps.Delete(t.Context(), invalidName, metav1.DeleteOptions{}))
			remaining := custom
			if invalidName == ClientPolicyConfigMapName {
				remaining = defaults
			}
			waitForClientPolicy(t, policy, remaining)
		})
	}
}

func TestClientPolicyRejectsInvalidInitialUnion(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	for name, documents := range map[string]func() (clientPolicyDocument, clientPolicyDocument){
		"too many combined entries": func() (clientPolicyDocument, clientPolicyDocument) {
			custom := bearerPolicyFixture("custom")
			defaults := clientPolicyDocument{Version: clientPolicyVersion}
			for i := range maxClientPolicyEntries {
				defaults.Clients = append(defaults.Clients, bearerPolicyFixture(fmt.Sprintf("default-%d", i)).Clients[0])
			}
			return custom, defaults
		},
		"invalid custom": func() (clientPolicyDocument, clientPolicyDocument) {
			custom := bearerPolicyFixture("custom")
			custom.Version++
			return custom, bearerPolicyFixture("default")
		},
		"invalid defaults": func() (clientPolicyDocument, clientPolicyDocument) {
			defaults := bearerPolicyFixture("default")
			defaults.Version++
			return bearerPolicyFixture("custom"), defaults
		},
	} {
		t.Run(name, func(t *testing.T) {
			custom, defaults := documents()
			client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.Error(t, policy.EnsureDefaults(t.Context()))
			assert.False(t, policy.ready.Load())
		})
	}
}

// TestClientPolicyCustomDuplicateShadowsDefaults covers an administrator entry
// whose identity collides with an installation-rendered entry: the combined
// policy stays valid, and the custom entry takes precedence by entry order.
func TestClientPolicyCustomDuplicateShadowsDefaults(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	custom := bearerPolicyFixture("same")
	defaults := bearerPolicyFixture("same")
	defaults.Clients[0].Access[0].PermissionSetName = "Defaults Reader"
	client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.NoError(t, policy.EnsureDefaults(t.Context()), "a duplicate identity across documents must not invalidate the policy")
	union := clientPolicyDocument{Version: clientPolicyVersion, Clients: append(custom.Clients, defaults.Clients...)}
	waitForClientPolicy(t, policy, union)
	request := httptest.NewRequest(http.MethodGet, "/custom", nil)
	request.Header.Set("Authorization", "Bearer reviewed")
	grant, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: "same"})
	require.NoError(t, err)
	assert.Equal(t, "same Reader", grant.PermissionSets[0].GetName(), "the custom entry must shadow the matching defaults entry")
}

func TestClientPolicyUnionValidationOnUpdate(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	for name, change := range map[string]func(*clientPolicyDocument){
		"entry cap": func(defaults *clientPolicyDocument) {
			for i := 1; i < maxClientPolicyEntries; i++ {
				defaults.Clients = append(defaults.Clients, bearerPolicyFixture(fmt.Sprintf("default-%d", i)).Clients[0])
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			custom := bearerPolicyFixture("custom")
			defaults := bearerPolicyFixture("default")
			client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.NoError(t, policy.EnsureDefaults(t.Context()))
			change(&defaults)
			cm := defaultsPolicyConfigMap(t, defaults)
			_, err := client.CoreV1().ConfigMaps(cm.Namespace).Update(t.Context(), cm, metav1.UpdateOptions{})
			require.NoError(t, err)
			require.Eventually(t, func() bool { return policy.policy.Load() == nil }, 5*time.Second, 10*time.Millisecond)
			require.NoError(t, client.CoreV1().ConfigMaps(cm.Namespace).Delete(t.Context(), ClientPolicyConfigMapName, metav1.DeleteOptions{}))
			waitForClientPolicy(t, policy, defaults)
		})
	}
}

func TestClientPolicyInvalidCADoesNotStartWatch(t *testing.T) {
	t.Setenv("CLIENT_POLICY_TEST_NAMESPACE", "INVALID_NAMESPACE")
	doc := testClientPolicyDocument(t)
	expandablePolicyTestFields()["namespace"](t, &doc.Clients[0], "${CLIENT_POLICY_TEST_NAMESPACE}")
	client := fake.NewClientset(policyConfigMap(t, doc))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()))
	for _, action := range client.Actions() {
		assert.NotEqual(t, "INVALID_NAMESPACE", action.GetNamespace())
	}
}

func TestClientPolicyBootstrapPreservesConcurrentCreate(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "true")
	t.Setenv(env.CentralProxyEnabled.EnvVar(), "true")
	cm := policyConfigMap(t, bearerPolicyFixture("admin"))
	client := fake.NewClientset()
	client.PrependReactor("create", "configmaps", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		require.NoError(t, client.Tracker().Add(cm))
		return true, nil, apierrors.NewAlreadyExists(corev1.Resource("configmaps"), cm.Name)
	})
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.NoError(t, policy.EnsureDefaults(t.Context()))
	waitForClientPolicy(t, policy, bearerPolicyFixture("admin"))
	got, err := client.CoreV1().ConfigMaps(cm.Namespace).Get(t.Context(), cm.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, cm.Data, got.Data)
}
