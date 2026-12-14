package reconciler

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/operator-framework/helm-operator-plugins/pkg/client"
	"github.com/operator-framework/helm-operator-plugins/pkg/reconciler"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/images/defaults"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// defaultMaxReleaseHistorySize is the default maximum size of the Helm release history. The value of 10 is chosen
	// as a value that should be large enough in practice to allow meaningful manual investigations/recoveries, but
	// small enough such that overall space consumption will not be a concern.
	defaultMaxReleaseHistorySize = 10

	// defaultMarkReleaseFailedAfter is the default time after which a release that is seemingly stuck in a
	// pending/locked state is marked failed.
	defaultMarkReleaseFailedAfter = 2 * time.Minute
)

var (
	maxReleaseHistorySizeSetting  = env.RegisterSetting("ROX_MAX_HELM_RELEASE_HISTORY")
	markReleaseFailedAfterSetting = env.RegisterSetting("ROX_MARK_RELEASE_FAILED_AFTER")
)

// SetupReconcilerWithManager creates and registers a new helm reconciler for the given pipeline to the given
// controller manager. Pre-extensions passed in extraOpts run after the pipeline's pre-extensions.
func SetupReconcilerWithManager(mgr ctrl.Manager, pipeline Pipeline, extraOpts ...reconciler.Option) error {
	chart, err := LoadChart(pipeline.ChartPrefix, defaults.GetImageFlavorFromEnv())
	if err != nil {
		return err
	}

	maxReleaseHistorySize := defaultMaxReleaseHistorySize
	if maxHistoryStr := strings.TrimSpace(maxReleaseHistorySizeSetting.Setting()); maxHistoryStr != "" {
		maxReleaseHistorySize, err = strconv.Atoi(maxHistoryStr)
		if err != nil {
			return errors.Wrapf(err, "invalid %s setting", maxReleaseHistorySizeSetting.EnvVar())
		}
	}

	markReleaseFailedAfter := defaultMarkReleaseFailedAfter
	if markReleaseFailedAfterStr := strings.TrimSpace(markReleaseFailedAfterSetting.Setting()); markReleaseFailedAfterStr != "" {
		markReleaseFailedAfter, err = time.ParseDuration(markReleaseFailedAfterStr)
		if err != nil {
			return errors.Wrapf(err, "invalid %s setting", markReleaseFailedAfterSetting.EnvVar())
		}
	}

	gvk := pipeline.GVK
	logger := ctrl.Log.WithName("controllers").WithName(gvk.Kind)

	actionConfigGetter, err := client.NewActionConfigGetter(mgr.GetConfig(), mgr.GetRESTMapper())
	if err != nil {
		return fmt.Errorf("creating action config getter: %w", err)
	}

	reconcilerOpts, err := pipeline.ReconcilerOptions(chart, HelmEnv{ActionConfigGetter: actionConfigGetter})
	if err != nil {
		return err
	}
	reconcilerOpts = append(reconcilerOpts,
		// TODO(ROX-7362): re-evaluate enabling depended watches
		reconciler.SkipDependentWatches(true),
		reconciler.WithMaxReleaseHistory(maxReleaseHistorySize),
		reconciler.WithMarkFailedAfter(markReleaseFailedAfter),
		reconciler.WithLog(logger),
	)
	reconcilerOpts = append(reconcilerOpts, extraOpts...)

	r, err := reconciler.New(reconcilerOpts...)
	if err != nil {
		return errors.Wrapf(err, "unable to create %s reconciler", gvk)
	}

	if err := r.SetupWithManager(mgr); err != nil {
		return errors.Wrapf(err, "unable to setup %s reconciler", gvk)
	}
	return nil
}

// HandleSiblings returns an event handler which generates reconcile requests for
// every (in our case typically one) resource of specified gvk, which resides in the same namespace as the
// observed resource of type T.
func HandleSiblings[T ctrlClient.Object](gvk schema.GroupVersionKind, manager ctrl.Manager) handler.TypedEventHandler[T, reconcile.Request] {
	return handler.TypedEnqueueRequestsFromMapFunc[T, reconcile.Request](func(ctx context.Context, object T) []reconcile.Request {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk)
		utils.ListSiblings(ctx, list, object, manager.GetClient())
		var ret []reconcile.Request
		for _, c := range list.Items {
			ret = append(ret, utils.RequestFor(&c)) // #nosec
		}
		return ret
	})
}
