package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NYTimes/gziphandler"
	administrationEventDS "github.com/stackrox/rox/central/administration/events/datastore"
	administrationEventHandler "github.com/stackrox/rox/central/administration/events/handler"
	administrationEventService "github.com/stackrox/rox/central/administration/events/service"
	administrationUsageCSV "github.com/stackrox/rox/central/administration/usage/csv"
	administrationUsageDataStore "github.com/stackrox/rox/central/administration/usage/datastore/securedunits"
	administrationUsageInjector "github.com/stackrox/rox/central/administration/usage/injector"
	administrationUsageService "github.com/stackrox/rox/central/administration/usage/service"
	alertDatastore "github.com/stackrox/rox/central/alert/datastore"
	alertService "github.com/stackrox/rox/central/alert/service"
	apitokenDS "github.com/stackrox/rox/central/apitoken/datastore"
	apiTokenExpiration "github.com/stackrox/rox/central/apitoken/expiration"
	apiTokenService "github.com/stackrox/rox/central/apitoken/service"
	"github.com/stackrox/rox/central/audit"
	authDS "github.com/stackrox/rox/central/auth/datastore"
	internalTokenAuthService "github.com/stackrox/rox/central/auth/internaltokens/service"
	openshiftAuth "github.com/stackrox/rox/central/auth/openshift"
	authService "github.com/stackrox/rox/central/auth/service"
	"github.com/stackrox/rox/central/auth/userpass"
	authProviderRegistry "github.com/stackrox/rox/central/authprovider/registry"
	authProviderSvc "github.com/stackrox/rox/central/authprovider/service"
	authProviderTelemetry "github.com/stackrox/rox/central/authprovider/telemetry"
	backgroundmigrations "github.com/stackrox/rox/central/backgroundmigrations/runner"
	baseImageService "github.com/stackrox/rox/central/baseimage/service"
	baseImageWatcher "github.com/stackrox/rox/central/baseimage/watcher"
	centralHealthService "github.com/stackrox/rox/central/centralhealth/service"
	"github.com/stackrox/rox/central/certgen"
	certHandler "github.com/stackrox/rox/central/certs/handlers"
	"github.com/stackrox/rox/central/cli"
	"github.com/stackrox/rox/central/cloudproviders/gcp"
	cloudSourcesDS "github.com/stackrox/rox/central/cloudsources/datastore"
	cloudSourcesManager "github.com/stackrox/rox/central/cloudsources/manager"
	cloudSourcesService "github.com/stackrox/rox/central/cloudsources/service"
	clusterDataStore "github.com/stackrox/rox/central/cluster/datastore"
	clusterService "github.com/stackrox/rox/central/cluster/service"
	"github.com/stackrox/rox/central/clusterinit/backend"
	clusterInitService "github.com/stackrox/rox/central/clusterinit/service"
	clusterInitStore "github.com/stackrox/rox/central/clusterinit/store/singleton"
	clustersHelmConfig "github.com/stackrox/rox/central/clusters/helmconfig"
	clustersZip "github.com/stackrox/rox/central/clusters/zip"
	v2ComplianceResults "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/service"
	v2ComplianceStats "github.com/stackrox/rox/central/complianceoperator/v2/checkresults/stats/service"
	v2ComplianceMgr "github.com/stackrox/rox/central/complianceoperator/v2/compliancemanager"
	complianceFreshness "github.com/stackrox/rox/central/complianceoperator/v2/freshness"
	complianceOperatorIntegrationService "github.com/stackrox/rox/central/complianceoperator/v2/integration/service"
	v2ComplianceProfiles "github.com/stackrox/rox/central/complianceoperator/v2/profiles/service"
	complianceReportManager "github.com/stackrox/rox/central/complianceoperator/v2/report/manager"
	v2ComplianceRules "github.com/stackrox/rox/central/complianceoperator/v2/rules/service"
	complianceScanDS "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/datastore"
	complianceScanSettings "github.com/stackrox/rox/central/complianceoperator/v2/scanconfigurations/service"
	configDS "github.com/stackrox/rox/central/config/datastore"
	configService "github.com/stackrox/rox/central/config/service"
	credentialExpiryService "github.com/stackrox/rox/central/credentialexpiry/service"
	clusterCveCsv "github.com/stackrox/rox/central/cve/cluster/csv"
	clusterCVEService "github.com/stackrox/rox/central/cve/cluster/service"
	"github.com/stackrox/rox/central/cve/csv"
	"github.com/stackrox/rox/central/cve/fetcher"
	imageCveCsv "github.com/stackrox/rox/central/cve/image/csv"
	imageCVEDS "github.com/stackrox/rox/central/cve/image/v2/datastore"
	nodeCveCsv "github.com/stackrox/rox/central/cve/node/csv"
	nodeCVEService "github.com/stackrox/rox/central/cve/node/service"
	"github.com/stackrox/rox/central/cve/suppress"
	debugService "github.com/stackrox/rox/central/debug/service"
	"github.com/stackrox/rox/central/declarativeconfig"
	declarativeConfigHealthService "github.com/stackrox/rox/central/declarativeconfig/health/service"
	delegatedRegistryConfigDS "github.com/stackrox/rox/central/delegatedregistryconfig/datastore"
	delegatedRegistryConfigService "github.com/stackrox/rox/central/delegatedregistryconfig/service"
	deploymentDatastore "github.com/stackrox/rox/central/deployment/datastore"
	deploymentService "github.com/stackrox/rox/central/deployment/service"
	detectionService "github.com/stackrox/rox/central/detection/service"
	developmentService "github.com/stackrox/rox/central/development/service"
	discoveredClustersService "github.com/stackrox/rox/central/discoveredclusters/service"
	"github.com/stackrox/rox/central/docs"
	"github.com/stackrox/rox/central/endpoints"
	"github.com/stackrox/rox/central/enrichment"
	externalbackupsDS "github.com/stackrox/rox/central/externalbackups/datastore"
	_ "github.com/stackrox/rox/central/externalbackups/plugins/all" // Import all of the external backup plugins
	backupService "github.com/stackrox/rox/central/externalbackups/service"
	"github.com/stackrox/rox/central/externalbackups/service/externaldb"
	featureFlagService "github.com/stackrox/rox/central/featureflags/service"
	"github.com/stackrox/rox/central/globaldb"
	dbAuthz "github.com/stackrox/rox/central/globaldb/authz"
	globaldbHandlers "github.com/stackrox/rox/central/globaldb/handlers"
	backupRestoreService "github.com/stackrox/rox/central/globaldb/v2backuprestore/service"
	graphqlHandler "github.com/stackrox/rox/central/graphql/handler"
	groupDataStore "github.com/stackrox/rox/central/group/datastore"
	groupService "github.com/stackrox/rox/central/group/service"
	"github.com/stackrox/rox/central/grpc/metrics"
	grpcPreferences "github.com/stackrox/rox/central/grpcpreference/service"
	"github.com/stackrox/rox/central/helmcharts"
	imageDatastore "github.com/stackrox/rox/central/image/datastore"
	imageService "github.com/stackrox/rox/central/image/service"
	"github.com/stackrox/rox/central/imageintegration"
	iiDatastore "github.com/stackrox/rox/central/imageintegration/datastore"
	imageintegrationsDS "github.com/stackrox/rox/central/imageintegration/datastore"
	iiService "github.com/stackrox/rox/central/imageintegration/service"
	iiStore "github.com/stackrox/rox/central/imageintegration/store"
	imageV2Datastore "github.com/stackrox/rox/central/imagev2/datastore"
	installationStore "github.com/stackrox/rox/central/installation/store"
	integrationHealthService "github.com/stackrox/rox/central/integrationhealth/service"
	"github.com/stackrox/rox/central/internal"
	"github.com/stackrox/rox/central/jwt"
	logimbueHandler "github.com/stackrox/rox/central/logimbue/handler"
	metadataService "github.com/stackrox/rox/central/metadata/service"
	customMetrics "github.com/stackrox/rox/central/metrics/custom"
	"github.com/stackrox/rox/central/metrics/telemetry"
	mitreService "github.com/stackrox/rox/central/mitre/service"
	namespaceService "github.com/stackrox/rox/central/namespace/service"
	networkBaselineDataStore "github.com/stackrox/rox/central/networkbaseline/datastore"
	networkBaselineService "github.com/stackrox/rox/central/networkbaseline/service"
	networkEntityDataStore "github.com/stackrox/rox/central/networkgraph/entity/datastore"
	"github.com/stackrox/rox/central/networkgraph/entity/gatherer"
	networkFlowService "github.com/stackrox/rox/central/networkgraph/service"
	networkPolicyService "github.com/stackrox/rox/central/networkpolicies/service"
	nodeService "github.com/stackrox/rox/central/node/service"
	notifierDS "github.com/stackrox/rox/central/notifier/datastore"
	"github.com/stackrox/rox/central/notifier/processor"
	notifierService "github.com/stackrox/rox/central/notifier/service"
	_ "github.com/stackrox/rox/central/notifiers/all" // These imports are required to register things from the respective packages.
	pingService "github.com/stackrox/rox/central/ping/service"
	platformReprocessor "github.com/stackrox/rox/central/platform/reprocessor"
	podService "github.com/stackrox/rox/central/pod/service"
	policyDataStore "github.com/stackrox/rox/central/policy/datastore"
	policyHandler "github.com/stackrox/rox/central/policy/handlers"
	policyService "github.com/stackrox/rox/central/policy/service"
	policyCategoryService "github.com/stackrox/rox/central/policycategory/service"
	probeUploadService "github.com/stackrox/rox/central/probeupload/service"
	processBaselineDataStore "github.com/stackrox/rox/central/processbaseline/datastore"
	processBaselineService "github.com/stackrox/rox/central/processbaseline/service"
	processIndicatorService "github.com/stackrox/rox/central/processindicator/service"
	processListeningOnPorts "github.com/stackrox/rox/central/processlisteningonport/service"
	"github.com/stackrox/rox/central/pruning"
	rbacService "github.com/stackrox/rox/central/rbac/service"
	vulnReportV2Scheduler "github.com/stackrox/rox/central/reports/scheduler/v2"
	reportServiceV2 "github.com/stackrox/rox/central/reports/service/v2"
	nodeReportServiceV2 "github.com/stackrox/rox/central/reports/service/v2/node"
	"github.com/stackrox/rox/central/reprocessor"
	collectionService "github.com/stackrox/rox/central/resourcecollection/service"
	"github.com/stackrox/rox/central/risk/handlers/timeline"
	riskManager "github.com/stackrox/rox/central/risk/manager"
	roleDataStore "github.com/stackrox/rox/central/role/datastore"
	"github.com/stackrox/rox/central/role/sachelper"
	roleService "github.com/stackrox/rox/central/role/service"
	centralSAC "github.com/stackrox/rox/central/sac"
	"github.com/stackrox/rox/central/scanner"
	scannerDefinitionsHandler "github.com/stackrox/rox/central/scannerdefinitions/handler"
	searchService "github.com/stackrox/rox/central/search/service"
	secretService "github.com/stackrox/rox/central/secret/service"
	sensorService "github.com/stackrox/rox/central/sensor/service"
	"github.com/stackrox/rox/central/sensor/service/connection"
	"github.com/stackrox/rox/central/sensor/service/pipeline/all"
	serviceAccountService "github.com/stackrox/rox/central/serviceaccount/service"
	siStore "github.com/stackrox/rox/central/serviceidentities/datastore"
	siService "github.com/stackrox/rox/central/serviceidentities/service"
	signatureIntegrationDS "github.com/stackrox/rox/central/signatureintegration/datastore"
	signatureIntegrationService "github.com/stackrox/rox/central/signatureintegration/service"
	"github.com/stackrox/rox/central/splunk"
	"github.com/stackrox/rox/central/systeminfo/listener"
	phonehomeClient "github.com/stackrox/rox/central/telemetry/centralclient"
	telemetryService "github.com/stackrox/rox/central/telemetry/service"
	"github.com/stackrox/rox/central/tlsconfig"
	"github.com/stackrox/rox/central/trace"
	"github.com/stackrox/rox/central/ui"
	userService "github.com/stackrox/rox/central/user/service"
	"github.com/stackrox/rox/central/version"
	vStore "github.com/stackrox/rox/central/version/store"
	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/central/views/imagecveflat"
	virtualMachineDS "github.com/stackrox/rox/central/virtualmachine/datastore"
	virtualMachineScanV2DS "github.com/stackrox/rox/central/virtualmachine/scan/v2/datastore"
	virtualmachineService "github.com/stackrox/rox/central/virtualmachine/service"
	virtualMachineV2DS "github.com/stackrox/rox/central/virtualmachine/v2/datastore"
	virtualmachineV2Service "github.com/stackrox/rox/central/virtualmachine/v2/service"
	vulnmgmtREST "github.com/stackrox/rox/central/vulnmgmt/rest"
	vulnMgmtService "github.com/stackrox/rox/central/vulnmgmt/service"
	vulnReqDataStore "github.com/stackrox/rox/central/vulnmgmt/vulnerabilityrequest/datastore"
	vulnRequestManager "github.com/stackrox/rox/central/vulnmgmt/vulnerabilityrequest/manager/requestmgr"
	vulnRequestServiceV2 "github.com/stackrox/rox/central/vulnmgmt/vulnerabilityrequest/service/v2"
	watchedImageDatastore "github.com/stackrox/rox/central/watchedimage/datastore"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/authproviders"
	"github.com/stackrox/rox/pkg/auth/authproviders/iap"
	"github.com/stackrox/rox/pkg/auth/authproviders/oidc"
	"github.com/stackrox/rox/pkg/auth/authproviders/openshift"
	"github.com/stackrox/rox/pkg/auth/authproviders/saml"
	authProviderUserpki "github.com/stackrox/rox/pkg/auth/authproviders/userpki"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/clientconn"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/config"
	"github.com/stackrox/rox/pkg/continuousprofiling"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/devbuild"
	"github.com/stackrox/rox/pkg/devmode"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/features"
	featuresTelemetry "github.com/stackrox/rox/pkg/features/telemetry"
	pkgGRPC "github.com/stackrox/rox/pkg/grpc"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/service"
	"github.com/stackrox/rox/pkg/grpc/authn/servicecerttoken"
	"github.com/stackrox/rox/pkg/grpc/authn/tokenbased"
	authnUserpki "github.com/stackrox/rox/pkg/grpc/authn/userpki"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	"github.com/stackrox/rox/pkg/grpc/authz/idcheck"
	"github.com/stackrox/rox/pkg/grpc/authz/or"
	"github.com/stackrox/rox/pkg/grpc/authz/perrpc"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/grpc/errors"
	"github.com/stackrox/rox/pkg/grpc/ratelimit"
	"github.com/stackrox/rox/pkg/grpc/routes"
	"github.com/stackrox/rox/pkg/grpc/versionheader"
	"github.com/stackrox/rox/pkg/httputil/proxy"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/memlimit"
	pkgMetrics "github.com/stackrox/rox/pkg/metrics"
	"github.com/stackrox/rox/pkg/migrations"
	"github.com/stackrox/rox/pkg/osutils"
	"github.com/stackrox/rox/pkg/postgres/pgadmin"
	"github.com/stackrox/rox/pkg/postgres/pgconfig"
	"github.com/stackrox/rox/pkg/premain"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/observe"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/pkg/utils"
	pkgVersion "github.com/stackrox/rox/pkg/version"
)

var (
	log = logging.CreateLogger(logging.CurrentModule(), 0)

	authProviderBackendFactories = map[string]authproviders.BackendFactoryCreator{
		oidc.TypeName:                oidc.NewFactory,
		"auth0":                      oidc.NewFactory, // legacy
		saml.TypeName:                saml.NewFactory,
		authProviderUserpki.TypeName: authProviderUserpki.NewFactoryFactory(tlsconfig.ManagerInstance()),
		iap.TypeName:                 iap.NewFactory,
	}

	imageIntegrationContext = sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Integration),
		))
)

const (
	grpcServerWatchdogTimeout = 20 * time.Second

	maxServiceCertTokenLeeway = 1 * time.Minute

	proxyConfigPath = "/run/secrets/stackrox.io/proxy-config"
	proxyConfigFile = "config.yaml"
)

func init() {
	if !proxy.UseWithDefaultTransport() {
		log.Warn("Failed to use proxy transport with default HTTP transport. Some proxy features may not work.")
	}

	memlimit.SetMemoryLimit()
}

func runSafeMode() {
	log.Info("Started Central up in safe mode. Sleeping forever...")

	signalsC := make(chan os.Signal, 1)
	signal.Notify(signalsC, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	sig := <-signalsC
	log.Infof("Caught %s signal", sig)
	log.Info("Central terminated")
}

func main() {
	defer utils.IgnoreError(log.InnerLogger.Sync)

	premain.StartMain()

	if err := continuousprofiling.SetupClient(continuousprofiling.DefaultConfig(),
		continuousprofiling.WithDefaultAppName("central")); err != nil {
		log.Errorf("unable to start continuous profiling: %v", err)
	}

	conf := config.GetConfig()
	if conf == nil || conf.Maintenance.SafeMode {
		if conf == nil {
			log.Error("cannot get central configuration. Starting up in safe mode")
		}
		runSafeMode()
		return
	}

	clientconn.SetUserAgent(clientconn.Central)

	ctx := context.Background()
	proxy.WatchProxyConfig(ctx, proxyConfigPath, proxyConfigFile, true)

	devmode.StartOnDevBuilds("central")

	log.Infof("Running StackRox Version: %s", pkgVersion.GetMainVersion())
	ensureDB(ctx)

	if !pgconfig.IsExternalDatabase() {
		// Need to remove the backup clone and set the current version
		sourceMap, config, err := pgconfig.GetPostgresConfig()
		if err != nil {
			log.Errorf("Unable to get Postgres DB config: %v", err)
		}

		err = pgadmin.DropDB(sourceMap, config, migrations.GetBackupClone())
		if err != nil {
			log.Errorf("Failed to remove backup DB: %v", err)
		}
	}

	features.LogFeatureFlags()

	go startGRPCServer()
	go startTelemetryServer()

	if env.ManagedCentral.BooleanSetting() {
		clusterInternalServer := internal.NewHTTPServer(metrics.HTTPSingleton())
		clusterInternalServer.AddRoutes(clusterInternalRoutes())
		clusterInternalServer.RunForever()
	}

	waitForTerminationSignal()
}

func startTelemetryServer() {
	// Register telemetry prometheus metrics.
	telemetry.Singleton().Start()
	// Start the prometheus metrics server
	pkgMetrics.NewServer(pkgMetrics.CentralSubsystem, pkgMetrics.NewTLSConfigurerFromEnv()).RunForever()
	pkgMetrics.GatherThrottleMetricsForever(pkgMetrics.CentralSubsystem.String())
}

// clusterInternalRoutes returns list of route-handler pairs to be served on "cluster-internal" port.
// Cluster-internal port is not exposed to the internet and thus requires no authorization.
// There are 3 ways to access cluster-internal port:
// * kubectl port-forward to central pod
// * kubectl exec into central pod
// * modifying central service definition
func clusterInternalRoutes() []*internal.Route {
	debugRoutes := debugRoutes()
	result := make([]*internal.Route, 0, len(debugRoutes)+1)
	for _, r := range debugRoutes {
		result = append(result, &internal.Route{
			Route:         r.Route,
			ServerHandler: r.ServerHandler,
			Compression:   r.Compression,
		})
	}
	result = append(result, &internal.Route{
		Route:         "/diagnostics",
		ServerHandler: debugService.Singleton().InternalDiagnosticsHandler(),
		Compression:   true,
	})
	return result
}

func ensureDB(ctx context.Context) {
	versionStore := vStore.NewPostgres(globaldb.InitializePostgres(ctx))
	err := version.Ensure(versionStore)
	if err != nil {
		log.Panicf("DB version check failed. You may need to run migrations: %v", err)
	}
}

func startServices() {
	go cloudSourcesManager.Singleton().Start()

	reprocessor.Singleton().Start()
	suppress.Singleton().Start()
	if features.ComplianceSurfaceStaleData.Enabled() && features.ComplianceEnhancements.Enabled() {
		complianceFreshness.Singleton().Start()
	}
	pruning.Singleton().Start()
	if baseImageWatcher.Enabled() {
		baseImageWatcher.Singleton().Start()
	}
	gatherer.Singleton().Start()
	vulnRequestManager.Singleton().Start()
	apiTokenExpiration.Singleton().Start()
	administrationUsageInjector.Singleton().Start()
	gcp.Singleton().Start()
	administrationEventHandler.Singleton().Start()

	if features.PlatformComponents.Enabled() {
		platformReprocessor.Singleton().Start()
	}

	// If we have no delayed integrations, we can skip spawning the goroutine
	delayedIntegrations := iiStore.GetDelayedIntegrations()
	log.Debug("Registering delayed integrations", "numIntegrations", len(delayedIntegrations))
	if len(delayedIntegrations) > 0 {
		go registerDelayedIntegrations(delayedIntegrations)
	}

	if env.DeclarativeConfiguration.BooleanSetting() {
		declarativeconfig.ManagerSingleton().ReconcileDeclarativeConfigurations()
	}

	if features.BackgroundMigration.Enabled() {
		backgroundmigrations.Singleton().Start()
	}
}

func servicesToRegister() []pkgGRPC.APIService {
	// PLEASE KEEP THE FOLLOWING LIST SORTED.
	servicesToRegister := []pkgGRPC.APIService{
		administrationEventService.Singleton(),
		administrationUsageService.Singleton(),
		alertService.Singleton(),
		apiTokenService.Singleton(),
		authProviderSvc.New(authProviderRegistry.Singleton(), groupDataStore.Singleton()),
		authService.Singleton(),
		backupRestoreService.Singleton(),
		centralHealthService.Singleton(),
		certgen.ServiceSingleton(),
		cloudSourcesService.Singleton(),
		clusterCVEService.Singleton(),
		clusterInitService.Singleton(),
		clusterService.Singleton(),
		collectionService.Singleton(),
		configService.Singleton(),
		credentialExpiryService.Singleton(),
		debugService.Singleton(),
		declarativeConfigHealthService.Singleton(),
		delegatedRegistryConfigService.Singleton(),
		deploymentService.Singleton(),
		detectionService.Singleton(),
		discoveredClustersService.Singleton(),
		featureFlagService.Singleton(),
		groupService.Singleton(),
		grpcPreferences.Singleton(),
		helmcharts.NewService(),
		iiService.Singleton(),
		imageService.Singleton(),
		integrationHealthService.Singleton(),
		metadataService.New(),
		mitreService.Singleton(),
		namespaceService.Singleton(),
		networkBaselineService.Singleton(),
		networkFlowService.Singleton(),
		networkPolicyService.Singleton(),
		nodeCVEService.Singleton(),
		nodeService.Singleton(),
		notifierService.Singleton(),
		pingService.Singleton(),
		podService.Singleton(),
		policyCategoryService.Singleton(),
		policyService.Singleton(),
		probeUploadService.Singleton(),
		processBaselineService.Singleton(),
		processIndicatorService.Singleton(),
		processListeningOnPorts.Singleton(),
		rbacService.Singleton(),
		roleService.Singleton(),
		searchService.Singleton(),
		secretService.Singleton(),
		sensorService.New(connection.ManagerSingleton(), all.Singleton(), clusterDataStore.Singleton(), installationStore.Singleton(), clusterInitStore.Singleton()),
		serviceAccountService.Singleton(),
		siService.Singleton(),
		signatureIntegrationService.Singleton(),
		telemetryService.Singleton(),
		userService.Singleton(),
		vulnMgmtService.Singleton(),
		vulnRequestServiceV2.Singleton(),
	}

	// The scheduled backup service is not applicable when using an external database
	if !env.ManagedCentral.BooleanSetting() && !pgconfig.IsExternalDatabase() {
		servicesToRegister = append(servicesToRegister, backupService.Singleton())
	} else {
		servicesToRegister = append(servicesToRegister, externaldb.Singleton())
	}

	servicesToRegister = append(servicesToRegister, reportServiceV2.Singleton())

	if features.NodeVulnerabilityReports.Enabled() {
		servicesToRegister = append(servicesToRegister, nodeReportServiceV2.Singleton())
	}

	if features.ComplianceEnhancements.Enabled() {
		servicesToRegister = append(servicesToRegister, complianceOperatorIntegrationService.Singleton())
		servicesToRegister = append(servicesToRegister, complianceScanSettings.Singleton())
		servicesToRegister = append(servicesToRegister, v2ComplianceResults.Singleton())
		servicesToRegister = append(servicesToRegister, v2ComplianceStats.Singleton())
		servicesToRegister = append(servicesToRegister, v2ComplianceProfiles.Singleton())
		servicesToRegister = append(servicesToRegister, v2ComplianceRules.Singleton())
	}

	if features.VirtualMachines.Enabled() {
		if features.VirtualMachinesEnhancedDataModel.Enabled() {
			// V2 service replaces V1 to avoid route conflicts on /v2/virtualmachines/{id}.
			servicesToRegister = append(servicesToRegister, virtualmachineV2Service.Singleton())
		} else {
			servicesToRegister = append(servicesToRegister, virtualmachineService.Singleton())
		}
	}

	if features.BaseImageDetection.Enabled() {
		servicesToRegister = append(servicesToRegister, baseImageService.Singleton())
	}

	if features.OCPConsoleIntegration.Enabled() {
		servicesToRegister = append(servicesToRegister, internalTokenAuthService.Singleton())
	}

	if err := connection.ManagerSingleton().Start(
		clusterDataStore.Singleton(),
		networkEntityDataStore.Singleton(),
		policyDataStore.Singleton(),
		processBaselineDataStore.Singleton(),
		networkBaselineDataStore.Singleton(),
		delegatedRegistryConfigDS.Singleton(),
		iiDatastore.Singleton(),
		v2ComplianceMgr.Singleton(),
	); err != nil {
		log.Panicf("Couldn't start sensor connection manager: %v", err)
	}

	// Start cluster-level (Kubernetes, OpenShift, Istio) vulnerability data fetcher.
	if features.LegacyScanner.Enabled() {
		fetcher.SingletonManager().Start()
	}

	if devbuild.IsEnabled() {
		servicesToRegister = append(servicesToRegister, developmentService.Singleton())
	}

	return servicesToRegister
}

func watchdog(signal concurrency.Waitable, timeout time.Duration) {
	if !concurrency.WaitWithTimeout(signal, timeout) {
		log.Errorf("API server failed to start within %v!", timeout)
		log.Error("This usually means something is *very* wrong. Terminating ...")
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGABRT); err != nil {
			panic(err)
		}
	}
}

// Returns rate limiter for gRPC/HTTP/Stream requests made to central.
func newRateLimiter() ratelimit.RateLimiter {
	apiRequestLimitPerSec := env.CentralRateLimitPerSecond.IntegerSetting()
	if apiRequestLimitPerSec < 0 {
		log.Panicf("Negative number is not allowed for API request rate limit. Check env variable: %q", env.CentralRateLimitPerSecond.EnvVar())
	}

	return ratelimit.NewRateLimiter(apiRequestLimitPerSec, env.CentralRateLimitThrottleDuration.DurationSetting())
}

func startGRPCServer() {
	// Temporarily elevate permissions to modify auth providers.
	authProviderRegisteringCtx := sac.WithGlobalAccessScopeChecker(context.Background(),
		sac.AllowFixedScopes(
			sac.AccessModeScopeKeys(storage.Access_READ_ACCESS, storage.Access_READ_WRITE_ACCESS),
			sac.ResourceScopeKeys(resources.Access)))

	// Create the registry of applied auth providers.
	registry := authProviderRegistry.Singleton()

	// env.EnableOpenShiftAuth signals the desire but does not guarantee Central
	// is configured correctly to talk to the OpenShift's OAuth server. If this
	// is the case, we can be setting up an auth providers which won't work.
	if env.EnableOpenShiftAuth.BooleanSetting() {
		authProviderBackendFactories[openshift.TypeName] = openshift.NewFactory
		if features.ACMAccessControlDelegation.Enabled() {
			authProviderBackendFactories[openshift.TypeNameWithACMAccessControlDelegation] = openshift.NewFactoryWithACMAccessControlDelegation
		}
	}

	for typeName, factoryCreator := range authProviderBackendFactories {
		if err := registry.RegisterBackendFactory(authProviderRegisteringCtx, typeName, factoryCreator); err != nil {
			log.Panicf("Could not register %s auth provider factory: %v", typeName, err)
		}
	}
	if err := registry.Init(); err != nil {
		log.Panicf("Could not initialize auth provider registry: %v", err)
	}

	basicAuthMgr, err := userpass.CreateManager(roleDataStore.Singleton())
	if err != nil {
		log.Panicf("Could not create basic auth manager: %v", err)
	}

	basicAuthProvider := userpass.RegisterAuthProviderOrPanic(authProviderRegisteringCtx, basicAuthMgr, registry)

	openshiftAuth.SeedMetricsAuthProvider(authProviderRegisteringCtx, registry, roleDataStore.Singleton(), groupDataStore.Singleton())

	clusterInitBackend := backend.Singleton()
	serviceMTLSExtractor, err := service.NewExtractorWithCertValidation(clusterInitBackend)
	if err != nil {
		log.Panicf("Could not create mTLS-based service identity extractor: %v", err)
	}

	serviceTokenExtractor, err := servicecerttoken.NewExtractorWithCertValidation(maxServiceCertTokenLeeway, clusterInitBackend)
	if err != nil {
		log.Panicf("Could not create ServiceCert token-based identity extractor: %v", err)
	}

	idExtractors := []authn.IdentityExtractor{
		serviceMTLSExtractor, // internal services
		tokenbased.NewExtractor(roleDataStore.Singleton(), jwt.ValidatorSingleton()), // JWT tokens
		userpass.IdentityExtractorOrPanic(roleDataStore.Singleton(), basicAuthMgr, basicAuthProvider),
		serviceTokenExtractor,
		authnUserpki.NewExtractor(tlsconfig.ManagerInstance()),
	}

	endpointCfgs, err := endpoints.InstantiateAll(tlsconfig.ManagerInstance())
	if err != nil {
		log.Panicf("Could not instantiate endpoint configs: %v", err)
	}

	config := pkgGRPC.Config{
		CustomRoutes:       customRoutes(),
		IdentityExtractors: idExtractors,
		AuthProviders:      registry,
		Auditor:            audit.New(processor.Singleton()),
		RateLimiter:        newRateLimiter(),
		GRPCMetrics:        metrics.GRPCSingleton(),
		HTTPMetrics:        metrics.HTTPSingleton(),
		Endpoints:          endpointCfgs,
		Subsystem:          pkgMetrics.CentralSubsystem,
	}

	if devbuild.IsEnabled() {
		config.UnaryInterceptors = append(config.UnaryInterceptors,
			errors.LogInternalErrorInterceptor,
			errors.PanicOnInvariantViolationUnaryInterceptor,
		)
		config.StreamInterceptors = append(config.StreamInterceptors,
			errors.LogInternalErrorStreamInterceptor,
			errors.PanicOnInvariantViolationStreamInterceptor,
		)
	}

	// This adds an on-demand global tracing for the built-in authorization.
	authzTraceSink := trace.AuthzTraceSinkSingleton()
	config.UnaryInterceptors = append(config.UnaryInterceptors,
		observe.AuthzTraceInterceptor(authzTraceSink),
	)
	config.HTTPInterceptors = append(config.HTTPInterceptors, observe.AuthzTraceHTTPInterceptor(authzTraceSink))

	// Before authorization is checked, we want to inject the sac client into the context.
	config.PreAuthContextEnrichers = append(config.PreAuthContextEnrichers,
		centralSAC.GetEnricher().GetPreAuthContextEnricher(authzTraceSink),
	)

	config.UnaryInterceptors = append(config.UnaryInterceptors, versionheader.CentralVersionServerInterceptor())

	// Telemetry client has to add interceptors before starting the server.
	c := phonehomeClient.Singleton()
	config.HTTPInterceptors = append(config.HTTPInterceptors, c.GetHTTPInterceptor())
	config.UnaryInterceptors = append(config.UnaryInterceptors, c.GetGRPCInterceptor())

	server := pkgGRPC.NewAPI(config)
	server.Register(servicesToRegister()...)
	startedSig := server.Start()

	go watchdog(startedSig, grpcServerWatchdogTimeout)

	go startPhonehomeTelemetryCollection(c, basicAuthProvider.ID())

	go startServices()
}

func startPhonehomeTelemetryCollection(c *phonehomeClient.CentralClient, basicAuthProviderID string) {
	pubcfg, err := configDS.Singleton().GetPublicConfig()
	if err != nil {
		log.Warnw("Failed to read telemetry configuration", logging.Err(err))
		return
	}
	if cfg := pubcfg.GetTelemetry(); cfg != nil && !cfg.GetEnabled() {
		return
	}
	log.Debug("User configuration grants consent for telemetry collection")
	// Sending the initial client identity requires user consent.
	c.GrantConsent()
	c.RegisterCentralClient(basicAuthProviderID)
	addCentralIdentityGatherers(c)
	// Start the gathering.
	// For release versions, the remote configuration will be periodically
	// downloaded. For non-release versions, you can call POST to
	// /v1/telemetry/config/reload to reload the configuration.
	c.Enable()
	log.Infof("Telemetry Client Configuration: %s", c)
}

func addCentralIdentityGatherers(c *phonehomeClient.CentralClient) {
	add := c.Gatherer().AddGatherer

	add(administrationEventDS.Gather(administrationEventDS.Singleton()))
	add(apitokenDS.Gather(apitokenDS.Singleton()))
	add(authDS.Gather)
	add(authProviderTelemetry.Gather)
	add(cloudSourcesDS.Gather(cloudSourcesDS.Singleton()))
	add(clusterDataStore.Gather)
	add(complianceScanDS.GatherProfiles(complianceScanDS.Singleton()))
	add(complianceScanDS.GatherTailoredProfiles(complianceScanDS.Singleton()))
	add(declarativeconfig.ManagerSingleton().Gather())
	add(delegatedRegistryConfigDS.Gather(delegatedRegistryConfigDS.Singleton()))
	add(externalbackupsDS.Gather)
	add(featuresTelemetry.Gather)
	add(globaldb.Gather)
	add(imageintegrationsDS.Gather)
	add(notifierDS.Gather)
	add(policyDataStore.Gather)
	add(roleDataStore.Gather)
	add(signatureIntegrationDS.Gather)
	add(virtualMachineDS.Gather(virtualMachineDS.Singleton()))
	add(virtualMachineDS.GatherV2(
		virtualMachineV2DS.Singleton(),
		virtualMachineScanV2DS.Singleton(),
	))
}

func registerDelayedIntegrations(integrationsInput []iiStore.DelayedIntegration) {
	numIntegrations := len(integrationsInput)
	if numIntegrations == 0 {
		// we shouldn't get here, but in case we do let's just bail out here
		log.Debug("No delayed integrations to register")
		return
	}

	integrationManager := enrichment.ManagerSingleton()

	integrations := make(map[int]iiStore.DelayedIntegration, numIntegrations)
	for k, v := range integrationsInput {
		integrations[k] = v
	}
	ds := iiDatastore.Singleton()
	for len(integrations) > 0 {
		for idx, integration := range integrations {
			exists, _ := ds.ImageIntegrationExists(imageIntegrationContext, integration.Integration.GetId())
			if exists {
				delete(integrations, idx)
				continue
			}
			ready := integration.Trigger()
			if !ready {
				continue
			}
			// add the integration first, which is more likely to fail. If it does, no big deal -- you can still try to
			// manually add it and get the error message.
			err := integrationManager.Upsert(integration.Integration)
			if err == nil {
				err = ds.UpdateImageIntegration(imageIntegrationContext, integration.Integration)
				if err != nil {
					// so, we added the integration to the set but we weren't able to save it.
					// This is ok -- the image scanner will "work" and after a restart we'll try to save it again.
					log.Errorf("We added the %q integration, but saving it failed with: %v. We'll try again next restart", integration.Integration.GetName(), err)
				} else {
					log.Infof("Registered integration %q", integration.Integration.GetName())
				}
				reprocessor.Singleton().ShortCircuit()
			} else {
				log.Errorf("Unable to register integration %q: %v", integration.Integration.GetName(), err)
			}
			// either way, time to stop watching this entry
			delete(integrations, idx)
		}
		time.Sleep(5 * time.Second)
	}
	log.Debug("All dynamic integrations registered, exiting")
}

func uiRoute() routes.CustomRoute {
	return routes.CustomRoute{
		Route:         "/",
		Authorizer:    allow.Anonymous(),
		ServerHandler: ui.Mux(),
		Compression:   true,
	}
}

func customRoutes() (customRoutes []routes.CustomRoute) {
	customRoutes = []routes.CustomRoute{
		uiRoute(),
		{
			Route:         "/api/extensions/clusters/zip",
			Authorizer:    or.SensorOr(user.With(permissions.View(resources.Cluster), permissions.View(resources.Administration))),
			ServerHandler: clustersZip.Handler(clusterDataStore.Singleton(), siStore.Singleton()),
			Compression:   false,
		},
		{
			Route:         "/api/extensions/scanner/zip",
			Authorizer:    user.With(permissions.View(resources.Administration)),
			ServerHandler: scanner.Handler(),
			Compression:   false,
		},
		{
			Route:         "/api/cli/download/",
			Authorizer:    user.Authenticated(),
			ServerHandler: cli.Handler(),
			Compression:   true,
		},
		{
			Route:         "/api/docs/swagger",
			Authorizer:    user.Authenticated(),
			ServerHandler: docs.Swagger(),
			Compression:   true,
		},
		{
			Route:         "/api/docs/v2/swagger",
			Authorizer:    user.Authenticated(),
			ServerHandler: docs.SwaggerV2(),
			Compression:   true,
		},
		{
			Route:         "/api/graphql",
			Authorizer:    user.Authenticated(), // graphql enforces permissions internally
			ServerHandler: graphqlHandler.Handler(),
			Compression:   true,
		},
		{
			Route:         "/api/risk/timeline/export/csv",
			Authorizer:    user.With(permissions.View(resources.Deployment), permissions.View(resources.DeploymentExtension)),
			ServerHandler: timeline.CSVHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/vm/export/csv",
			Authorizer:    user.With(permissions.View(resources.Image), permissions.View(resources.Deployment), permissions.View(resources.Node)),
			ServerHandler: csv.CVECSVHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/v1/images/sbom",
			Authorizer:    user.With(permissions.Modify(resources.Image)),
			ServerHandler: imageService.SBOMGenHandler(imageintegration.Set(), enrichment.ImageEnricherSingleton(), enrichment.ImageEnricherV2Singleton(), sachelper.NewClusterSacHelper(clusterDataStore.Singleton()), riskManager.Singleton()),
			Compression:   true,
		},
		{
			Route:         "/api/v1/sboms/scan",
			Authorizer:    user.With(permissions.Modify(resources.Image)),
			ServerHandler: imageService.SBOMScanHandler(imageintegration.Set()),
			Compression:   true,
		},
		{
			Route:         "/api/splunk/ta/vulnmgmt",
			Authorizer:    user.With(permissions.View(resources.Image), permissions.View(resources.Deployment)),
			ServerHandler: splunk.NewVulnMgmtHandler(deploymentDatastore.Singleton(), imageDatastore.Singleton(), imageV2Datastore.Singleton()),
			Compression:   true,
		},
		{
			Route:         "/api/splunk/ta/compliance",
			Authorizer:    user.With(permissions.View(resources.Compliance)),
			ServerHandler: splunk.NewComplianceHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/splunk/ta/violations",
			Authorizer:    user.With(permissions.View(resources.Alert)),
			ServerHandler: splunk.NewViolationsHandler(alertDatastore.Singleton()),
			Compression:   true,
		},
		{
			Route:         "/db/v2/restore",
			Authorizer:    dbAuthz.DBWriteAccessAuthorizer(),
			ServerHandler: backupRestoreService.Singleton().RestoreHandler(),
			EnableAudit:   true,
		},
		{
			Route:         "/db/v2/resumerestore",
			Authorizer:    dbAuthz.DBWriteAccessAuthorizer(),
			ServerHandler: backupRestoreService.Singleton().ResumeRestoreHandler(),
			EnableAudit:   true,
		},
		{
			Route:         "/api/logimbue",
			Authorizer:    user.Authenticated(),
			ServerHandler: logimbueHandler.Singleton(),
			Compression:   false,
			EnableAudit:   true,
		},
		{
			Route:      "/db/backup",
			Authorizer: dbAuthz.DBReadAccessAuthorizer(),
			ServerHandler: routes.NotImplementedWithExternalDatabase(
				globaldbHandlers.BackupDB(globaldb.GetPostgres(), listener.Singleton(), false),
			),
			Compression: true,
		},
		{
			Route:      "/api/extensions/backup",
			Authorizer: user.WithRole(accesscontrol.Admin),
			ServerHandler: routes.NotImplementedWithExternalDatabase(
				globaldbHandlers.BackupDB(globaldb.GetPostgres(), listener.Singleton(), true),
			),
			Compression: true,
		},
		{
			Route:         "/api/export/csv/node/cve",
			Authorizer:    user.With(permissions.View(resources.Node)),
			ServerHandler: nodeCveCsv.NodeCVECSVHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/export/csv/image/cve",
			Authorizer:    user.With(permissions.View(resources.Image), permissions.View(resources.Deployment)),
			ServerHandler: imageCveCsv.ImageCVECSVHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/export/csv/cluster/cve",
			Authorizer:    user.With(permissions.View(resources.Cluster)),
			ServerHandler: clusterCveCsv.ClusterCVECSVHandler(),
			Compression:   true,
		},
		{
			Route:         "/api/policy/custom-resource/save-as-zip",
			Authorizer:    user.With(permissions.View(resources.WorkflowAdministration)),
			ServerHandler: policyHandler.Handler(policyDataStore.Singleton(), notifierDS.Singleton()),
			Compression:   false,
		},
		{
			Route:         "/api/extensions/clusters/helm-config.yaml",
			Authorizer:    or.SensorOr(user.With(permissions.View(resources.Cluster))),
			ServerHandler: clustersHelmConfig.Handler(clusterDataStore.Singleton()),
			Compression:   true,
		},
		{
			Route:         "/api/administration/usage/secured-units/csv",
			Authorizer:    user.With(permissions.View(resources.Administration)),
			ServerHandler: administrationUsageCSV.CSVHandler(administrationUsageDataStore.Singleton()),
			Compression:   true,
		},
		{
			Route:         "/api/extensions/certs/backup",
			Authorizer:    user.With(permissions.View(resources.Administration)),
			ServerHandler: certHandler.BackupCerts(listener.Singleton()),
			Compression:   true,
		},
		{
			// Authenticate scrapes; the metrics collectors apply resource permissions
			// and access scopes to the data they expose.
			Route:         "GET /metrics",
			Authorizer:    user.Authenticated(),
			ServerHandler: customMetrics.Singleton(),
			Compression:   true,
		},
	}
	scannerDefinitionsRoute := "/api/extensions/scannerdefinitions"
	// Only grant compression to well-known content types. It should capture files
	// worthy of compression in definition's bundle. Ignore all other types (e.g.,
	// `.zip` for the bundle itself).
	definitionsFileGzipHandler, err := gziphandler.GzipHandlerWithOpts(gziphandler.ContentTypes([]string{
		"application/json",
		"application/yaml",
		"text/plain",
	}))
	utils.CrashOnError(err)
	customRoutes = append(customRoutes,
		routes.CustomRoute{
			Route: scannerDefinitionsRoute,
			Authorizer: perrpc.FromMap(map[authz.Authorizer][]string{
				or.Or(
					idcheck.SensorsOnly(),
					idcheck.ScannerOnly(),
					or.ScannerV4(),
					user.With(permissions.View(resources.Administration)),
				): {
					routes.RPCNameForHTTP(scannerDefinitionsRoute, http.MethodGet),
				},
				user.With(permissions.Modify(resources.Administration)): {
					routes.RPCNameForHTTP(scannerDefinitionsRoute, http.MethodPost),
				},
			}),
			ServerHandler: definitionsFileGzipHandler(scannerDefinitionsHandler.Singleton()),
			EnableAudit:   true,
		},
	)

	// Append report custom routes
	customRoutes = append(customRoutes, routes.CustomRoute{
		Route:         "/api/reports/jobs/download",
		Authorizer:    user.With(permissions.View(resources.Image)),
		ServerHandler: reportServiceV2.NewDownloadHandler(),
		Compression:   true,
	})

	if features.NodeVulnerabilityReports.Enabled() {
		customRoutes = append(customRoutes, routes.CustomRoute{
			Route:         "/api/reports/node/jobs/download",
			Authorizer:    user.With(permissions.View(resources.Node), permissions.View(resources.Cluster)),
			ServerHandler: reportServiceV2.NewNodeDownloadHandler(),
			Compression:   true,
		})
	}

	if features.ComplianceEnhancements.Enabled() && features.ComplianceReporting.Enabled() && features.ScanScheduleReportJobs.Enabled() {
		customRoutes = append(customRoutes, routes.CustomRoute{
			Route:         "/v2/compliance/scan/configurations/reports/download",
			Authorizer:    user.With(permissions.Modify(resources.Compliance)),
			ServerHandler: complianceScanSettings.NewDownloadHandler(),
			Compression:   true,
		})
	}

	// Vulnerability management REST API (PoC). Both the exact collection path and the
	// subtree form are registered so ServeMux does not 301-redirect API calls.
	vulnMgmtRESTHandler := vulnmgmtREST.NewHandler(vulnmgmtREST.Deps{
		CVEView:           imagecveflat.Singleton(),
		CVECountView:      imagecve.Singleton(),
		CVEDataStore:      imageCVEDS.Singleton(),
		VulnReqStore:      vulnReqDataStore.Singleton(),
		ImageStore:        imageV2Datastore.Singleton(),
		DeploymentStore:   deploymentDatastore.Singleton(),
		WatchedImageStore: watchedImageDatastore.Singleton(),
		DB:                globaldb.GetPostgres(),
	})
	imageAuthz := user.With(permissions.View(resources.Image))
	deploymentAuthz := user.With(permissions.View(resources.Deployment))
	for _, route := range []struct {
		path       string
		authorizer authz.Authorizer
	}{
		{"/api/v2/vulnmgmt/cves", imageAuthz},
		{"/api/v2/vulnmgmt/cves/", imageAuthz},
		{"/api/v2/vulnmgmt/images", imageAuthz},
		{"/api/v2/vulnmgmt/images/", imageAuthz},
		{"/api/v2/vulnmgmt/counts/cves", imageAuthz},
		{"/api/v2/vulnmgmt/counts/cves/", imageAuthz},
		{"/api/v2/vulnmgmt/counts/images", imageAuthz},
		{"/api/v2/vulnmgmt/counts/images/", imageAuthz},
		{"/api/v2/vulnmgmt/counts/deployments", deploymentAuthz},
		{"/api/v2/vulnmgmt/counts/deployments/", deploymentAuthz},
		{"/api/v2/vulnmgmt/deployments", deploymentAuthz},
		{"/api/v2/vulnmgmt/deployments/", deploymentAuthz},
	} {
		customRoutes = append(customRoutes, routes.CustomRoute{
			Route:         route.path,
			Authorizer:    route.authorizer,
			ServerHandler: vulnMgmtRESTHandler,
			Compression:   true,
		})
	}

	debugRoutes := utils.IfThenElse(env.ManagedCentral.BooleanSetting(), []routes.CustomRoute{}, debugRoutes())
	customRoutes = append(customRoutes, debugRoutes...)
	return
}

func debugRoutes() []routes.CustomRoute {
	if env.ContinuousProfiling.BooleanSetting() {
		return []routes.CustomRoute{}
	}

	customRoutes := make([]routes.CustomRoute, 0, len(routes.DebugRoutes))

	for r, h := range routes.DebugRoutes {
		customRoutes = append(customRoutes, routes.CustomRoute{
			Route:         r,
			Authorizer:    user.WithRole(accesscontrol.Admin),
			ServerHandler: h,
			Compression:   true,
		})
	}
	return customRoutes
}

type stoppable interface {
	Stop()
}

type stoppableWithName struct {
	obj  stoppable
	name string
}

func waitForTerminationSignal() {
	signalsC := make(chan os.Signal, 1)
	signal.Notify(signalsC, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	sig := <-signalsC
	log.Infof("Caught %s signal", sig)

	stoppables := []stoppableWithName{
		{reprocessor.Singleton(), "reprocessor loop"},
		{suppress.Singleton(), "cve unsuppress loop"},
	}
	stoppables = append(stoppables, stoppableWithName{pruning.Singleton(), "garbage collector"})
	stoppables = append(stoppables, []stoppableWithName{
		{gatherer.Singleton(), "network graph default external sources gatherer"},
		{vulnRequestManager.Singleton(), "vuln deferral requests expiry loop"},
		{phonehomeClient.Singleton().Gatherer(), "telemetry gatherer"},
		{phonehomeClient.Singleton().Telemeter(), "telemetry client"},
		{administrationUsageInjector.Singleton(), "administration usage injector"},
		{apiTokenExpiration.Singleton(), "api token expiration notifier"},
		{gcp.Singleton(), "GCP cloud credentials manager"},
		{cloudSourcesManager.Singleton(), "cloud sources manager"},
		{administrationEventHandler.Singleton(), "administration events handler"},
	}...)

	if baseImageWatcher.Enabled() {
		stoppables = append(stoppables, stoppableWithName{baseImageWatcher.Singleton(), "base image watcher"})
	}

	if !env.CentralWorkerEnabled.BooleanSetting() {
		stoppables = append(stoppables,
			stoppableWithName{vulnReportV2Scheduler.Singleton(), "vuln reports v2 scheduler"})
	}

	if features.ComplianceReporting.Enabled() {
		stoppables = append(stoppables,
			stoppableWithName{complianceReportManager.Singleton(), "compliance reports manager"})
	}

	if features.ComplianceSurfaceStaleData.Enabled() && features.ComplianceEnhancements.Enabled() {
		stoppables = append(stoppables,
			stoppableWithName{complianceFreshness.Singleton(), "compliance freshness sweeper"})
	}

	if features.PlatformComponents.Enabled() {
		stoppables = append(stoppables,
			stoppableWithName{platformReprocessor.Singleton(), "platform components reprocessor"})
	}

	if features.BackgroundMigration.Enabled() {
		stoppables = append(stoppables,
			stoppableWithName{backgroundmigrations.Singleton(), "background migrations"})
	}

	if w := signatureIntegrationDS.KeyBundleWatcher(); w != nil {
		stoppables = append(stoppables, stoppableWithName{w, "Red Hat signing key bundle watcher"})
	}
	if u := signatureIntegrationDS.KeyBundleUpdater(); u != nil {
		stoppables = append(stoppables, stoppableWithName{u, "Red Hat signing key bundle updater"})
	}

	var wg sync.WaitGroup
	for _, stoppable := range stoppables {
		wg.Add(1)
		go func(s stoppableWithName) {
			defer wg.Done()
			s.obj.Stop()
			log.Infof("Stopped %s", s.name)
		}(stoppable)
	}
	wg.Wait()

	globaldb.Close()

	if sig == syscall.SIGHUP {
		log.Info("Restarting central")
		osutils.Restart()
	}
	log.Info("Central terminated")
}
