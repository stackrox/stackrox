package translation

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeremywohl/flatten"
	configv1 "github.com/openshift/api/config/v1"
	consolev1 "github.com/openshift/api/console/v1"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/images"
	"github.com/stackrox/rox/operator/internal/securedcluster/scanner"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/operator/internal/utils/testutils"
	testingUtils "github.com/stackrox/rox/operator/internal/values/testing"
	"github.com/stackrox/rox/operator/internal/values/translation"
	pkgKubernetes "github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"helm.sh/helm/v3/pkg/chartutil"
	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

type TranslationTestSuite struct {
	suite.Suite
}

func TestTranslation(t *testing.T) {
	suite.Run(t, new(TranslationTestSuite))
}

func (s *TranslationTestSuite) TestImageOverrides() {
	s.T().Setenv(images.ScannerV4DB.EnvVar(), "stackrox/scanner-v4-db:1.0.0")
	s.T().Setenv(images.ScannerV4.EnvVar(), "stackrox/scanner-v4:1.0.0")

	obj := platform.SecuredCluster{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "stackrox",
			Name:      "secured-cluster",
		},
	}
	u, err := toUnstructured(obj)
	s.Require().NoError(err)

	fc := newDefaultFakeClient(s.T())
	translator := New(fc, fc)

	vals, err := translator.Translate(context.Background(), u)
	s.Require().NoError(err)

	scannerV4DbImage, err := vals.PathValue("image.scannerV4DB.fullRef")
	s.Require().NoError(err)
	s.Equal("stackrox/scanner-v4-db:1.0.0", scannerV4DbImage)

	scannerV4Image, err := vals.PathValue("image.scannerV4.fullRef")
	s.Require().NoError(err)
	s.Equal("stackrox/scanner-v4:1.0.0", scannerV4Image)
}

func TestReadBaseValues(t *testing.T) {
	_, err := chartutil.ReadValues(baseValuesYAML)
	assert.NoError(t, err)
}

func TestTranslateShouldCreateConfigFingerprint(t *testing.T) {
	sc := platform.SecuredCluster{
		Spec: platform.SecuredClusterSpec{
			ClusterName: new("my-cluster"),
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "stackrox",
			Name:      "my-secured-cluster",
		},
	}

	u, err := toUnstructured(sc)
	require.NoError(t, err)

	fc := newDefaultFakeClient(t)
	translator := New(fc, fc)
	vals, err := translator.Translate(context.Background(), u)
	require.NoError(t, err)

	testingUtils.AssertPathValueMatches(t, vals, regexp.MustCompile("[0-9a-f]{32}"), "meta.configFingerprintOverride")
}

func (s *TranslationTestSuite) TestTranslate() {
	t := s.T()

	type args struct {
		client ctrlClient.Client
		sc     platform.SecuredCluster
	}

	scannerComponentPolicy := platform.LocalScannerComponentAutoSense
	scannerAutoScalingPolicy := platform.ScannerAutoScalingEnabled
	motoringEnabled := platform.ExposeEndpointEnabled
	scannerReplicas := int32(7)
	scannerMinReplicas := int32(6)
	scannerMaxReplicas := int32(8)

	// TODO(ROX-7647): Add sensor, collector and compliance tests
	tests := map[string]struct {
		args args
		want chartutil.Values
	}{
		"scannerV4 with explicit Default value is treated as not-specified": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4ComponentDefault.Pointer(),
						},
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "stackrox",
					},
					Defaults: platform.SecuredClusterSpec{
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4ComponentAutoSense.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"scannerV4": map[string]interface{}{
					"disable": false,
					"db": map[string]interface{}{
						"persistence": map[string]interface{}{
							"persistentVolumeClaim": map[string]interface{}{
								"createClaim": true,
							},
						},
					},
				},
				"sensor": map[string]interface{}{
					"centralProxy": map[string]interface{}{"enabled": false},
					"localImageScanning": map[string]string{
						"enabled": "true",
					},
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"defaults are being used for enabling Scanner V4": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "stackrox",
					},
					Defaults: platform.SecuredClusterSpec{
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4AutoSense.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"scannerV4": map[string]interface{}{
					"disable": false,
					"db": map[string]interface{}{
						"persistence": map[string]interface{}{
							"persistentVolumeClaim": map[string]interface{}{
								"createClaim": true,
							},
						},
					},
				},
				"sensor": map[string]interface{}{
					"centralProxy": map[string]interface{}{"enabled": false},
					"localImageScanning": map[string]string{
						"enabled": "true",
					},
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},

		"defaults are being used for disabling Scanner V4": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
					ObjectMeta: metav1.ObjectMeta{
						Namespace: "stackrox",
					},
					Defaults: platform.SecuredClusterSpec{
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4ComponentDisabled.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"scannerV4": map[string]interface{}{
					"disable": true,
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"minimal spec": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"namespace-prefix-global-resources annotation enabled": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:   "stackrox",
						Annotations: map[string]string{namespacePrefixGlobalResourcesAnnotation: "true"},
					},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
				},
			},
			want: chartutil.Values{
				"sensor":                         map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":                    "test-cluster",
				"ca":                             map[string]string{"cert": "ca central content"},
				"createSecrets":                  false,
				"namespacePrefixGlobalResources": true,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"local scanner autosense suppression": {
			args: args{
				client: newDefaultFakeClientWithCentral(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						Scanner: &platform.LocalScannerComponentSpec{
							ScannerComponent: platform.LocalScannerComponentDisabled.Pointer(),
						},
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4ComponentDisabled.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"scannerV4": map[string]interface{}{
					"disable": true,
				},
			},
		},
		"scannerV4.db.persistence.none for Scanner V4 db without default StorageClass": {
			args: args{
				// no default storage class in this fake client, so we expect to default to scannerV4.db.persistence.none
				client: newDefaultFakeClientWithoutStorageClass(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
					Defaults: platform.SecuredClusterSpec{
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4AutoSense.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"scannerV4": map[string]interface{}{
					"disable": false,
					"db": map[string]interface{}{
						"persistence": map[string]interface{}{
							"none": true,
						},
					},
				},
				"sensor": map[string]interface{}{
					"centralProxy": map[string]interface{}{"enabled": false},
					"localImageScanning": map[string]interface{}{
						"enabled": "true",
					},
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"local scanner autosense no suppression": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"complete spec": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "my-secured-cluster",
						Namespace: "stackrox",
					},
					Spec: platform.SecuredClusterSpec{
						ClusterName:     new("test-cluster"),
						CentralEndpoint: new("central.test:443"),
						Sensor: &platform.SensorComponentSpec{
							DeploymentSpec: platform.DeploymentSpec{
								Tolerations: []*v1.Toleration{
									{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
									{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
								},
								HostAliases: []v1.HostAlias{
									{
										IP:        "127.0.0.1",
										Hostnames: []string{"sensor.com"},
									},
								},
							},
						},
						AdmissionControl: &platform.AdmissionControlComponentSpec{
							Enforcement:   new(platform.PolicyEnforcementEnabled),
							Bypass:        platform.BypassBreakGlassAnnotation.Pointer(),
							FailurePolicy: new(platform.FailurePolicyFail),
							DeploymentSpec: platform.DeploymentSpec{
								Resources: &v1.ResourceRequirements{
									Limits: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("1502m"),
										v1.ResourceMemory: resource.MustParse("1002Mi"),
									},
									Requests: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("1501m"),
										v1.ResourceMemory: resource.MustParse("1001Mi"),
									},
								},
								NodeSelector: map[string]string{
									"admission-ctrl-node-selector1": "admission-ctrl-node-selector-val1",
									"admission-ctrl-node-selector2": "admission-ctrl-node-selector-val2",
								},
								Tolerations: []*v1.Toleration{
									{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
									{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
								},
								HostAliases: []v1.HostAlias{
									{
										IP:        "127.0.0.1",
										Hostnames: []string{"admission-control.com"},
									},
								},
							},
						},
						ClusterLabels: map[string]string{
							"my-label1": "value1",
							"my-label2": "value2",
						},
						ImagePullSecrets: []platform.LocalSecretReference{
							{Name: "image-pull-secrets-secret1"},
							{Name: "image-pull-secrets-secret2"},
						},
						TLS: &platform.TLSConfig{
							AdditionalCAs: []platform.AdditionalCA{
								{Name: "ca1-name", Content: "ca1-content"},
								{Name: "ca2-name", Content: "ca2-content"},
							},
						},
						AuditLogs: &platform.AuditLogsSpec{
							Collection: platform.AuditLogsCollectionEnabled.Pointer(),
						},
						PerNode: &platform.PerNodeSpec{
							Collector: &platform.CollectorContainerSpec{
								Collection: platform.CollectionCOREBPF.Pointer(),
							},
							TaintToleration: platform.TaintTolerate.Pointer(),
							Compliance: &platform.ContainerSpec{
								Resources: &v1.ResourceRequirements{
									Limits: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("1504m"),
										v1.ResourceMemory: resource.MustParse("1004Mi"),
									},
									Requests: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("1503m"),
										v1.ResourceMemory: resource.MustParse("1003Mi"),
									},
								},
							},
							HostAliases: []v1.HostAlias{
								{
									IP:        "127.0.0.1",
									Hostnames: []string{"collector.com"},
								},
							},
						},
						Monitoring: &platform.SecuredClusterMonitoring{
							OpenShiftMonitoring: &platform.SecuredClusterOpenShiftMonitoring{
								Enabled: new(true),
								Custom:  &platform.OpenShiftCustomMonitoring{Enabled: new(true)},
							},
						},
						Scanner: &platform.LocalScannerComponentSpec{
							ScannerComponent: &scannerComponentPolicy,
							Analyzer: &platform.ScannerAnalyzerComponent{
								Scaling: &platform.ScannerComponentScaling{
									AutoScaling: &scannerAutoScalingPolicy,
									Replicas:    &scannerReplicas,
									MinReplicas: &scannerMinReplicas,
									MaxReplicas: &scannerMaxReplicas,
								},
								DeploymentSpec: platform.DeploymentSpec{
									NodeSelector: map[string]string{
										"scanner-node-selector-label1": "scanner-node-selector-value1",
										"scanner-node-selector-label2": "scanner-node-selector-value2",
									},
									Tolerations: []*v1.Toleration{
										{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
										{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
									},
									Resources: &v1.ResourceRequirements{
										Limits: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("50"),
											v1.ResourceMemory: resource.MustParse("60"),
										},
										Requests: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("70"),
											v1.ResourceMemory: resource.MustParse("80"),
										},
									},
									HostAliases: []v1.HostAlias{
										{
											IP:        "127.0.0.1",
											Hostnames: []string{"scanner.com"},
										},
									},
								},
							},
							DB: &platform.DeploymentSpec{
								NodeSelector: map[string]string{
									"scanner-db-node-selector-label1": "scanner-db-node-selector-value1",
									"scanner-db-node-selector-label2": "scanner-db-node-selector-value2",
								},
								Tolerations: []*v1.Toleration{
									{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
									{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
								},
								Resources: &v1.ResourceRequirements{
									Limits: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("90"),
										v1.ResourceMemory: resource.MustParse("100"),
									},
									Requests: v1.ResourceList{
										v1.ResourceCPU:    resource.MustParse("110"),
										v1.ResourceMemory: resource.MustParse("120"),
									},
								},
								HostAliases: []v1.HostAlias{
									{
										IP:        "127.0.0.1",
										Hostnames: []string{"scanner-db.com"},
									},
								},
							},
						},
						ScannerV4: &platform.LocalScannerV4ComponentSpec{
							ScannerComponent: platform.LocalScannerV4ComponentAutoSense.Pointer(),
							Indexer: &platform.ScannerV4Component{
								Scaling: &platform.ScannerComponentScaling{
									AutoScaling: &scannerAutoScalingPolicy,
									Replicas:    &scannerReplicas,
									MinReplicas: &scannerMinReplicas,
									MaxReplicas: &scannerMaxReplicas,
								},
								DeploymentSpec: platform.DeploymentSpec{
									NodeSelector: map[string]string{
										"scanner-v4-indexer-node-selector-label1": "scanner-v4-indexer-node-selector-value1",
										"scanner-v4-indexer-node-selector-label2": "scanner-v4-indexer-node-selector-value2",
									},
									Tolerations: []*v1.Toleration{
										{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
										{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
									},
									Resources: &v1.ResourceRequirements{
										Limits: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("110"),
											v1.ResourceMemory: resource.MustParse("120"),
										},
										Requests: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("100"),
											v1.ResourceMemory: resource.MustParse("110"),
										},
									},
									HostAliases: []v1.HostAlias{
										{
											IP:        "127.0.0.1",
											Hostnames: []string{"scanner-v4-indexer.com"},
										},
									},
								},
							},
							DB: &platform.ScannerV4DB{
								Persistence: &platform.ScannerV4Persistence{
									PersistentVolumeClaim: &platform.ScannerV4PersistentVolumeClaim{
										ClaimName:        new("scanner-v4-db-pvc"),
										StorageClassName: new("test-sc1"),
									},
								},
								DeploymentSpec: platform.DeploymentSpec{
									NodeSelector: map[string]string{
										"scanner-v4-db-node-selector-label1": "scanner-v4-db-node-selector-value1",
										"scanner-v4-db-node-selector-label2": "scanner-v4-db-node-selector-value2",
									},
									Tolerations: []*v1.Toleration{
										{Key: "node.stackrox.io", Value: "false", Operator: v1.TolerationOpEqual},
										{Key: "node-role.kubernetes.io/infra", Value: "", Operator: v1.TolerationOpExists},
									},
									Resources: &v1.ResourceRequirements{
										Limits: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("110"),
											v1.ResourceMemory: resource.MustParse("120"),
										},
										Requests: v1.ResourceList{
											v1.ResourceCPU:    resource.MustParse("100"),
											v1.ResourceMemory: resource.MustParse("110"),
										},
									},
									HostAliases: []v1.HostAlias{
										{
											IP:        "127.0.0.1",
											Hostnames: []string{"scanner-v4-db.com"},
										},
									},
								},
							},
							Monitoring: &platform.Monitoring{
								ExposeEndpoint: &motoringEnabled,
							},
						},
						Customize: &platform.CustomizeSpec{
							Labels: map[string]string{
								"customize-label1": "customize-label1-value",
								"customize-label2": "customize-label2-value",
							},
							Annotations: map[string]string{
								"customize-annotation1": "customize-annotation1-value",
								"customize-annotation2": "customize-annotation2-value",
							},
							EnvVars: []v1.EnvVar{
								{
									Name:  "customize-env-var1",
									Value: "customize-env-var1-value",
								},
								{
									Name:  "customize-env-var2",
									Value: "customize-env-var2-value",
								},
							},
						},
						RegistryOverride: new("my.registry.override.com"),
					},
				},
			},
			want: chartutil.Values{
				"clusterName":     "test-cluster",
				"centralEndpoint": "central.test:443",
				"clusterLabels": map[string]interface{}{
					"my-label1": "value1",
					"my-label2": "value2",
				},
				"imagePullSecrets": map[string]interface{}{
					"useExisting": []string{
						"image-pull-secrets-secret1",
						"image-pull-secrets-secret2",
					},
				},
				"additionalCAs": map[string]interface{}{
					"ca1-name": "ca1-content",
					"ca2-name": "ca2-content",
				},
				"sensor": map[string]interface{}{
					"centralProxy": map[string]interface{}{"enabled": false},
					"tolerations": []map[string]interface{}{
						{
							"key":      "node.stackrox.io",
							"operator": "Equal",
							"value":    "false",
						}, {
							"key":      "node-role.kubernetes.io/infra",
							"operator": "Exists",
						},
					},
					"localImageScanning": map[string]string{
						"enabled": "true",
					},
					"hostAliases": []map[string]interface{}{
						{
							"ip":        "127.0.0.1",
							"hostnames": []string{"sensor.com"},
						},
					},
				},
				"admissionControl": map[string]interface{}{
					"dynamic": map[string]interface{}{
						"disableBypass": false,
					},
					"enforce":       true,
					"failurePolicy": "Fail",
					"nodeSelector": map[string]interface{}{
						"admission-ctrl-node-selector1": "admission-ctrl-node-selector-val1",
						"admission-ctrl-node-selector2": "admission-ctrl-node-selector-val2",
					},
					"resources": map[string]interface{}{
						"limits": map[string]interface{}{
							"cpu":    "1502m",
							"memory": "1002Mi",
						}, "requests": map[string]interface{}{
							"cpu":    "1501m",
							"memory": "1001Mi",
						},
					},
					"tolerations": []map[string]interface{}{
						{
							"key":      "node.stackrox.io",
							"operator": "Equal",
							"value":    "false",
						}, {
							"key":      "node-role.kubernetes.io/infra",
							"operator": "Exists",
						},
					},
					"hostAliases": []map[string]interface{}{
						{
							"ip":        "127.0.0.1",
							"hostnames": []string{"admission-control.com"},
						},
					},
				},
				"auditLogs": map[string]interface{}{
					"disableCollection": false,
				},
				"scannerV4": map[string]interface{}{
					"disable": false,
					"indexer": map[string]interface{}{
						"autoscaling": map[string]interface{}{
							"disable":     false,
							"minReplicas": int32(6),
							"maxReplicas": int32(8),
						},
						"replicas": int32(7),
						"resources": map[string]interface{}{
							"limits": map[string]interface{}{
								"cpu":    "110",
								"memory": "120",
							},
							"requests": map[string]interface{}{
								"cpu":    "100",
								"memory": "110",
							},
						},
						"nodeSelector": map[string]string{
							"scanner-v4-indexer-node-selector-label1": "scanner-v4-indexer-node-selector-value1",
							"scanner-v4-indexer-node-selector-label2": "scanner-v4-indexer-node-selector-value2",
						},
						"tolerations": []map[string]interface{}{
							{
								"key":      "node.stackrox.io",
								"operator": "Equal",
								"value":    "false",
							}, {
								"key":      "node-role.kubernetes.io/infra",
								"operator": "Exists",
							},
						},
						"hostAliases": []map[string]interface{}{
							{
								"ip":        "127.0.0.1",
								"hostnames": []string{"scanner-v4-indexer.com"},
							},
						},
					},
					"db": map[string]interface{}{
						"resources": map[string]interface{}{
							"limits": map[string]interface{}{
								"cpu":    "110",
								"memory": "120",
							},
							"requests": map[string]interface{}{
								"cpu":    "100",
								"memory": "110",
							},
						},
						"nodeSelector": map[string]string{
							"scanner-v4-db-node-selector-label1": "scanner-v4-db-node-selector-value1",
							"scanner-v4-db-node-selector-label2": "scanner-v4-db-node-selector-value2",
						},
						"tolerations": []map[string]interface{}{
							{
								"key":      "node.stackrox.io",
								"operator": "Equal",
								"value":    "false",
							}, {
								"key":      "node-role.kubernetes.io/infra",
								"operator": "Exists",
							},
						},
						"persistence": map[string]interface{}{
							"persistentVolumeClaim": map[string]interface{}{
								"claimName":    "scanner-v4-db-pvc",
								"createClaim":  true,
								"storageClass": "test-sc1",
							},
						},
						"hostAliases": []map[string]interface{}{
							{
								"ip":        "127.0.0.1",
								"hostnames": []string{"scanner-v4-db.com"},
							},
						},
					},
					"exposeMonitoring": true,
				},
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"customize": map[string]interface{}{
					"annotations": map[string]string{
						"customize-annotation1": "customize-annotation1-value",
						"customize-annotation2": "customize-annotation2-value",
					},
					"labels": map[string]string{
						"customize-label1": "customize-label1-value",
						"customize-label2": "customize-label2-value",
					},
					"envVars": map[string]interface{}{
						"customize-env-var1": map[string]interface{}{
							"value": "customize-env-var1-value",
						},
						"customize-env-var2": map[string]interface{}{
							"value": "customize-env-var2-value",
						},
					},
				},
				"collector": map[string]interface{}{
					"forceCollectionMethod":   true,
					"collectionMethod":        "CORE_BPF",
					"disableTaintTolerations": false,
					"complianceResources": map[string]interface{}{
						"limits": map[string]interface{}{
							"cpu":    "1504m",
							"memory": "1004Mi",
						}, "requests": map[string]interface{}{
							"cpu":    "1503m",
							"memory": "1003Mi",
						},
					},
					"hostAliases": []map[string]interface{}{
						{
							"ip":        "127.0.0.1",
							"hostnames": []string{"collector.com"},
						},
					},
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom": map[string]interface{}{
							"enabled": true,
						},
					},
				},
				"registryOverride": "my.registry.override.com",
			},
		},
		"translate EBPF to CORE_BPF": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						PerNode: &platform.PerNodeSpec{
							Collector: &platform.CollectorContainerSpec{
								Collection: platform.CollectionEBPF.Pointer(),
							},
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"collector": map[string]interface{}{
					"forceCollectionMethod": true,
					"collectionMethod":      "CORE_BPF",
				},
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		"process baseline auto-locking enabled": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						ProcessBaselines: &platform.ProcessBaselinesSpec{
							AutoLock: platform.ProcessBaselinesAutoLockModeEnabled.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"autoLockProcessBaselines": map[string]interface{}{
					"enabled": true,
				},
			},
		},
		"process baseline auto-locking disabled": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						ProcessBaselines: &platform.ProcessBaselinesSpec{
							AutoLock: platform.ProcessBaselinesAutoLockModeDisabled.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"autoLockProcessBaselines": map[string]interface{}{
					"enabled": false,
				},
			},
		},
		"runtime data control persistence enabled": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						ProcessIndicators: &platform.ProcessIndicatorsSpec{
							Persistence: platform.ProcessIndicatorConfigEnabled.Pointer(),
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"processIndicators": map[string]interface{}{
					"noPersistence": false,
				},
			},
		},
		// getVirtualMachinesValues(nil) omits the virtualMachines helm key.
		"virtual machines spec nil": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
			},
		},
		// Scraper knobs are forwarded; Helm virtualMachines.enabled is omitted
		// so it follows ROX_VIRTUAL_MACHINES.
		"virtual machines scraper defaults": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						VirtualMachines: &platform.VirtualMachinesSpec{
							Scraper: &platform.VirtualMachinesScraperSpec{
								Concurrency:       new(int32(20)),
								MaxResponseSizeKB: new(int32(16384)),
								PollInterval:      new("4h"),
							},
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"virtualMachines": map[string]interface{}{
					"scraper": map[string]interface{}{
						"concurrency":       int32(20),
						"maxResponseSizeKB": int32(16384),
						"pollInterval":      "4h",
					},
				},
			},
		},
		"virtual machines with scraper config": {
			args: args{
				client: newDefaultFakeClient(t),
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						ClusterName: new("test-cluster"),
						VirtualMachines: &platform.VirtualMachinesSpec{
							Scraper: &platform.VirtualMachinesScraperSpec{
								Concurrency:       new(int32(5)),
								MaxResponseSizeKB: new(int32(1024)),
								PollInterval:      new("1m"),
							},
						},
					},
				},
			},
			want: chartutil.Values{
				"sensor":        map[string]interface{}{"centralProxy": map[string]interface{}{"enabled": false}},
				"clusterName":   "test-cluster",
				"ca":            map[string]string{"cert": "ca central content"},
				"createSecrets": false,
				"monitoring": map[string]interface{}{
					"openshift": map[string]interface{}{
						"enabled": true,
						"custom":  map[string]interface{}{"enabled": false},
					},
				},
				"virtualMachines": map[string]interface{}{
					"scraper": map[string]interface{}{
						"concurrency":       int32(5),
						"maxResponseSizeKB": int32(1024),
						"pollInterval":      "1m",
					},
				},
			},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wantAsValues, err := translation.ToHelmValues(tt.want)
			require.NoError(t, err, "error in test specification: cannot translate `want` specification to Helm values")

			translator := New(tt.args.client, tt.args.client)
			got, err := translator.translate(context.Background(), tt.args.sc)
			require.NoError(t, err)

			// Remove config fingerprint as it changes as the test case changes
			_, err = got.PathValue("meta.configFingerprintOverride")
			require.NoError(t, err)
			delete(got["meta"].(map[string]interface{}), "configFingerprintOverride")
			if len(got["meta"].(map[string]interface{})) == 0 {
				delete(got, "meta")
			}

			assert.Equal(t, wantAsValues, got)
		})
	}
}

func TestTranslatePartialMatch(t *testing.T) {
	type args struct {
		sc platform.SecuredCluster
	}

	networkPoliciesEnabled := platform.NetworkPoliciesEnabled
	networkPoliciesDisabled := platform.NetworkPoliciesDisabled

	tests := map[string]struct {
		args args
		want chartutil.Values
	}{
		"Sensor Central proxy enabled without console or metrics": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						Sensor: &platform.SensorComponentSpec{CentralProxy: &platform.CentralProxySpec{Enabled: new(true)}},
					},
				},
			},
			want: chartutil.Values{
				"sensor.centralProxy.enabled": true,
			},
		},
		"Sensor Central proxy explicitly disabled": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						Sensor: &platform.SensorComponentSpec{CentralProxy: &platform.CentralProxySpec{Enabled: new(false)}},
					},
				},
			},
			want: chartutil.Values{
				"sensor.centralProxy.enabled": false,
			},
		},
		"unset Sensor Central proxy": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
				},
			},
			// The default fake client simulates a non-OpenShift cluster, so the
			// operator-side defaulting disables the proxy.
			want: chartutil.Values{
				"sensor.centralProxy.enabled": false,
			},
		},
		"unset network": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec:       platform.SecuredClusterSpec{},
				},
			},
			want: chartutil.Values{
				"network":                       nil,
				"network.enableNetworkPolicies": nil,
			},
		},
		"unset network policies": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						Network: &platform.GlobalNetworkSpec{},
					},
				},
			},
			want: chartutil.Values{
				"network":                       nil,
				"network.enableNetworkPolicies": nil,
			},
		},
		"disabled network policies": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						Network: &platform.GlobalNetworkSpec{
							Policies: &networkPoliciesDisabled,
						},
					},
				},
			},
			want: chartutil.Values{
				"network.enableNetworkPolicies": false,
			},
		},
		"enabled network policies": {
			args: args{
				sc: platform.SecuredCluster{
					ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
					Spec: platform.SecuredClusterSpec{
						Network: &platform.GlobalNetworkSpec{
							Policies: &networkPoliciesEnabled,
						},
					},
				},
			},
			want: chartutil.Values{
				"network.enableNetworkPolicies": true,
			},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wantAsValues, err := translation.ToHelmValues(tt.want)
			require.NoError(t, err, "error in test specification: cannot translate `want` specification to Helm values")

			client := newDefaultFakeClientWithCentral(t) // Provide default objects and central for detection
			translator := New(client, client)
			got, err := translator.translate(context.Background(), tt.args.sc)
			assert.NoError(t, err)

			wantFlattened, err := flatten.Flatten(wantAsValues, "", flatten.DotStyle)
			assert.NoError(t, err)

			for key, wantValue := range wantFlattened {
				gotValue, err := got.PathValue(key)
				if wantValue == nil {
					assert.Error(t, err) // The value should not exist
				} else {
					assert.NoError(t, err)
					assert.Equal(t, wantValue, gotValue)
				}
			}
		})
	}
}

func (s *TranslationTestSuite) TestGetCABundleFromConfigMap() {
	const testNamespace = "stackrox-sensor"

	tests := []struct {
		name           string
		configMap      *v1.ConfigMap
		expectedResult string
		expectedError  bool
	}{
		{
			name:           "ConfigMap does not exist should return empty string without error",
			configMap:      nil,
			expectedResult: "",
			expectedError:  false,
		},
		{
			name: "ConfigMap exists but missing ca-bundle.pem key should return error",
			configMap: createCaBundleConfigMap(testNamespace, map[string]string{
				"other-key": "some-value",
			}),
			expectedResult: "",
			expectedError:  true,
		},
		{
			name: "ConfigMap exists with empty ca-bundle.pem should return error",
			configMap: createCaBundleConfigMap(testNamespace, map[string]string{
				pkgKubernetes.TLSCABundleKey: "",
			}),
			expectedResult: "",
			expectedError:  true,
		},
		{
			name: "ConfigMap exists with valid CA bundle should return the bundle",
			configMap: createCaBundleConfigMap(testNamespace, map[string]string{
				pkgKubernetes.TLSCABundleKey: "test-data",
			}),
			expectedResult: "test-data",
			expectedError:  false,
		},
	}

	for _, tt := range tests {
		s.T().Run(tt.name, func(t *testing.T) {
			var objects []ctrlClient.Object
			if tt.configMap != nil {
				objects = append(objects, tt.configMap)
			}
			client := testutils.NewFakeClientBuilder(t, objects...).Build()
			translator := New(client, client)

			sc := platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: testNamespace,
				},
			}

			result, err := translator.getCABundleFromConfigMap(context.Background(), sc)

			if tt.expectedError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}

			assert.Equal(t, tt.expectedResult, result)
		})
	}
}

func (s *TranslationTestSuite) TestTranslateWithCABundle() {
	const testNamespace = "stackrox-sensor"

	createClientWithCustomConfigMap := func(t *testing.T, hasConfigMap bool, configMapData map[string]string) ctrlClient.Client {
		objects := append(defaultObjectsWithNamespace(testNamespace), defaultStorageClasses...)

		if hasConfigMap {
			cm := createCaBundleConfigMap(testNamespace, configMapData)
			objects = append(objects, cm)
		}

		return testutils.NewFakeClientBuilder(t, objects...).Build()
	}

	createClientWithConfigMap := func(t *testing.T, hasConfigMap bool, configMapData string) ctrlClient.Client {
		return createClientWithCustomConfigMap(t, hasConfigMap, map[string]string{pkgKubernetes.TLSCABundleKey: configMapData})
	}

	tests := []struct {
		name              string
		setupClient       func(t *testing.T) ctrlClient.Client
		expectedCAValue   string
		expectError       bool
		expectedErrorText string
	}{
		{
			name: "no ConfigMap should use default CA from secrets",
			setupClient: func(t *testing.T) ctrlClient.Client {
				return createClientWithConfigMap(t, false, "")
			},
			expectedCAValue: "ca central content",
			expectError:     false,
		},
		{
			name: "ConfigMap with CA bundle should use bundle instead of secret",
			setupClient: func(t *testing.T) ctrlClient.Client {
				return createClientWithConfigMap(t, true, "test-data")
			},
			expectedCAValue: "test-data",
			expectError:     false,
		},
		{
			name: "ConfigMap with empty CA bundle should fail translation",
			setupClient: func(t *testing.T) ctrlClient.Client {
				return createClientWithConfigMap(t, true, "")
			},
			expectedCAValue:   "",
			expectError:       true,
			expectedErrorText: "CA bundle is empty",
		},
		{
			name: "ConfigMap missing ca-bundle.pem key should fail translation",
			setupClient: func(t *testing.T) ctrlClient.Client {
				return createClientWithCustomConfigMap(t, true, map[string]string{
					"other-key": "some-value",
				})
			},
			expectedCAValue:   "",
			expectError:       true,
			expectedErrorText: "key \"ca-bundle.pem\" not found",
		},
	}

	for _, tt := range tests {
		s.T().Run(tt.name, func(t *testing.T) {
			client := tt.setupClient(t)
			translator := New(client, client)

			sc := platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace},
				Spec: platform.SecuredClusterSpec{
					ClusterName: new("test-cluster"),
				},
			}

			result, err := translator.translate(context.Background(), sc)

			if tt.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErrorText)
			} else {
				require.NoError(t, err)
				caValue, err := result.PathValue("ca.cert")
				require.NoError(t, err)
				assert.Equal(t, tt.expectedCAValue, caValue)
			}
		})
	}
}

func toUnstructured(sc platform.SecuredCluster) (*unstructured.Unstructured, error) {
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&sc)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: obj}, nil
}

var defaultObjects = []ctrlClient.Object{
	createSecret(sensorTLSSecretName, "stackrox"),
	createSecret(collectorTLSSecretName, "stackrox"),
	createSecret(admissionControlTLSSecretName, "stackrox"),
	testutils.ValidClusterVersion,
}

func defaultObjectsWithNamespace(namespace string) []ctrlClient.Object {
	return []ctrlClient.Object{
		createSecret(sensorTLSSecretName, namespace),
		createSecret(collectorTLSSecretName, namespace),
		createSecret(admissionControlTLSSecretName, namespace),
	}
}

var defaultStorageClasses = []ctrlClient.Object{
	&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
		Name: "test-sc1",
	}},
	&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
		Name: "test-sc2",
		Annotations: map[string]string{
			utils.DefaultStorageClassAnnotationKey: "true",
		},
	}},
}

func newDefaultFakeClient(t *testing.T) ctrlClient.Client {
	objects := append(defaultObjects, defaultStorageClasses...)
	return testutils.NewFakeClientBuilder(t, objects...).Build()
}

func newDefaultFakeClientWithCentral(t *testing.T) ctrlClient.Client {
	objects := append(defaultObjects, defaultStorageClasses...)
	objects = append(objects, &platform.Central{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "a-central",
			Namespace: "stackrox",
		},
	})
	return testutils.NewFakeClientBuilder(t, objects...).Build()
}

func newDefaultFakeClientWithoutStorageClass(t *testing.T) ctrlClient.Client {
	return testutils.NewFakeClientBuilder(t, defaultObjects...).Build()
}

func createSecret(name, namespace string) *v1.Secret {
	serviceName := strings.TrimSuffix(name, "-tls")

	return &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Data: map[string][]byte{
			"ca.pem":                                []byte(`ca central content`),
			fmt.Sprintf("%s-key.pem", serviceName):  []byte(`key content`),
			fmt.Sprintf("%s-cert.pem", serviceName): []byte(`cert content`),
		},
	}
}

func createCaBundleConfigMap(namespace string, data map[string]string) *v1.ConfigMap {
	return &v1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      pkgKubernetes.TLSCABundleConfigMapName,
			Namespace: namespace,
		},
		Data: data,
	}
}

func TestDeploymentDefaults(t *testing.T) {
	componentPaths := []testingUtils.ComponentPath{
		{Name: "sensor", NodeSelectorPath: "sensor.nodeSelector", TolerationsPath: "sensor.tolerations"},
		{Name: "admissionControl", NodeSelectorPath: "admissionControl.nodeSelector", TolerationsPath: "admissionControl.tolerations"},
		{Name: "scannerV4-indexer", NodeSelectorPath: "scannerV4.indexer.nodeSelector", TolerationsPath: "scannerV4.indexer.tolerations"},
		{Name: "scannerV4-db", NodeSelectorPath: "scannerV4.db.nodeSelector", TolerationsPath: "scannerV4.db.tolerations"},
	}

	tests := map[string]struct {
		securedCluster platform.SecuredCluster
		expectations   testingUtils.SchedulingExpectations
	}{
		"pinToNodes InfraRole": {
			securedCluster: platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
				Spec: platform.SecuredClusterSpec{
					ClusterName: new("test-cluster"),
					ScannerV4: &platform.LocalScannerV4ComponentSpec{
						ScannerComponent: new(platform.LocalScannerV4ComponentAutoSense),
					},
					Customize: &platform.CustomizeSpec{
						DeploymentDefaults: &platform.DeploymentDefaultsSpec{
							PinToNodes: new(platform.PinToNodesInfraRole),
						},
					},
				},
			},
			expectations: testingUtils.NewSchedulingExpectations(componentPaths, testingUtils.InfraScheduling),
		},
		"explicit nodeSelector and tolerations": {
			securedCluster: platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
				Spec: platform.SecuredClusterSpec{
					ClusterName: new("test-cluster"),
					ScannerV4: &platform.LocalScannerV4ComponentSpec{
						ScannerComponent: new(platform.LocalScannerV4ComponentAutoSense),
					},
					Customize: &platform.CustomizeSpec{
						DeploymentDefaults: &platform.DeploymentDefaultsSpec{
							NodeSelector: map[string]string{"global-label": "global-value"},
							Tolerations: []*v1.Toleration{
								{Key: "global-taint", Operator: v1.TolerationOpExists},
							},
						},
					},
				},
			},
			expectations: testingUtils.NewSchedulingExpectations(componentPaths, testingUtils.GlobalScheduling),
		},
		"component-specific overrides global": {
			securedCluster: platform.SecuredCluster{
				ObjectMeta: metav1.ObjectMeta{Namespace: "stackrox"},
				Spec: platform.SecuredClusterSpec{
					ClusterName: new("test-cluster"),
					ScannerV4: &platform.LocalScannerV4ComponentSpec{
						ScannerComponent: new(platform.LocalScannerV4ComponentAutoSense),
					},
					Sensor: &platform.SensorComponentSpec{
						DeploymentSpec: platform.DeploymentSpec{
							NodeSelector: map[string]string{"sensor-label": "sensor-value"},
							Tolerations: []*v1.Toleration{
								{Key: "sensor-taint", Effect: v1.TaintEffectNoExecute},
							},
						},
					},
					Customize: &platform.CustomizeSpec{
						DeploymentDefaults: &platform.DeploymentDefaultsSpec{
							NodeSelector: map[string]string{"global-label": "global-value"},
							Tolerations: []*v1.Toleration{
								{Key: "global-taint", Operator: v1.TolerationOpExists},
							},
						},
					},
				},
			},
			expectations: testingUtils.NewSchedulingExpectations(componentPaths, testingUtils.GlobalScheduling).
				WithOverride("sensor", testingUtils.SchedulingExpectation{
					NodeSelector: map[string]any{"sensor-label": "sensor-value"},
					Tolerations:  []any{map[string]any{"effect": "NoExecute", "key": "sensor-taint"}},
				}),
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			client := newDefaultFakeClient(t)
			translator := New(client, client)
			values, err := translator.translate(t.Context(), tt.securedCluster)
			require.NoError(t, err)

			flatValues, err := flatten.Flatten(values, "", flatten.DotStyle)
			require.NoError(t, err)

			for _, path := range componentPaths {
				t.Run(path.Name, func(t *testing.T) {
					exp := tt.expectations[path.Name]
					flatExpected, err := flatten.Flatten(map[string]any{
						path.NodeSelectorPath: exp.NodeSelector,
						path.TolerationsPath:  exp.Tolerations,
					}, "", flatten.DotStyle)
					require.NoError(t, err)

					for k, v := range flatExpected {
						assert.Equal(t, v, flatValues[k], "mismatch at %s", k)
					}
				})
			}

			// Collector is a DaemonSet and does not inherit deployment scheduling defaults
			assert.Nil(t, flatValues["collector.nodeSelector"], "collector should not have nodeSelector from deployment defaults")
			assert.Nil(t, flatValues["collector.tolerations"], "collector should not have tolerations from deployment defaults")
		})
	}
}

// countingReader counts List calls of the given list type before delegating
// to the wrapped reader.
type countingReader struct {
	ctrlClient.Reader
	listType reflect.Type
	calls    atomic.Uint32
}

func (r *countingReader) List(ctx context.Context, list ctrlClient.ObjectList, opts ...ctrlClient.ListOption) error {
	if reflect.TypeOf(list) == r.listType {
		r.calls.Add(1)
	}
	return r.Reader.List(ctx, list, opts...)
}

func TestCentralProxyDefault(t *testing.T) {
	openShiftClient := func(listErr error) ctrlClient.Client {
		return testutils.NewFakeClientBuilderWithClusterListError(t, listErr,
			&meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "console.openshift.io", Kind: "ConsolePlugin"}}).
			Build()
	}

	getEnabled := func(t *testing.T, translator Translator, sensor *platform.SensorComponentSpec) (any, error) {
		v := translator.getSensorValues(context.Background(), sensor, scanner.AutoSenseResult{}, translation.SchedulingConstraints{})
		vals, err := v.Build()
		if err != nil {
			return nil, err
		}
		return vals.PathValue("centralProxy.enabled")
	}

	t.Run("enabled on OpenShift when unset", func(t *testing.T) {
		client := openShiftClient(nil)
		enabled, err := getEnabled(t, New(client, client), &platform.SensorComponentSpec{})
		require.NoError(t, err)
		assert.Equal(t, true, enabled)
	})

	t.Run("disabled off OpenShift when unset", func(t *testing.T) {
		client := openShiftClient(&meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "config.openshift.io", Kind: "APIServer"}})
		enabled, err := getEnabled(t, New(client, client), &platform.SensorComponentSpec{})
		require.NoError(t, err)
		assert.Equal(t, false, enabled)
	})

	t.Run("explicit setting overrides the OpenShift default", func(t *testing.T) {
		client := openShiftClient(nil)
		enabled, err := getEnabled(t, New(client, client),
			&platform.SensorComponentSpec{CentralProxy: &platform.CentralProxySpec{Enabled: new(false)}})
		require.NoError(t, err)
		assert.Equal(t, false, enabled)
	})

	t.Run("detection failure fails the translation", func(t *testing.T) {
		client := openShiftClient(errors.New("RBAC error"))
		_, err := getEnabled(t, New(client, client), &platform.SensorComponentSpec{})
		require.Error(t, err, "a failed OpenShift probe must not silently disable the proxy")
	})

	t.Run("OpenShift is detected once and cached", func(t *testing.T) {
		client := openShiftClient(nil)
		counter := &countingReader{Reader: client, listType: reflect.TypeFor[*configv1.APIServerList]()}
		translator := New(client, counter)

		for range 2 {
			enabled, err := getEnabled(t, translator, &platform.SensorComponentSpec{})
			require.NoError(t, err)
			assert.Equal(t, true, enabled)
		}
		assert.Equal(t, uint32(1), counter.calls.Load(), "the OpenShift probe must run only once")
	})
}

func TestConsolePluginValues(t *testing.T) {
	t.Run("enabled when API available", func(t *testing.T) {
		client := testutils.NewFakeClientBuilderWithConsolePluginListError(t, nil).Build()
		translator := New(client, client)

		v := translator.getConsolePluginValues(context.Background())
		vals, err := v.Build()
		require.NoError(t, err)

		enabled, err := vals.PathValue("enabled")
		require.NoError(t, err)
		assert.Equal(t, true, enabled)
	})

	t.Run("disabled when API not available", func(t *testing.T) {
		noMatchErr := &meta.NoKindMatchError{
			GroupKind: schema.GroupKind{Group: "console.openshift.io", Kind: "ConsolePlugin"},
		}
		client := testutils.NewFakeClientBuilderWithConsolePluginListError(t, noMatchErr).Build()
		translator := New(client, client)

		v := translator.getConsolePluginValues(context.Background())
		vals, err := v.Build()
		require.NoError(t, err)

		_, err = vals.PathValue("enabled")
		assert.Error(t, err, "enabled should not be set when API is not available")
	})

	t.Run("error when API check fails", func(t *testing.T) {
		client := testutils.NewFakeClientBuilderWithConsolePluginListError(t, errors.New("RBAC error")).Build()
		translator := New(client, client)

		v := translator.getConsolePluginValues(context.Background())
		_, err := v.Build()
		assert.Error(t, err, "should return error when API check fails")
	})

	t.Run("API availability is detected once and cached", func(t *testing.T) {
		client := testutils.NewFakeClientBuilderWithConsolePluginListError(t, nil).Build()
		counter := &countingReader{Reader: client, listType: reflect.TypeFor[*consolev1.ConsolePluginList]()}
		translator := New(client, counter)

		for range 2 {
			vals, err := translator.getConsolePluginValues(context.Background()).Build()
			require.NoError(t, err)
			enabled, err := vals.PathValue("enabled")
			require.NoError(t, err)
			assert.Equal(t, true, enabled)
		}
		assert.Equal(t, uint32(1), counter.calls.Load(), "the ConsolePlugin probe must run only once")
	})
}
