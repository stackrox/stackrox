package renderer

import (
	"strconv"
	"testing"

	"github.com/stackrox/rox/image/sensor"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/helm/charts"
	helmUtil "github.com/stackrox/rox/pkg/helm/util"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/version/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
)

var certs = &sensor.Certs{
	Files: map[string][]byte{
		"secrets/ca.pem":                     []byte("abc"),
		"secrets/sensor-cert.pem":            []byte("def"),
		"secrets/sensor-key.pem":             []byte("ghi"),
		"secrets/collector-cert.pem":         []byte("jkl"),
		"secrets/collector-key.pem":          []byte("mno"),
		"secrets/admission-control-cert.pem": []byte("pqr"),
		"secrets/admission-control-key.pem":  []byte("stu"),
	},
}

func getDefaultMetaValues(t *testing.T) *charts.MetaValues {
	return &charts.MetaValues{
		MainRegistry: "stackrox.io",
		ImageRemote:  "main",
		ImageTag:     "3.0.41.x-92-g9e8a347ffe",

		PublicEndpoint: "central.stackrox:443",

		ClusterName: "remote",

		AdvertisedEndpoint: "sensor.stackrox:443",

		CollectorRegistry:    "collector.stackrox.io",
		CollectorImageRemote: "collector",
		CollectorImageTag:    "3.0.11",

		FactRegistry:    "fact.stackrox.io",
		FactImageRemote: "fact",
		FactImageTag:    "0.1.0",

		ScannerV4ImageTag: "4.4.0.x-92-g9e8a347ffe",

		CollectionMethod: "CORE_BPF",

		ClusterType: "KUBERNETES_CLUSTER",

		TolerationsEnabled: false,

		AdmissionController:              false,
		AdmissionControlListenOnUpdates:  false,
		AdmissionControlListenOnEvents:   true,
		DisableBypass:                    false,
		TimeoutSeconds:                   3,
		ScanInline:                       true,
		AdmissionControllerEnabled:       false,
		AdmissionControlEnforceOnUpdates: false,

		EnvVars:      nil,
		FeatureFlags: make(map[string]interface{}),

		Versions: testutils.GetExampleVersion(t),

		ChartRepo: defaults.ChartRepo{URL: "https://mock.stackrox.io/mock-charts", IconURL: "https://mock.icon/ic.png"},

		KubectlOutput: true,
	}
}
func TestRenderSensorHelm(t *testing.T) {
	// Verify at runtime that this won't panic
	envVars := make(map[string]string)
	for _, feature := range features.Flags {
		envVars[feature.EnvVar()] = strconv.FormatBool(feature.Enabled())
	}

	cases := map[string]struct {
		admissionController                       bool
		expectedAdmissionControllerRendered       bool
		expectedAdmissionControllerSecretRendered bool
	}{
		"withAdmissionControllerListenOnCreates": {
			admissionController:                       true,
			expectedAdmissionControllerRendered:       true,
			expectedAdmissionControllerSecretRendered: true,
		},
		"withoutAdmissionControllerListenOnCreates": {
			admissionController:                       false,
			expectedAdmissionControllerRendered:       true,
			expectedAdmissionControllerSecretRendered: true,
		},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fields := getDefaultMetaValues(t)
			fields.AdmissionController = c.admissionController
			fields.AdmissionControllerEnabled = c.admissionController
			fields.AdmissionControlEnforceOnUpdates = c.admissionController
			fields.EnvVars = envVars
			opts := helmUtil.Options{
				ReleaseOptions: chartutil.ReleaseOptions{
					Name:      "stackrox-secured-cluster-services",
					Namespace: "stackrox",
					IsInstall: true,
				},
			}

			files, err := RenderSensor(fields, certs, opts)
			require.NoError(t, err)

			admissionControllerRendered := false
			admissionControllerSecretRendered := false

			for _, file := range files {
				if file.Name == "admission-controller.yaml" {
					admissionControllerRendered = true
				}
				if file.Name == "admission-controller-secret.yaml" {
					admissionControllerSecretRendered = true
				}
			}

			assert.Equal(t, c.expectedAdmissionControllerRendered, admissionControllerRendered, "incorrect bundle rendered")
			assert.Equal(t, c.expectedAdmissionControllerSecretRendered, admissionControllerSecretRendered, "incorrect bundle rendered")
		})
	}
}
