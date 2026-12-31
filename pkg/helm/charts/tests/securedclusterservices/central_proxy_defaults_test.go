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

// kubernetes132RenderOpts renders with Kubernetes 1.32, the oldest version the
// console plugin is deployed on. The proxy defaults follow the plugin's
// enablement conditions, while Helm's default capabilities are v1.20.
func kubernetes132RenderOpts() helmUtil.Options {
	opts := installOpts
	opts.KubeVersion = "1.32"
	return opts
}

// TestCentralProxyDefaults guards the clients.json the chart renders against
// the permission-set and route constants the Sensor proxy itself uses, so that
// the two cannot drift apart. The chart is rendered as the operator embeds it,
// the only supported installation method; the gating matrix (when the
// ConfigMap is and is not deployed) lives in testdata/helmtest-operator.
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

	meta := metaUtil.MakeMetaValuesForTest(t)
	meta.Operator = true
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
sensor:
  centralProxy:
    enabled: true
monitoring:
  openshift:
    enabled: false
`))
	require.NoError(t, err)

	rendered, err := helmUtil.Render(ch, values, kubernetes132RenderOpts())
	require.NoError(t, err)

	manifest := strings.TrimSpace(rendered["stackrox-secured-cluster-services/templates/sensor-central-proxy-defaults.yaml"])
	require.NotEmpty(t, manifest)
	var configMap corev1.ConfigMap
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &configMap))
	require.Len(t, configMap.Data, 1)
	assert.JSONEq(t, string(expected), configMap.Data["clients.json"])
}
