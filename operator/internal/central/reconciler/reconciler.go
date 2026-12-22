package reconciler

import (
	pkgExtensions "github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	pkgReconciler "github.com/operator-framework/helm-operator-plugins/pkg/reconciler"
	"github.com/stackrox/rox/image"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/central/common"
	"github.com/stackrox/rox/operator/internal/central/extensions"
	centralTranslation "github.com/stackrox/rox/operator/internal/central/values/translation"
	commonExtensions "github.com/stackrox/rox/operator/internal/common/extensions"
	"github.com/stackrox/rox/operator/internal/common/rendercache"
	statusController "github.com/stackrox/rox/operator/internal/common/status"
	"github.com/stackrox/rox/operator/internal/legacy"
	"github.com/stackrox/rox/operator/internal/proxy"
	"github.com/stackrox/rox/operator/internal/reconciler"
	centralResources "github.com/stackrox/rox/operator/internal/resources/central"
	"github.com/stackrox/rox/operator/internal/route"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/operator/internal/values/translation"
	"github.com/stackrox/rox/pkg/version"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// NewPipeline returns the pipeline that turns a Central CR into Kubernetes objects.
func NewPipeline(deps reconciler.PipelineDeps) reconciler.Pipeline {
	renderCache := rendercache.NewRenderCache()
	return reconciler.Pipeline{
		GVK:           platform.CentralGVK,
		ChartPrefix:   image.CentralServicesChartPrefix,
		RenderCache:   renderCache,
		PostRenderers: reconciler.DefaultPostRenderers(renderCache),
		GoResources:   centralResources.GoResources(deps.APIReader),
		// IMPORTANT: The FeatureDefaultingExtension implements feature-defaulting logic and therefore must be
		// executed before all extensions that depend on defaulted features.
		PreExtensions: []pkgExtensions.ReconcileExtension{
			commonExtensions.RejectUnsafeRBAC(deps.APIReader, deps.EventRecorder, "centrals"),
			extensions.VerifyCollisionFreeCentral(deps.Client),
			extensions.FeatureDefaultingExtension(deps.Client),
			extensions.ReconcileCentralTLSExtensions(deps.Client, deps.APIReader, renderCache),
			extensions.ReconcileCentralDBPasswordExtension(deps.Client, deps.APIReader),
			extensions.ReconcileScannerDBPasswordExtension(deps.Client, deps.APIReader),
			extensions.ReconcileScannerV4DBPasswordExtension(deps.Client, deps.APIReader),
			extensions.ReconcileAdminPasswordExtension(deps.Client, deps.APIReader),
			extensions.ReconcilePVCExtension(deps.Client, deps.APIReader, extensions.PVCTargetCentral, extensions.DefaultCentralPVCName),
			extensions.ReconcilePVCExtension(deps.Client, deps.APIReader, extensions.PVCTargetCentralDB, extensions.DefaultCentralDBPVCName),
			extensions.ReconcilePVCExtension(deps.Client, deps.APIReader, extensions.PVCTargetCentralDBBackup, common.DefaultCentralDBBackupPVCName, extensions.WithDefaultClaimSize(extensions.DefaultBackupPVCSize)),
			proxy.ReconcileProxySecretExtension(deps.Client, deps.APIReader, deps.ProxyEnv),
			commonExtensions.CheckForbiddenNamespacesExtension(commonExtensions.IsSystemNamespace),
			commonExtensions.ReconcileProductVersionStatusExtension(version.GetMainVersion()),
		},
		Translator: translation.WithEnrichment(
			centralTranslation.New(deps.Client),
			proxy.NewProxyEnvVarsInjector(deps.ProxyEnv, deps.Logger),
			tlsprofile.NewEnricher(deps.TLSProfile),
			// Using uncached UncachedClient since this is reading secrets not
			// owned by the operator so we can't guarantee labels for cache
			// are set properly.
			legacy.NewImagePullSecretReferenceInjector(deps.APIReader, "imagePullSecrets",
				"stackrox", "stackrox-scanner", "stackrox-scanner-v4"),
			route.NewRouteInjector(deps.Client, deps.APIReader, deps.Logger),
		),
	}
}

// RegisterNewReconciler registers a new helm reconciler in the given k8s controller manager
func RegisterNewReconciler(mgr ctrl.Manager, selector string, tlsProfile *tlsprofile.TLSProfile) error {
	pipeline := NewPipeline(reconciler.PipelineDeps{
		Client:        mgr.GetClient(),
		APIReader:     mgr.GetAPIReader(),
		EventRecorder: mgr.GetEventRecorder("central-controller"),
		Logger:        mgr.GetLogger(),
		ProxyEnv:      proxy.GetProxyEnvVars(), // fix at startup time
		TLSProfile:    tlsProfile,
	})

	extraEventWatcher := pkgReconciler.WithExtraWatch(
		source.Kind[*platform.SecuredCluster](
			mgr.GetCache(),
			&platform.SecuredCluster{},
			reconciler.HandleSiblings[*platform.SecuredCluster](platform.CentralGVK, mgr),
			// Only appearance and disappearance of a SecuredCluster resource can influence whether
			// an init bundle should be created by the Central controller.
			utils.CreateAndDeleteOnlyPredicate[*platform.SecuredCluster]{}))

	opts := []pkgReconciler.Option{
		extraEventWatcher,
		// Plug in custom event predicate to skip reconciliation for updates caused by the status controller.
		// to prevent unnecessary Helm dry-runs.
		pkgReconciler.WithPredicate(statusController.NewSkipStatusControllerUpdates(mgr.GetLogger(), platform.CentralGVK.Kind)),
		pkgReconciler.WithAggressiveConflictResolution(true),
		pkgReconciler.WithReconcilePeriod(extensions.InitBundleReconcilePeriod),
		pkgReconciler.WithPauseReconcileAnnotation(commonExtensions.PauseReconcileAnnotation),
	}

	opts, err := commonExtensions.AddSelectorOptionIfNeeded(selector, opts)
	if err != nil {
		return err
	}

	opts = commonExtensions.AddMapKubeAPIsExtensionIfMapFileExists(opts, mgr.GetRESTMapper())

	return reconciler.SetupReconcilerWithManager(mgr, pipeline, opts...)
}
