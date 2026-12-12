package reconciler

import (
	pkgReconciler "github.com/operator-framework/helm-operator-plugins/pkg/reconciler"
	"github.com/stackrox/rox/image"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	commonExtensions "github.com/stackrox/rox/operator/internal/common/extensions"
	"github.com/stackrox/rox/operator/internal/common/rendercache"
	statusController "github.com/stackrox/rox/operator/internal/common/status"
	"github.com/stackrox/rox/operator/internal/legacy"
	"github.com/stackrox/rox/operator/internal/proxy"
	"github.com/stackrox/rox/operator/internal/reconciler"
	"github.com/stackrox/rox/operator/internal/securedcluster/extensions"
	scTranslation "github.com/stackrox/rox/operator/internal/securedcluster/values/translation"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/operator/internal/values/translation"
	pkgKubernetes "github.com/stackrox/rox/pkg/kubernetes"
	"github.com/stackrox/rox/pkg/securedcluster"
	"github.com/stackrox/rox/pkg/version"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// RegisterNewReconciler registers a new helm reconciler in the given k8s controller manager
func RegisterNewReconciler(mgr ctrl.Manager, selector string, tlsProfile *tlsprofile.TLSProfile) error {
	renderCache := rendercache.NewRenderCache()
	proxyEnv := proxy.GetProxyEnvVars() // fix at startup time
	extraEventWatcher := pkgReconciler.WithExtraWatch(
		source.Kind[*platform.Central](
			mgr.GetCache(),
			&platform.Central{},
			reconciler.HandleSiblings[*platform.Central](platform.SecuredClusterGVK, mgr),
			// Only appearance and disappearance of a Central resource can influence whether
			// a local scanner should be deployed by the SecuredCluster controller.
			utils.CreateAndDeleteOnlyPredicate[*platform.Central]{}))
	// IMPORTANT: The FeatureDefaultingExtension preExtensions implements feature-defaulting logic
	// and therefore must be executed and registered first.
	// New extensions shall be added to otherPreExtensions to guarantee this ordering.
	otherPreExtensions := []pkgReconciler.Option{
		pkgReconciler.WithPreExtension(extensions.CheckClusterNameExtension()),
		pkgReconciler.WithPreExtension(proxy.ReconcileProxySecretExtension(mgr.GetClient(), mgr.GetAPIReader(), proxyEnv)),
		pkgReconciler.WithPreExtension(commonExtensions.CheckForbiddenNamespacesExtension(commonExtensions.IsSystemNamespace)),
		pkgReconciler.WithPreExtension(extensions.ReconcileLocalScannerDBPasswordExtension(mgr.GetClient(), mgr.GetAPIReader())),
		pkgReconciler.WithPreExtension(extensions.ReconcileLocalScannerV4DBPasswordExtension(mgr.GetClient(), mgr.GetAPIReader())),
		pkgReconciler.WithPreExtension(extensions.SensorCAHashExtension(mgr.GetClient(), mgr.GetAPIReader(), renderCache)),
		pkgReconciler.WithPreExtension(commonExtensions.ReconcileProductVersionStatusExtension(version.GetMainVersion())),
	}

	// Plug in custom event predicate to skip reconciliation for updates caused by the status controller.
	// to prevent unnecessary Helm dry-runs.
	predicates := []pkgReconciler.Option{
		pkgReconciler.WithPredicate(statusController.NewSkipStatusControllerUpdates(mgr.GetLogger(), platform.SecuredClusterGVK.Kind)),
	}

	opts := make([]pkgReconciler.Option, 0, len(otherPreExtensions)+len(predicates)+10)
	opts = append(opts, extraEventWatcher)
	// Watch the CABundle ConfigMap that Sensor creates
	opts = append(opts, pkgReconciler.WithExtraWatch(
		source.Kind(
			mgr.GetCache(),
			&corev1.ConfigMap{},
			reconciler.HandleSiblings[*corev1.ConfigMap](platform.SecuredClusterGVK, mgr),
			&utils.ResourceWithNamePredicate[*corev1.ConfigMap]{
				Name: pkgKubernetes.TLSCABundleConfigMapName,
			},
		),
	))
	// Watch the Sensor TLS secret that triggers rollout restarts when CA rotation occurs.
	opts = append(opts, pkgReconciler.WithExtraWatch(
		source.Kind(
			mgr.GetCache(),
			&corev1.Secret{},
			reconciler.HandleSiblings[*corev1.Secret](platform.SecuredClusterGVK, mgr),
			&utils.ResourceWithNamePredicate[*corev1.Secret]{
				Name: securedcluster.SensorTLSSecretName,
			},
		),
	))
	opts = append(opts, pkgReconciler.WithPreExtension(commonExtensions.RejectUnsafeRBAC(mgr.GetAPIReader(), mgr.GetEventRecorder("securedcluster-controller"), "securedclusters")))
	opts = append(opts, pkgReconciler.WithPreExtension(extensions.VerifyCollisionFreeSecuredCluster(mgr.GetClient())))
	opts = append(opts, pkgReconciler.WithPreExtension(extensions.FeatureDefaultingExtension(mgr.GetClient())))
	opts = append(opts, otherPreExtensions...)
	opts = append(opts, predicates...)
	opts = append(opts, pkgReconciler.WithAggressiveConflictResolution(true))
	opts = append(opts, pkgReconciler.WithPauseReconcileAnnotation(commonExtensions.PauseReconcileAnnotation))
	opts, err := commonExtensions.AddSelectorOptionIfNeeded(selector, opts)
	if err != nil {
		return err
	}

	opts = commonExtensions.AddMapKubeAPIsExtensionIfMapFileExists(opts, mgr.GetRESTMapper())

	// Using uncached UncachedClient since this is reading secrets not
	// owned by the operator so we can't guarantee labels for cache
	// are set properly.
	pullSecretRefInjector := legacy.NewImagePullSecretReferenceInjector(
		mgr.GetAPIReader(), "imagePullSecrets",
		"secured-cluster-services-main", "stackrox", "stackrox-scanner", "stackrox-scanner-v4")
	pullSecretRefInjector = pullSecretRefInjector.WithExtraImagePullSecrets(
		"mainImagePullSecrets", "secured-cluster-services-main", "stackrox")
	pullSecretRefInjector = pullSecretRefInjector.WithExtraImagePullSecrets(
		"collectorImagePullSecrets", "secured-cluster-services-collector", "stackrox", "collector-stackrox")

	return reconciler.SetupReconcilerWithManager(
		mgr, platform.SecuredClusterGVK,
		image.SecuredClusterServicesChartPrefix,
		translation.WithEnrichment(
			scTranslation.New(mgr.GetClient(), mgr.GetAPIReader()),
			proxy.NewProxyEnvVarsInjector(proxyEnv, mgr.GetLogger()),
			tlsprofile.NewEnricher(tlsProfile),
			pullSecretRefInjector,
		),
		renderCache,
		opts...,
	)
}
