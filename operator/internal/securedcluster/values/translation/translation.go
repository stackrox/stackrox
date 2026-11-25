package translation

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"

	// Required for the usage of go:embed below.
	_ "embed"

	"github.com/hashicorp/go-multierror"
	configv1 "github.com/openshift/api/config/v1"
	consolev1 "github.com/openshift/api/console/v1"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/generated/storage"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/securedcluster"
	"github.com/stackrox/rox/operator/internal/securedcluster/scanner"
	"github.com/stackrox/rox/operator/internal/values/translation"
	"github.com/stackrox/rox/pkg/crs"
	"github.com/stackrox/rox/pkg/eventual"
	"github.com/stackrox/rox/pkg/features"
	helmUtil "github.com/stackrox/rox/pkg/helm/util"
	pkgKubernetes "github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/utils"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	clusterRegistrationSecretName = "cluster-registration-secret"
	sensorTLSSecretName           = "sensor-tls"
	admissionControlTLSSecretName = "admission-control-tls"
	collectorTLSSecretName        = "collector-tls"

	legacyCollectionKernelModule = "KernelModule"
	legacyCollectionEBPF         = "EBPF"

	// namespacePrefixGlobalResourcesAnnotation is an undocumented, test-only annotation.
	// When set to "true" it enables namespace-prefixing of global (cluster-scoped)
	// resource names in the secured-cluster chart (see srox.optionalGlobalResourceName),
	// so that multiple secured clusters can be deployed into different namespaces of the
	// same cluster without cluster-scoped resource name clashes. It defaults to off, so
	// production keeps stable, static names. Deliberately kept out of the CRD schema.
	namespacePrefixGlobalResourcesAnnotation = "platform.stackrox.io/namespace-prefix-global-resources"
)

var (
	//go:embed base-values.yaml
	baseValuesYAML []byte
)

// New creates a translator.
// direct should be an uncached Reader to allow directly
// reading resources that don't match the caching configuration.
func New(client ctrlClient.Client, direct ctrlClient.Reader) Translator {
	return Translator{
		client:                    client,
		direct:                    direct,
		openShift:                 eventual.New[bool](),
		consolePluginAPIAvailable: eventual.New[bool](),
	}
}

// Translator translates and enriches helm values
type Translator struct {
	client ctrlClient.Client
	direct ctrlClient.Reader

	// Cluster facts probed via the direct reader during translation. Neither
	// fact changes while the operator runs, and every probe costs an uncached
	// API round trip, so each is memoized after its first successful probe.
	openShift                 eventual.Value[bool]
	consolePluginAPIAvailable eventual.Value[bool]
}

// Translate translates and enriches helm values
func (t Translator) Translate(ctx context.Context, u *unstructured.Unstructured) (chartutil.Values, error) {
	baseValues, err := chartutil.ReadValues(baseValuesYAML)
	utils.CrashOnError(err) // ensured through unit test that this doesn't happen.

	sc := platform.SecuredCluster{}
	err = runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &sc)
	if err != nil {
		return nil, err
	}
	// For translation purposes, enrich SecuredCluster with defaults, which are not implicitly marshalled/unmarshaled.
	if err := platform.AddUnstructuredDefaultsToSecuredCluster(&sc, u); err != nil {
		return nil, err
	}

	// At this point we don't need the Defaults in the unstructured object anymore and simply get rid of it to prevent
	// Kube API warnings of the form:
	//
	//   KubeAPIWarningLogger    unknown field "defaults"
	delete(u.Object, "defaults")

	scCopy := sc.DeepCopy()
	valsFromCR, err := t.translate(ctx, *scCopy)
	if err != nil {
		return nil, err
	}

	imageOverrideVals, err := imageOverrides.ToValues()
	if err != nil {
		return nil, errors.Wrap(err, "computing image override values")
	}

	return helmUtil.CoalesceTables(baseValues, imageOverrideVals, valsFromCR), nil
}

// translate translates a SecuredCluster CR into helm values.
func (t Translator) translate(ctx context.Context, sc platform.SecuredCluster) (chartutil.Values, error) {
	if err := platform.MergeSecuredClusterDefaultsIntoSpec(&sc); err != nil {
		return nil, err
	}
	v := translation.NewValuesBuilder()

	if sc.Spec.ClusterName != nil {
		v.SetStringValue("clusterName", *sc.Spec.ClusterName)
	}
	v.SetStringMap("clusterLabels", sc.Spec.ClusterLabels)

	if annotationValue, ok := sc.GetAnnotations()[namespacePrefixGlobalResourcesAnnotation]; ok {
		namespacePrefix, err := strconv.ParseBool(annotationValue)
		if err != nil {
			return nil, fmt.Errorf("invalid annotation value %q for annotation %s",
				annotationValue, namespacePrefixGlobalResourcesAnnotation)
		}
		if namespacePrefix {
			v.SetBoolValue("namespacePrefixGlobalResources", true)
		}
	}

	if sc.Spec.CentralEndpoint != nil && *sc.Spec.CentralEndpoint != "" {
		v.SetStringValue("centralEndpoint", *sc.Spec.CentralEndpoint)
	}

	v.AddAllFrom(t.getTLSValues(ctx, sc))

	v.AddAllFrom(translation.GetImagePullSecrets(sc.Spec.ImagePullSecrets))

	customize := translation.NewValuesBuilder()
	deploymentDefaults, err := translation.GetDeploymentDefaults(sc.Spec.Customize)
	if err != nil {
		return nil, err
	}

	scannerV4AutoSenseConfig, err := scanner.AutoSenseLocalScannerV4Config(ctx, t.client, sc)
	if err != nil {
		return nil, err
	}

	v.AddChild("sensor", t.getSensorValues(ctx, sc.Spec.Sensor, scannerV4AutoSenseConfig, deploymentDefaults))
	v.AddChild("admissionControl", t.getAdmissionControlValues(sc.Spec.AdmissionControl, deploymentDefaults))

	if sc.Spec.AuditLogs != nil {
		v.AddChild("auditLogs", t.getAuditLogsValues(sc.Spec.AuditLogs))
	}

	if sc.Spec.PerNode != nil {
		v.AddChild("collector", t.getCollectorValues(sc.Spec.PerNode))
	}

	v.AddChild("scannerV4", t.getLocalScannerV4ComponentValues(ctx, sc, scannerV4AutoSenseConfig, deploymentDefaults))

	customize.AddAllFrom(translation.GetCustomize(sc.Spec.Customize))

	v.AddChild("customize", &customize)
	v.AddChild("meta", getMetaValues(sc))

	v.AddChild("monitoring", getMonitoringValues(sc.Spec.Monitoring))

	if sc.Spec.RegistryOverride != nil && *sc.Spec.RegistryOverride != "" {
		v.SetStringValue("registryOverride", *sc.Spec.RegistryOverride)
	}

	if sc.Spec.Network != nil {
		v.AddChild("network", translation.GetGlobalNetwork(sc.Spec.Network))
	}

	v.AddChild("autoLockProcessBaselines", getProcessBaselinesValues(sc.Spec.ProcessBaselines))

	v.AddChild("consolePlugin", t.getConsolePluginValues(ctx))

	v.AddChild("processIndicators", getProcessIndicatorsValues(sc.Spec.ProcessIndicators))

	v.AddChild("virtualMachines", getVirtualMachinesValues(sc.Spec.VirtualMachines))

	return v.Build()
}

func getMonitoringValues(m *platform.SecuredClusterMonitoring) *translation.ValuesBuilder {
	openshift := translation.NewValuesBuilder()
	enabled := true
	if m != nil && m.OpenShiftMonitoring != nil {
		if m.OpenShiftMonitoring.Enabled != nil {
			enabled = *m.OpenShiftMonitoring.Enabled
		}
		custom := m.OpenShiftMonitoring.Custom
		if custom != nil && custom.Enabled != nil && *custom.Enabled {
			openshift.SetPathValue("custom.enabled", true)
		}
	}
	openshift.SetBoolValue("enabled", enabled)
	monitoring := translation.NewValuesBuilder()
	monitoring.AddChild("openshift", &openshift)
	return &monitoring
}

// getTLSValues reads TLS configuration and looks up CA certificate from secrets.
func (t Translator) getTLSValues(ctx context.Context, sc platform.SecuredCluster) *translation.ValuesBuilder {
	v := translation.NewValuesBuilder()
	crs, err := t.checkRequiredTLSSecrets(ctx, sc)
	if err != nil {
		return v.SetError(err)
	}

	v.SetBoolValue("createSecrets", false)
	v.AddAllFrom(translation.GetTLSConfigValues(sc.Spec.TLS))

	var centralCA string
	if crs != nil {
		centralCA = crs.CAs[0]
	} else {
		sensorSecret := &corev1.Secret{}
		key := ctrlClient.ObjectKey{Namespace: sc.Namespace, Name: sensorTLSSecretName}
		if err := t.direct.Get(ctx, key, sensorSecret); err != nil {
			return v.SetError(errors.Wrapf(err, "failed reading %q secret", sensorTLSSecretName))
		}

		ca, ok := sensorSecret.Data["ca.pem"]
		if !ok {
			return v.SetError(errors.Errorf("could not find centrals CA certificate 'ca.pem' in secret/%s", sensorTLSSecretName))
		}
		centralCA = string(ca)
	}

	// Attempt to get the CA bundle from the tls-ca-bundle ConfigMap, which is created by Sensor at runtime
	// based on data received from Central, and may contain multiple CA certificates.
	// This is needed so that the Operator can update the ValidatingWebhookConfiguration's caBundle field.
	caBundle, err := t.getCABundleFromConfigMap(ctx, sc)
	if err != nil {
		return v.SetError(errors.Wrapf(err, "failed to get CA bundle from %q ConfigMap", pkgKubernetes.TLSCABundleConfigMapName))
	} else if caBundle != "" {
		centralCA = caBundle
	}

	v.SetStringMap("ca", map[string]string{"cert": centralCA})

	return &v
}

// getCABundleFromConfigMap reads the CA bundle from the ConfigMap created by Sensor
func (t Translator) getCABundleFromConfigMap(ctx context.Context, sc platform.SecuredCluster) (string, error) {
	var configMap corev1.ConfigMap
	key := ctrlClient.ObjectKey{
		Namespace: sc.Namespace,
		Name:      pkgKubernetes.TLSCABundleConfigMapName,
	}

	if err := t.client.Get(ctx, key, &configMap); err != nil {
		if k8sErrors.IsNotFound(err) {
			return "", nil // ConfigMap doesn't exist yet - this is normal for fresh installs
		}
		return "", errors.Wrapf(err, "failed to get CA bundle ConfigMap %s", key)
	}

	caBundlePEM, ok := configMap.Data[pkgKubernetes.TLSCABundleKey]
	if !ok {
		return "", errors.Errorf("key %q not found in ConfigMap %s", pkgKubernetes.TLSCABundleKey, key)
	}

	if caBundlePEM == "" {
		return "", errors.Errorf("CA bundle is empty in ConfigMap %s", key)
	}

	return caBundlePEM, nil
}

func (t Translator) checkRequiredTLSSecrets(ctx context.Context, sc platform.SecuredCluster) (*crs.CRS, error) {
	// Check for CRS first, if it exists, signal success immediately.
	if crs, err := t.checkClusterRegistrationSecret(ctx, sc); err == nil {
		return crs, nil
	}

	notFound := false
	var multiErr error
	for _, secretName := range []string{sensorTLSSecretName, admissionControlTLSSecretName, collectorTLSSecretName} {
		if err := t.checkInitBundleSecret(ctx, sc, secretName); err != nil {
			multiErr = multierror.Append(multiErr, err)
			if !notFound && k8sErrors.IsNotFound(err) {
				// In this case we wrap the aggregated error in a pretty error message for the user.
				notFound = true
			}
		}
	}

	if multiErr != nil {
		if notFound {
			return nil, errors.Wrapf(multiErr, "%v", securedcluster.InitBundleSecretsMissingError(sc.Namespace))
		}
		return nil, multiErr
	}

	return nil, nil
}

func (t Translator) checkClusterRegistrationSecret(ctx context.Context, sc platform.SecuredCluster) (*crs.CRS, error) {
	namespace := sc.Namespace
	secret := &corev1.Secret{}
	key := ctrlClient.ObjectKey{Namespace: namespace, Name: clusterRegistrationSecretName}
	if err := t.direct.Get(ctx, key, secret); err != nil {
		if k8sErrors.IsNotFound(err) {
			return nil, errors.Wrapf(err, "receiving cluster-registration-secret within namespace %q", namespace)
		}
		return nil, errors.Wrapf(err, "failed receiving secret %q", clusterRegistrationSecretName)
	}

	crs, err := crs.DeserializeSecret(string(secret.Data["crs"]))
	if err != nil {
		return nil, errors.Wrap(err, "deserializing CRS")
	}

	return crs, nil
}

func (t Translator) checkInitBundleSecret(ctx context.Context, sc platform.SecuredCluster, secretName string) error {
	namespace := sc.Namespace
	secret := &corev1.Secret{}
	key := ctrlClient.ObjectKey{Namespace: namespace, Name: secretName}
	if err := t.direct.Get(ctx, key, secret); err != nil {
		if k8sErrors.IsNotFound(err) {
			return errors.Wrapf(err, "receiving init-bundle secret %q within namespace %q", secretName, namespace)
		}
		return errors.Wrapf(err, "failed receiving secret %q", secretName)
	}
	return nil
}

func (t Translator) getSensorValues(ctx context.Context, sensor *platform.SensorComponentSpec, scannerV4Autosense scanner.AutoSenseResult, defaults translation.SchedulingConstraints) *translation.ValuesBuilder {
	sv := translation.NewValuesBuilder()

	if scannerV4Autosense.EnableLocalImageScanning {
		sv.SetPathValue("localImageScanning.enabled", strconv.FormatBool(true))
	}

	// The operator resolves centralProxy enablement even when nothing else in
	// the sensor section is set, so the chart stays a dumb interpolator of the
	// value: unset in the CR enables the proxy exactly where the service CA
	// can issue its serving certificate.
	if sensor != nil && sensor.CentralProxy != nil && sensor.CentralProxy.Enabled != nil {
		sv.SetPathValue("centralProxy.enabled", *sensor.CentralProxy.Enabled)
	} else {
		openShift, err := t.isClusterOpenShift(ctx)
		if err != nil {
			return sv.SetError(err)
		}
		sv.SetPathValue("centralProxy.enabled", openShift)
	}

	if sensor == nil && !defaults.IsSet() {
		return &sv
	}
	if sensor == nil {
		sensor = &platform.SensorComponentSpec{}
	}

	sv.AddChild(translation.ResourcesKey, translation.GetResources(sensor.Resources))

	sv.SetScheduling("nodeSelector", translation.TolerationsKey, &sensor.DeploymentSpec, defaults)

	if len(sensor.HostAliases) > 0 {
		sv.AddAllFrom(translation.GetHostAliases(translation.HostAliasesKey, sensor.HostAliases))
	}

	return &sv
}

func (t Translator) getAdmissionControlValues(admissionControl *platform.AdmissionControlComponentSpec, defaults translation.SchedulingConstraints) *translation.ValuesBuilder {
	if admissionControl == nil && !defaults.IsSet() {
		return nil
	}
	if admissionControl == nil {
		admissionControl = &platform.AdmissionControlComponentSpec{}
	}

	acv := translation.NewValuesBuilder()

	acv.AddChild(translation.ResourcesKey, translation.GetResources(admissionControl.Resources))
	dynamic := translation.NewValuesBuilder()
	// Unlike in the UI, both static and dynamic parts of config are driven by
	// the CR fields directly below spec.admissionControl. This is because
	// redeployment is natively part of the CR lifecycle when we have an operator, so
	// no need to distinguish between the static and dynamic part.
	if admissionControl.Enforcement != nil {
		switch *admissionControl.Enforcement {
		case platform.PolicyEnforcementEnabled:
			acv.SetBoolValue("enforce", true)
		case platform.PolicyEnforcementDisabled:
			acv.SetBoolValue("enforce", false)
		default:
			return dynamic.SetError(errors.Errorf("invalid spec.admissionControl.enforcement setting %q", *admissionControl.Enforcement))
		}
	}
	if admissionControl.Bypass != nil {
		switch *admissionControl.Bypass {
		case platform.BypassBreakGlassAnnotation:
			dynamic.SetBoolValue("disableBypass", false)
		case platform.BypassDisabled:
			dynamic.SetBoolValue("disableBypass", true)
		default:
			return dynamic.SetError(errors.Errorf("invalid spec.admissionControl.bypass setting %q", *admissionControl.Bypass))
		}
	}
	acv.SetString("failurePolicy", (*string)(admissionControl.FailurePolicy))
	acv.AddChild("dynamic", &dynamic)

	acv.SetScheduling("nodeSelector", translation.TolerationsKey, &admissionControl.DeploymentSpec, defaults)

	if len(admissionControl.HostAliases) > 0 {
		acv.AddAllFrom(translation.GetHostAliases(translation.HostAliasesKey, admissionControl.HostAliases))
	}
	acv.SetInt32("replicas", admissionControl.Replicas)

	return &acv
}

func (t Translator) getAuditLogsValues(auditLogs *platform.AuditLogsSpec) *translation.ValuesBuilder {
	if auditLogs.Collection == nil || *auditLogs.Collection == platform.AuditLogsCollectionAuto {
		return nil
	}

	cv := translation.NewValuesBuilder()
	switch *auditLogs.Collection {
	case platform.AuditLogsCollectionEnabled:
		cv.SetBoolValue("disableCollection", false)
	case platform.AuditLogsCollectionDisabled:
		cv.SetBoolValue("disableCollection", true)
	default:
		return cv.SetError(errors.Errorf("invalid spec.auditLogs.collection setting %q", *auditLogs.Collection))
	}
	return &cv
}

func getProcessBaselinesValues(processBaselines *platform.ProcessBaselinesSpec) *translation.ValuesBuilder {
	if processBaselines == nil || processBaselines.AutoLock == nil {
		return nil
	}
	cv := translation.NewValuesBuilder()
	cv.SetBoolValue("enabled", *processBaselines.AutoLock == platform.ProcessBaselinesAutoLockModeEnabled)

	return &cv
}

func (t Translator) getCollectorValues(perNode *platform.PerNodeSpec) *translation.ValuesBuilder {
	cv := translation.NewValuesBuilder()

	if perNode.TaintToleration != nil {
		switch *perNode.TaintToleration {
		case platform.TaintTolerate:
			cv.SetBoolValue("disableTaintTolerations", false)
		case platform.TaintAvoid:
			cv.SetBoolValue("disableTaintTolerations", true)
		default:
			return cv.SetError(fmt.Errorf("invalid spec.perNode.taintToleration %q", *perNode.TaintToleration))
		}
	}
	if len(perNode.HostAliases) > 0 {
		cv.AddAllFrom(translation.GetHostAliases(translation.HostAliasesKey, perNode.HostAliases))
	}

	cv.AddAllFrom(t.getCollectorContainerValues(perNode.Collector))
	cv.AddAllFrom(t.getComplianceContainerValues(perNode.Compliance))
	cv.AddAllFrom(t.getNodeInventoryContainerValues(perNode.NodeInventory))
	cv.AddAllFrom(t.getFAMContainerValues(perNode.FileActivityMonitoring))

	return &cv
}

func (t Translator) getCollectorContainerValues(collectorContainerSpec *platform.CollectorContainerSpec) *translation.ValuesBuilder {
	if collectorContainerSpec == nil {
		return nil
	}

	cv := translation.NewValuesBuilder()

	if c := collectorContainerSpec.Collection; c != nil {
		// Override the helm-charts default collectionMethod selection logic.
		cv.SetBoolValue("forceCollectionMethod", true)
		switch *c {
		case platform.CollectionNone:
			cv.SetStringValue("collectionMethod", storage.CollectionMethod_NO_COLLECTION.String())
		case platform.CollectionCOREBPF:
			cv.SetStringValue("collectionMethod", storage.CollectionMethod_CORE_BPF.String())
		case legacyCollectionKernelModule, legacyCollectionEBPF:
			// Kernel module and eBPF collection have been removed, but for the
			// purposes of upgrades, we translate them to CORE_BPF
			cv.SetStringValue("collectionMethod", storage.CollectionMethod_CORE_BPF.String())
		default:
			return cv.SetError(fmt.Errorf("invalid spec.perNode.collection %q", *c))
		}
	}

	cv.AddChild(translation.ResourcesKey, translation.GetResources(collectorContainerSpec.Resources))

	return &cv
}

func (t Translator) getComplianceContainerValues(compliance *platform.ContainerSpec) *translation.ValuesBuilder {
	if compliance == nil {
		return nil
	}

	cv := translation.NewValuesBuilder()
	cv.AddChild("complianceResources", translation.GetResources(compliance.Resources))

	return &cv
}

func (t Translator) getNodeInventoryContainerValues(nodeInventory *platform.ContainerSpec) *translation.ValuesBuilder {
	if nodeInventory == nil {
		return nil
	}

	cv := translation.NewValuesBuilder()
	cv.AddChild("nodeScanningResources", translation.GetResources(nodeInventory.Resources))

	return &cv
}

func (t Translator) getFAMContainerValues(famContainerSpec *platform.FAMContainerSpec) *translation.ValuesBuilder {
	if famContainerSpec == nil {
		return nil
	}

	cv := translation.NewValuesBuilder()
	switch *famContainerSpec.Mode {
	case platform.FileActivityMonitoringEnabled:
		cv.SetBoolValue("famEnabled", true)
	case platform.FileActivityMonitoringDisabled:
		cv.SetBoolValue("famEnabled", false)
	default:
		return cv.SetError(errors.Errorf("invalid spec.perNode.fileActivityMonitoring.mode setting %q", *famContainerSpec.Mode))
	}

	cv.AddChild("famResources", translation.GetResources(famContainerSpec.Resources))

	return &cv
}

func (t Translator) getLocalScannerV4ComponentValues(ctx context.Context, securedCluster platform.SecuredCluster, config scanner.AutoSenseResult, defaults translation.SchedulingConstraints) *translation.ValuesBuilder {
	s := securedCluster.Spec.ScannerV4
	if s == nil && !defaults.IsSet() {
		return nil
	}
	sv := translation.NewValuesBuilder()
	if s == nil {
		s = &platform.LocalScannerV4ComponentSpec{}
	}

	sv.SetBoolValue("disable", !config.EnableLocalImageScanning)

	if config.DeployScannerResources {
		translation.SetScannerV4ComponentValues(&sv, "indexer", s.Indexer, defaults)
		translation.SetScannerV4DBValues(ctx, &sv, s.DB, platform.SecuredClusterGVK.Kind, securedCluster.GetNamespace(), t.client, defaults)
	} else if config.EnableLocalImageScanning {
		translation.DisableScannerV4Component(&sv, "indexer")
	}

	if s.Monitoring != nil {
		sv.SetBoolValue("exposeMonitoring", s.Monitoring.IsEnabled())
	}

	return &sv
}

func getMetaValues(sc platform.SecuredCluster) *translation.ValuesBuilder {
	meta := translation.NewValuesBuilder()
	fp, err := createConfigFingerprint(sc)
	if err != nil {
		return meta.SetError(err)
	}
	meta.SetStringValue("configFingerprintOverride", fp)
	return &meta
}

func createConfigFingerprint(sc platform.SecuredCluster) (string, error) {
	specAsYaml, err := yaml.Marshal(sc.Spec)
	if err != nil {
		return "", errors.Wrap(err, "marshaling SecuredCluster spec")
	}
	return fmt.Sprintf("%x", sha256.Sum256(specAsYaml)), nil
}

func (t Translator) getConsolePluginValues(ctx context.Context) *translation.ValuesBuilder {
	v := translation.NewValuesBuilder()

	if !features.OCPConsoleIntegration.Enabled() {
		return &v
	}

	available, err := t.isConsolePluginAPIAvailable(ctx)
	if err != nil {
		return v.SetError(err)
	}
	if !available {
		return &v
	}

	v.SetBoolValue("enabled", true)
	return &v
}

// isConsolePluginAPIAvailable reports whether the cluster serves the
// console.openshift.io/v1 API group, by listing ConsolePlugin resources.
// The answer cannot change while the operator runs, so it is memoized after
// the first successful probe. A detection failure other than a NoMatch is
// not cached and fails the translation, so a transient API outage retries
// the probe on the next reconcile.
func (t Translator) isConsolePluginAPIAvailable(ctx context.Context) (bool, error) {
	if available, ok := t.consolePluginAPIAvailable.Maybe(); ok {
		return available, nil
	}
	list := &consolev1.ConsolePluginList{}
	if err := t.direct.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) {
			t.consolePluginAPIAvailable.Set(false)
			return false, nil
		}
		return false, errors.Wrap(err, "listing ConsolePlugin resources")
	}
	t.consolePluginAPIAvailable.Set(true)
	return true, nil
}

// isClusterOpenShift reports whether the cluster serves the config.openshift.io
// API group, like every OpenShift 4 cluster. The answer cannot change while the
// operator runs, so it is memoized after the first successful probe. A
// detection failure other than a NoMatch is not cached and fails the
// translation, so a transient API outage retries the probe on the next
// reconcile rather than disabling the proxy silently. A client whose scheme
// cannot decode the config.openshift.io types counts as non-OpenShift: the
// production reader registers the types, and simple fake clients express an
// absent API group exactly this way.
func (t Translator) isClusterOpenShift(ctx context.Context) (bool, error) {
	if openShift, ok := t.openShift.Maybe(); ok {
		return openShift, nil
	}
	list := &configv1.APIServerList{}
	if err := t.direct.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
			t.openShift.Set(false)
			return false, nil
		}
		return false, errors.Wrap(err, "listing OpenShift APIServer resources")
	}
	t.openShift.Set(true)
	return true, nil
}

func getProcessIndicatorsValues(processIndicators *platform.ProcessIndicatorsSpec) *translation.ValuesBuilder {
	if processIndicators == nil {
		return nil
	}
	v := translation.NewValuesBuilder()

	if processIndicators.Persistence != nil {
		// Note that we reverse the logic here: SecuredClusterCR comes with the
		// field Persistence, while the ProcessIndicatorsConfig has
		// "no_persistence" field. The reason is that there is no way to
		// specify default values for protobuf, thus we need to stick with a
		// false as a default for booleans, hence "no_persistence" at the
		// config level. But at the CRD level as a user interface it's easier
		// to operate with a positive meaning, thus SecuredClusterCR has
		// Persistence. It's somewhat tricky, but below is the only place where
		// it might be relevant.
		v.SetBoolValue("noPersistence",
			*processIndicators.Persistence == platform.ProcessIndicatorConfigDisabled)
	}

	if processIndicators.ExcludeOpenshiftNs != nil {
		v.SetBoolValue("excludeOpenshiftNs",
			*processIndicators.ExcludeOpenshiftNs == platform.ProcessIndicatorConfigEnabled)
	}

	if processIndicators.ExcludeNamespaceRegex != nil && *processIndicators.ExcludeNamespaceRegex != "" {
		v.SetStringValue("excludeNamespaceFilter", *processIndicators.ExcludeNamespaceRegex)
	}

	return &v
}

func getVirtualMachinesValues(vm *platform.VirtualMachinesSpec) *translation.ValuesBuilder {
	// VirtualMachines is always set by static defaulting; this guard is defensive.
	if vm == nil {
		return nil
	}
	cv := translation.NewValuesBuilder()
	// Scraper is always set by static defaulting; omit helm values when unset.
	if vm.Scraper != nil {
		sv := translation.NewValuesBuilder()
		sv.SetInt32("concurrency", vm.Scraper.Concurrency)
		sv.SetInt32("maxResponseSizeKB", vm.Scraper.MaxResponseSizeKB)
		sv.SetString("pollInterval", vm.Scraper.PollInterval)
		cv.AddChild("scraper", &sv)
	}
	return &cv
}
