package centralproxy

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
		Access: []clientPolicyAccess{{PermissionSetName: subject + " Reader", k8sRequirementsAny: true}},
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
				_, err := policy.Authorize(t.Context(), request, &authenticationv1.UserInfo{Username: subject}, nil)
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

func TestClientPolicyUnionDuplicateIdentitiesUseCustomFirst(t *testing.T) {
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	for name, subject := range map[string]string{"exact identity": "alice", "wildcard identity": "*"} {
		t.Run(name, func(t *testing.T) {
			custom := bearerPolicyFixture(subject)
			custom.Clients[0].Access[0].PermissionSetName = "Custom Reader"
			custom.Clients[0].Access[0].K8sRequirements = []clientPolicyK8sRequirement{{
				Resource: "secrets", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace,
			}}
			defaults := bearerPolicyFixture(subject)
			defaults.Clients[0].Access[0].PermissionSetName = "Default Reader"
			defaults.Clients[0].Access[0].K8sRequirements = []clientPolicyK8sRequirement{{
				Resource: "configmaps", Verbs: []string{"get"}, Scope: k8sRequirementScopeNamespace,
			}}
			client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
			policy := NewClientPolicy(client)
			t.Cleanup(policy.Stop)
			require.NoError(t, policy.EnsureDefaults(t.Context()))
			waitForClientPolicy(t, policy, clientPolicyDocument{
				Version: clientPolicyVersion, Clients: append(custom.Clients, defaults.Clients...),
			})
			request := httptest.NewRequest(http.MethodGet, "/custom", nil)
			request.Header.Set("Authorization", "Bearer reviewed")
			user := &authenticationv1.UserInfo{Username: "alice"}
			for scenario, tc := range map[string]struct {
				denyCustom bool
				wantSet    string
				wantChecks []string
			}{
				"custom takes priority": {wantSet: "Custom Reader", wantChecks: []string{"secrets"}},
				"denial falls through":  {denyCustom: true, wantSet: "Default Reader", wantChecks: []string{"secrets", "configmaps"}},
			} {
				t.Run(scenario, func(t *testing.T) {
					var checked []string
					grant, err := policy.Authorize(t.Context(), request, user, func(grant *ClientPolicyGrant) error {
						require.Len(t, grant.K8sRequirements, 1)
						resource := grant.K8sRequirements[0].Resource
						checked = append(checked, resource)
						if tc.denyCustom && resource == "secrets" {
							return pkghttputil.NewError(http.StatusForbidden, "custom requirements denied")
						}
						return nil
					})
					require.NoError(t, err)
					require.Len(t, grant.AllowedPermissionSets, 1)
					assert.Equal(t, tc.wantSet, grant.AllowedPermissionSets[0].GetName())
					assert.Equal(t, tc.wantChecks, checked)
				})
			}
			require.NoError(t, client.CoreV1().ConfigMaps(pods.GetPodNamespace()).Delete(
				t.Context(), ClientPolicyConfigMapName, metav1.DeleteOptions{}))
			waitForClientPolicy(t, policy, defaults)
			grant, err := policy.Authorize(t.Context(), request, user, nil)
			require.NoError(t, err)
			require.Len(t, grant.AllowedPermissionSets, 1)
			assert.Equal(t, "Default Reader", grant.AllowedPermissionSets[0].GetName())
		})
	}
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

// shortenInitializationPacing shortens the initialization pacing variables for
// the test and restores them afterwards.
func shortenInitializationPacing(t *testing.T) {
	t.Helper()
	oldTimeout, oldRetryDelay, oldMaxRetryDelay := clientPolicyTimeout, clientPolicyRetryDelay, clientPolicyMaxRetryDelay
	clientPolicyTimeout = 1 * time.Second * testInitializationPacingMultiplier
	clientPolicyRetryDelay = time.Millisecond
	clientPolicyMaxRetryDelay = 4 * time.Millisecond
	t.Cleanup(func() {
		clientPolicyTimeout, clientPolicyRetryDelay, clientPolicyMaxRetryDelay = oldTimeout, oldRetryDelay, oldMaxRetryDelay
	})
}

func TestClientPolicyRetriesInitialization(t *testing.T) {
	shortenInitializationPacing(t)
	client := fake.NewClientset(policyConfigMap(t, testClientPolicyDocument(t)))
	// The flag holds the GET failures active for the whole initial attempt and
	// is cleared only once that attempt returned. A counter that fails only
	// the first calls would let an informer retry inside the widened race
	// window synchronize halfway and succeed, making the test flaky.
	var failInitialAttempt atomic.Bool
	client.PrependReactor("get", "configmaps", func(k8sTesting.Action) (bool, runtime.Object, error) {
		if failInitialAttempt.Load() {
			return true, nil, apierrors.NewServiceUnavailable("API unavailable")
		}
		return false, nil, nil
	})
	failInitialAttempt.Store(true)
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()), "the initial attempt must fail")
	failInitialAttempt.Store(false)
	errc := make(chan error, 1)
	go func() { errc <- policy.EnsureDefaultsUntilReady(t.Context()) }()
	select {
	case err := <-errc:
		require.NoError(t, err, "a recovered API must not require a Sensor restart")
	case <-time.After(10 * time.Second):
		t.Fatal("the retry loop never recovered from the API failure")
	}
	assert.True(t, policy.ready.Load())
	assert.NotNil(t, policy.policy.Load())
}

func TestClientPolicyRetriesWatchInitialization(t *testing.T) {
	shortenInitializationPacing(t)
	client := fake.NewClientset(policyConfigMap(t, testClientPolicyDocument(t)))
	// Held for the whole initial attempt as in TestClientPolicyRetriesInitialization:
	// the reflector's internal re-LIST near 800ms must fail together with the
	// first one, not revive the attempt halfway.
	var failInitialAttempt atomic.Bool
	client.PrependReactor("list", "configmaps", func(k8sTesting.Action) (bool, runtime.Object, error) {
		if failInitialAttempt.Load() {
			return true, nil, apierrors.NewServiceUnavailable("API unavailable")
		}
		return false, nil, nil
	})
	failInitialAttempt.Store(true)
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()), "watch synchronization must fail")
	failInitialAttempt.Store(false)
	errc := make(chan error, 1)
	go func() { errc <- policy.EnsureDefaultsUntilReady(t.Context()) }()
	select {
	case err := <-errc:
		require.NoError(t, err, "a recovered API must not require a Sensor restart")
	case <-time.After(10 * time.Second):
		t.Fatal("the retry loop never recovered from the watch failure")
	}
	// The recovered attempt's watches must observe updates.
	doc := testClientPolicyDocument(t)
	doc.Clients[0].Subject = "renamed-client"
	updateClientPolicy(t, client, doc)
	waitForClientPolicy(t, policy, doc)
}

func TestClientPolicyInitializationRetryStopsWithPolicy(t *testing.T) {
	shortenInitializationPacing(t)
	client := fake.NewClientset()
	var attempts atomic.Int32
	client.PrependReactor("get", "configmaps", func(k8sTesting.Action) (bool, runtime.Object, error) {
		attempts.Add(1)
		return true, nil, apierrors.NewServiceUnavailable("API unavailable")
	})
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	errc := make(chan error, 1)
	go func() { errc <- policy.EnsureDefaultsUntilReady(t.Context()) }()
	require.Eventually(t, func() bool { return attempts.Load() >= 2 },
		5*time.Second, time.Millisecond, "the retry loop must keep attempting")
	policy.Stop()
	select {
	case err := <-errc:
		require.Error(t, err, "a stopped policy must stop retrying")
	case <-time.After(5 * time.Second):
		t.Fatal("the retry loop kept running after Stop")
	}
	assert.False(t, policy.ready.Load())
}

// An attempt that synchronized its informers during teardown must not publish
// after Stop: the published snapshot and replacement CA watches would outlive
// the stopped handler, and ready would report a stopped policy as available.
func TestClientPolicyStopDuringAttemptDoesNotPublish(t *testing.T) {
	shortenInitializationPacing(t)
	client := fake.NewClientset(policyConfigMap(t, testClientPolicyDocument(t)))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	policy.Stop()
	err := policy.EnsureDefaults(t.Context())
	require.Error(t, err, "an attempt that lost the race with Stop must fail")
	assert.False(t, policy.ready.Load())
	assert.Nil(t, policy.policy.Load())
	policy.watchMu.Lock()
	assert.Empty(t, policy.caWatches)
	policy.watchMu.Unlock()
	require.Error(t, policy.EnsureDefaultsUntilReady(t.Context()), "a stopped policy must not serve a recovered attempt")
	assert.False(t, policy.ready.Load())
}

// An attempt whose watches only partially synchronized still published an
// interim snapshot, starting the CA watches its document references. The
// failure cleanup must release those watches and the snapshot: no later
// attempt is guaranteed to replace them, so they would keep polling the API
// with no owner left to stop them.
func TestClientPolicyFailedAttemptReleasesCAWatches(t *testing.T) {
	shortenInitializationPacing(t)
	client := fake.NewClientset(policyConfigMap(t, testClientPolicyDocument(t)))
	// The custom document list succeeds, so the attempt publishes an interim
	// snapshot with a CA watch before synchronization completes; the defaults
	// list fails until the attempt budget expires.
	client.PrependReactor("list", "configmaps", func(action k8sTesting.Action) (bool, runtime.Object, error) {
		fields := action.(k8sTesting.ListAction).GetListRestrictions().Fields.String()
		if strings.Contains(fields, ClientPolicyDefaultsConfigMapName) {
			return true, nil, apierrors.NewServiceUnavailable("defaults unavailable")
		}
		return false, nil, nil
	})
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()), "the defaults watch must never synchronize")
	policy.watchMu.Lock()
	assert.Empty(t, policy.caWatches, "a failed attempt must release the CA watches it started")
	policy.watchMu.Unlock()
	assert.Nil(t, policy.policy.Load(), "the interim snapshot must not outlive the failed attempt")
}

// An invalid defaults document makes an attempt store nil and fail. When its
// ConfigMap is deleted before the next attempt, nothing ever observes the
// deletion, so the nil entry must not survive into that attempt's state —
// otherwise every retry fails forever and the proxy stays unavailable.
func TestClientPolicyRetryDropsDeletedInvalidDocument(t *testing.T) {
	shortenInitializationPacing(t)
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	custom := bearerPolicyFixture("custom")
	defaults := bearerPolicyFixture("default")
	defaults.Version++
	client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()), "the initial attempt must fail on the invalid document")
	require.NoError(t, client.CoreV1().ConfigMaps(pods.GetPodNamespace()).
		Delete(t.Context(), ClientPolicyDefaultsConfigMapName, metav1.DeleteOptions{}))
	errc := make(chan error, 1)
	go func() { errc <- policy.EnsureDefaultsUntilReady(t.Context()) }()
	select {
	case err := <-errc:
		require.NoError(t, err, "a deleted invalid document must not keep the retries failing")
	case <-time.After(10 * time.Second):
		t.Fatal("the retries never recovered from the deleted invalid document")
	}
	waitForClientPolicy(t, policy, clientPolicyDocument{Version: clientPolicyVersion, Clients: custom.Clients})
}

// A valid custom document stored by a failed attempt must not outlive its
// ConfigMap either: carried into a successful attempt it would authorize the
// deleted client again, with no watch ever having re-observed it.
func TestClientPolicyRetryDropsDeletedValidDocument(t *testing.T) {
	shortenInitializationPacing(t)
	t.Setenv(env.OpenshiftAPI.EnvVar(), "false")
	custom := bearerPolicyFixture("custom")
	defaults := bearerPolicyFixture("default")
	defaults.Version++
	client := fake.NewClientset(policyConfigMap(t, custom), defaultsPolicyConfigMap(t, defaults))
	policy := NewClientPolicy(client)
	t.Cleanup(policy.Stop)
	require.Error(t, policy.EnsureDefaults(t.Context()), "the initial attempt must fail on the invalid document")
	maps := client.CoreV1().ConfigMaps(pods.GetPodNamespace())
	require.NoError(t, maps.Delete(t.Context(), ClientPolicyDefaultsConfigMapName, metav1.DeleteOptions{}))
	require.NoError(t, maps.Delete(t.Context(), ClientPolicyConfigMapName, metav1.DeleteOptions{}))
	errc := make(chan error, 1)
	go func() { errc <- policy.EnsureDefaultsUntilReady(t.Context()) }()
	select {
	case err := <-errc:
		require.NoError(t, err, "a recovered API must not require a Sensor restart")
	case <-time.After(10 * time.Second):
		t.Fatal("the retries never recovered from the deleted documents")
	}
	require.Eventually(t, func() bool {
		snapshot := policy.policy.Load()
		return snapshot != nil && len(snapshot.document.Clients) == 0
	}, 5*time.Second, 10*time.Millisecond, "the recovered policy must not contain the deleted custom client")
}
