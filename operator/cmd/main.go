/*
Copyright 2021 Red Hat.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	configv1 "github.com/openshift/api/config/v1"
	consolev1 "github.com/openshift/api/console/v1"
	openshiftTLS "github.com/openshift/controller-runtime-common/pkg/tls"
	libgocrypto "github.com/openshift/library-go/pkg/crypto"
	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	centralReconciler "github.com/stackrox/rox/operator/internal/central/reconciler"
	commonLabels "github.com/stackrox/rox/operator/internal/common/labels"
	"github.com/stackrox/rox/operator/internal/common/olmmonitor"
	status "github.com/stackrox/rox/operator/internal/common/status"
	securedClusterReconciler "github.com/stackrox/rox/operator/internal/securedcluster/reconciler"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/buildinfo"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/profiling"
	"github.com/stackrox/rox/pkg/version"
	rawZap "go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	coreV1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/selection"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	//+kubebuilder:scaffold:imports
)

const (
	envCentralLabelSelector                  = "CENTRAL_LABEL_SELECTOR"
	envSecuredClusterLabelSelector           = "SECURED_CLUSTER_LABEL_SELECTOR"
	envCentralReconcilerEnabled              = "CENTRAL_RECONCILER_ENABLED"
	envSecuredClusterReconcilerEnabled       = "SECURED_CLUSTER_RECONCILER_ENABLED"
	envCentralStatusControllerEnabled        = "CENTRAL_STATUS_CONTROLLER_ENABLED"
	envSecuredClusterStatusControllerEnabled = "SECURED_CLUSTER_STATUS_CONTROLLER_ENABLED"
	envForceOpenShiftTLSProfile              = "FORCE_OPENSHIFT_TLS_PROFILE"
)

var (
	scheme                     = runtime.NewScheme()
	enableProfiling            = env.RegisterBooleanSetting("ENABLE_PROFILING", false)
	profilingThresholdFraction = env.RegisterSetting("PROFILING_THRESHOLD_FRACTION", env.WithDefault("0.8"))
	memLimit                   = env.RegisterIntegerSetting("MEMORY_LIMIT_BYTES", 0)
	// Default place to put the heap dump is the /tmp directory because the container process has rights
	// to write to this directory without creating and mounting a PVC
	heapDumpDir = env.RegisterSetting("HEAP_DUMP_PARENT_DIR", env.WithDefault("/tmp"))
	// centralLabelSelector is a kubernetes label selector that is used to filter out Central instances
	// to be managed by this operator. If the selector is empty, all Central instances are managed.
	// see https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/#label-selectors
	centralLabelSelector = env.RegisterSetting(envCentralLabelSelector, env.WithDefault(""))
	// securedClusterLabelSelector is a kubernetes label selector that is used to filter out Secured Cluster
	// instances to be managed by this operator. If the selector is empty, all instances are managed.
	// see https://kubernetes.io/docs/concepts/overview/working-with-objects/labels/#label-selectors
	securedClusterLabelSelector = env.RegisterSetting(envSecuredClusterLabelSelector, env.WithDefault(""))
	// centralReconcilerEnabled enables registering central reconciler if set to true otherwise skips it
	centralReconcilerEnabled = env.RegisterBooleanSetting(envCentralReconcilerEnabled, true)
	// securedClusterReconcilerEnabled enables registering secured cluster reconciler if set to true otherwise skips it
	securedClusterReconcilerEnabled = env.RegisterBooleanSetting(envSecuredClusterReconcilerEnabled, true)
	// centralStatusControllerEnabled enables registering central status controller if set to true otherwise skips it
	centralStatusControllerEnabled = env.RegisterBooleanSetting(envCentralStatusControllerEnabled, true)
	// securedClusterStatusControllerEnabled enables registering secured-cluster status controller if set to true otherwise skips it
	securedClusterStatusControllerEnabled = env.RegisterBooleanSetting(envSecuredClusterStatusControllerEnabled, true)
	// forceOpenShiftTLSProfile, if set to true, causes the Operator to enforce the cluster-wide TLS profile
	// from apiserver.config.openshift.io/cluster regardless of the spec.tlsAdherence field. This is useful on clusters
	// where the field is not yet supported but TLS profile enforcement is desired.
	forceOpenShiftTLSProfile = env.RegisterBooleanSetting(envForceOpenShiftTLSProfile, false)
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(platform.AddToScheme(scheme))
	utilruntime.Must(consolev1.Install(scheme))
	utilruntime.Must(configv1.Install(scheme))
	//+kubebuilder:scaffold:scheme
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

type runtimeConfig struct {
	metricsAddr          string
	enableLeaderElection bool
	probeAddr            string
	enableHTTP2          bool
}

func run() error {
	var config runtimeConfig

	flag.StringVar(&config.metricsAddr, "metrics-bind-address", "0.0.0.0:8443", "The address the metric endpoint binds to.")
	flag.StringVar(&config.probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&config.enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&config.enableHTTP2, "enable-http2", false, "If HTTP/2 should be enabled for the metrics server.")

	opts := zap.Options{
		Development: !buildinfo.ReleaseBuild,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	zapLogger := zap.NewRaw(zap.UseFlagOptions(&opts))
	ctrl.SetLogger(zapr.NewLogger(zapLogger))
	setupLog := ctrl.Log.WithName("setup")
	restore, err := rawZap.RedirectStdLogAt(zapLogger, zapcore.DebugLevel)
	if err != nil {
		return errors.Wrap(err, "unable to redirect std log")
	}
	defer restore()

	return runWithLogger(setupLog, config)
}

func runWithLogger(setupLog logr.Logger, config runtimeConfig) error {
	setupLog.Info("Starting RHACS Operator", "version", version.GetMainVersion())

	clusterTLSProfile, tlsOpts, err := buildMetricsServerTLSOpts(setupLog, config.enableHTTP2)
	if err != nil {
		return err
	}

	req, err := labels.NewRequirement(
		commonLabels.CacheLabelKey,
		selection.In,
		commonLabels.CacheLabelValues,
	)
	if err != nil {
		return errors.Wrap(err, "unable to create cache label selector")
	}

	cacheLabelSelector := labels.NewSelector().Add(*req)
	mgr, err := ctrl.NewManager(utils.GetRHACSConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Metrics: server.Options{
			BindAddress:    config.metricsAddr,
			SecureServing:  true,
			FilterProvider: filters.WithAuthenticationAndAuthorization,
			TLSOpts:        tlsOpts,
		},
		Cache: cache.Options{
			// Limit caching of Secret and ConfigMaps to labeled
			// resources because those are usually the objects
			// with highest impact on memory consumption.
			ByObject: map[ctrlClient.Object]cache.ByObject{
				&coreV1.Secret{}: {
					Label: cacheLabelSelector,
				},
				&coreV1.ConfigMap{}: {
					Label: cacheLabelSelector,
				},
			},
		},
		HealthProbeBindAddress: config.probeAddr,
		LeaderElection:         config.enableLeaderElection,
		LeaderElectionID:       "bf7ea6a2.stackrox.io",
	})
	if err != nil {
		return errors.Wrap(err, "unable to create manager")
	}

	if enableProfiling.BooleanSetting() {
		thresholdS := profilingThresholdFraction.Setting()
		thresholdF, err := strconv.ParseFloat(thresholdS, 32)
		if err != nil {
			return errors.Wrapf(err, "unable to parse PROFILING_THRESHOLD set to '%s' as a float", thresholdS)
		}
		heapProfiler := profiling.NewHeapProfiler(thresholdF, uint64(memLimit.IntegerSetting()), heapDumpDir.Setting(), profiling.DefaultHeapProfilerBackoff)
		ctx, cancelProfiler := context.WithCancel(context.Background())
		go heapProfiler.DumpHeapOnThreshhold(ctx, time.Second)
		defer cancelProfiler()
	}

	centralLabelSelector := centralLabelSelector.Setting()
	if len(centralLabelSelector) > 0 {
		setupLog.Info("using Central label selector from environment variable "+envCentralLabelSelector, "selector", centralLabelSelector)
	}

	securedClusterLabelSelector := securedClusterLabelSelector.Setting()
	if len(securedClusterLabelSelector) > 0 {
		setupLog.Info("using Secured Cluster label selector from environment variable "+envSecuredClusterLabelSelector, "selector", securedClusterLabelSelector)
	}

	// The following comment marks the place where `operator-sdk` inserts new scaffolded code.
	//+kubebuilder:scaffold:builder

	operandTLSProfile := tlsprofile.ConvertProfile(clusterTLSProfile, forceOpenShiftTLSProfile.BooleanSetting())

	if centralReconcilerEnabled.BooleanSetting() {
		if err = centralReconciler.RegisterNewReconciler(mgr, centralLabelSelector, operandTLSProfile); err != nil {
			return errors.Wrap(err, "unable to set up Central reconciler")
		}

		// Register the Central status controller for real-time status updates.
		if centralStatusControllerEnabled.BooleanSetting() {
			statusReconciler := status.New[*platform.Central](mgr.GetClient(), "Central")
			if err = statusReconciler.SetupWithManager(mgr); err != nil {
				return errors.Wrap(err, "unable to set up Central status controller")
			}
		} else {
			setupLog.Info("skip registering central status controller because " + envCentralStatusControllerEnabled + "==false")
		}
	} else {
		setupLog.Info("skip registering central reconciler because " + envCentralReconcilerEnabled + "==false")
	}

	if securedClusterReconcilerEnabled.BooleanSetting() {
		if err = securedClusterReconciler.RegisterNewReconciler(mgr, securedClusterLabelSelector, operandTLSProfile); err != nil {
			return errors.Wrap(err, "unable to set up SecuredCluster reconciler")
		}

		// Register the SecuredCluster status controller for real-time status updates.
		if securedClusterStatusControllerEnabled.BooleanSetting() {
			statusReconciler := status.New[*platform.SecuredCluster](mgr.GetClient(), "SecuredCluster")
			if err = statusReconciler.SetupWithManager(mgr); err != nil {
				return errors.Wrap(err, "unable to set up SecuredCluster status controller")
			}
		} else {
			setupLog.Info("skip registering secured-cluster status controller because " + envSecuredClusterStatusControllerEnabled + "==false")
		}
	} else {
		setupLog.Info("skip registering secured cluster reconciler because " + envSecuredClusterReconcilerEnabled + "==false")
	}

	if err = mgr.Add(olmmonitor.NewMonitor(
		mgr.GetClient(),
		mgr.GetAPIReader(),
		mgr.GetEventRecorder("olm-security-monitor"),
		mgr.GetLogger().WithName("olm-monitor"),
		olmmonitor.DefaultCheckInterval,
	)); err != nil {
		return errors.Wrap(err, "unable to set up OLM security monitor")
	}

	if err = mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return errors.Wrap(err, "unable to set up health check")
	}
	if err = mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return errors.Wrap(err, "unable to set up readiness check")
	}

	// Wrap the signal handler context with a cancel so the TLS profile watcher
	// can trigger a graceful shutdown when the cluster TLS profile changes.
	ctx, cancel := context.WithCancel(ctrl.SetupSignalHandler())
	defer cancel()

	if err = tlsprofile.SetupTLSProfileWatcher(mgr, clusterTLSProfile, cancel); err != nil {
		return errors.Wrap(err, "unable to set up TLS profile watcher")
	}

	setupLog.Info("starting manager")
	if err = mgr.Start(ctx); err != nil {
		return errors.Wrap(err, "problem running manager")
	}
	return nil
}

// buildMetricsServerTLSOpts reads the cluster TLS profile and returns the
// TLS options for the Operator's metrics server along with the cluster profile
// for later use by the watcher and operand enricher.
func buildMetricsServerTLSOpts(setupLog logr.Logger, enableHTTP2 bool) (*tlsprofile.ClusterTLSProfile, []func(c *tls.Config), error) {
	bootstrapClient, err := ctrlClient.New(utils.GetRHACSConfigOrDie(), ctrlClient.Options{Scheme: scheme})
	if err != nil {
		return nil, nil, errors.Wrap(err, "unable to create bootstrap client for TLS profile")
	}

	// Use a longer timeout because a TLS profile change causes the OpenShift API server itself to restart,
	// so the kube API may be unavailable for an extended period right when we need to read it.
	fetchCtx, fetchCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer fetchCancel()
	clusterTLSProfile, err := tlsprofile.FetchProfile(fetchCtx, bootstrapClient)
	if err != nil {
		return nil, nil, errors.Wrap(err, "unable to fetch cluster TLS profile")
	}

	var tlsOpts []func(c *tls.Config)
	if clusterTLSProfile != nil {
		// Filter a copy: clusterTLSProfile must stay unfiltered for the TLS profile watcher.
		profileSpec := clusterTLSProfile.ProfileSpec
		profileSpec.Groups = tlsprofile.FIPSApprovedGroups(profileSpec.Groups, libgocrypto.IsFIPSEnabled())
		tlsConfigFn, unsupported, err := openshiftTLS.NewTLSConfigFromProfile(profileSpec)
		if err != nil {
			return nil, nil, errors.Wrap(err, "unable to build TLS config from cluster TLS profile")
		}
		if len(unsupported) > 0 {
			setupLog.Info("Some ciphers or groups from cluster TLS profile are not supported by Go, skipping them.", "unsupported", unsupported)
		}
		tlsOpts = append(tlsOpts, tlsConfigFn)
	}

	if !enableHTTP2 {
		// Mitigate CVE-2023-44487 by disabling HTTP2 and forcing HTTP/1.1 until
		// the Go standard library and golang.org/x/net are fully fixed.
		// See:
		// * https://github.com/kubernetes/kubernetes/pull/121120
		// * https://github.com/kubernetes/kubernetes/issues/121197
		// * https://github.com/golang/go/issues/63417#issuecomment-1758858612
		tlsOpts = append(tlsOpts, func(c *tls.Config) {
			c.NextProtos = []string{"http/1.1"}
		})
	}

	return clusterTLSProfile, tlsOpts, nil
}
