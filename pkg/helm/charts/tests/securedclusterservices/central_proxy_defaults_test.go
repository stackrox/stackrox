package securedclusterservices

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackrox/rox/image"
	"github.com/stackrox/rox/pkg/centralproxy"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	metaUtil "github.com/stackrox/rox/pkg/helm/charts/testutils"
	helmUtil "github.com/stackrox/rox/pkg/helm/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestCentralProxyDefaults(t *testing.T) {
	expected, err := json.Marshal(map[string]any{
		"version": 1,
		"clients": []any{
			map[string]any{
				"authType": "kubernetesBearer",
				"subject":  "*",
				"access": []any{
					map[string]any{
						"permissionSetName": accesscontrol.ConsoleProxy,
						"httpRequestScopes": centralproxy.ConsoleDataHTTPScopes,
						"k8sRequirements": []map[string]any{
							{"resource": "pods", "group": "", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "replicationcontrollers", "group": "", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "daemonsets", "group": "apps", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "deployments", "group": "apps", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "replicasets", "group": "apps", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "statefulsets", "group": "apps", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "cronjobs", "group": "batch", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "jobs", "group": "batch", "verbs": []string{"get", "list"}, "scope": "namespace"},
							{"resource": "deploymentconfigs", "group": "apps.openshift.io", "verbs": []string{"get", "list"}, "scope": "namespace"},
						},
					},
					map[string]any{
						"httpRequestScopes": centralproxy.ConsoleAuthOnlyHTTPScopes,
					},
				},
			},
		},
	})
	require.NoError(t, err)

	tpl, err := image.GetDefaultImage().GetSecuredClusterServicesChartTemplate()
	require.NoError(t, err)

	for method, operator := range map[string]bool{"helm": false, "operator": true} {
		t.Run(method, func(t *testing.T) {
			for name, tc := range map[string]struct {
				values          string
				featureDisabled bool
				wantDefaults    bool
			}{
				// The operator translation owns the enablement default since the
				// chart carries none; an unset chart value renders no defaults.
				"OpenShift 4 with unset proxy": {},
				"OpenShift 4 with explicit proxy": {
					values:       "sensor:\n  centralProxy:\n    enabled: true",
					wantDefaults: true,
				},
				"console disabled": {
					values: "consolePlugin:\n  enabled: false",
				},
				"console unspecified": {
					values: "consolePlugin:\n  enabled: null",
				},
				"proxy disabled": {
					values: "sensor:\n  centralProxy:\n    enabled: false",
				},
				"Kubernetes with explicit proxy": {
					values: "env:\n  openshift: 0\nsensor:\n  centralProxy:\n    enabled: true",
				},
				"feature disabled": {
					values:          "sensor:\n  centralProxy:\n    enabled: true",
					featureDisabled: true,
				},
			} {
				t.Run(name, func(t *testing.T) {
					meta := metaUtil.MakeMetaValuesForTest(t)
					meta.Operator = operator
					meta.FeatureFlags["ROX_OCP_CONSOLE_INTEGRATION"] = !tc.featureDisabled
					ch, err := tpl.InstantiateAndLoad(meta)
					require.NoError(t, err)

					values, err := chartutil.ReadValues([]byte(`
clusterName: testcluster
imagePullSecrets:
  allowNone: true
createSecrets: false
ca:
  cert: DUMMY CA CERTIFICATE
env:
  openshift: 4
consolePlugin:
  enabled: true
monitoring:
  openshift:
    enabled: false
`))
					require.NoError(t, err)
					overrides, err := chartutil.ReadValues([]byte(tc.values))
					require.NoError(t, err)
					values = chartutil.CoalesceTables(overrides, values)
					rendered, err := helmUtil.Render(ch, values, installOpts)
					require.NoError(t, err)

					manifest := strings.TrimSpace(rendered["stackrox-secured-cluster-services/templates/sensor-central-proxy-defaults.yaml"])
					if !tc.wantDefaults {
						assert.Empty(t, manifest)
						return
					}
					require.NotEmpty(t, manifest)
					var configMap corev1.ConfigMap
					require.NoError(t, yaml.Unmarshal([]byte(manifest), &configMap))
					assert.Equal(t, "v1", configMap.APIVersion)
					assert.Equal(t, "ConfigMap", configMap.Kind)
					assert.Equal(t, "sensor-central-proxy-defaults", configMap.Name)
					assert.Equal(t, installOpts.ReleaseOptions.Namespace, configMap.Namespace)
					require.Len(t, configMap.Data, 1)
					assert.JSONEq(t, string(expected), configMap.Data["clients.json"])
				})
			}
		})
	}
}
