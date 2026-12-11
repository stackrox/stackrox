package extensions

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	commonExtensions "github.com/stackrox/rox/operator/internal/common/extensions"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/env"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

var allowMultipleSecuredClusters = env.RegisterBooleanSetting("ALLOW_MULTIPLE_SECURED_CLUSTERS", false)

// VerifySingletonSecuredCluster returns a pre-extension that rejects a new SecuredCluster CR
// when any other SecuredCluster already exists in the cluster. It runs before Helm rendering
// and OverlayPostRenderer so spec.overlays cannot bypass cluster-scoped resource collisions.
func VerifySingletonSecuredCluster(direct ctrlClient.Reader, recorder events.EventRecorder) extensions.ReconcileExtension {
	return func(ctx context.Context, u *unstructured.Unstructured, statusUpdater func(extensions.UpdateStatusFunc), logger logr.Logger) error {
		logger = logger.WithName("extension-singleton-check")
		if u.GroupVersionKind() != platform.SecuredClusterGVK {
			logger.Error(errUnexpectedGVK, "GVK mismatch", "expectedGVK", platform.SecuredClusterGVK, "actualGVK", u.GroupVersionKind())
			return errUnexpectedGVK
		}
		if u.GetDeletionTimestamp() != nil || common.CustomResourceAlreadyReconciled(u) {
			return nil
		}
		if allowMultipleSecuredClusters.BooleanSetting() {
			clearSingletonViolation(u, statusUpdater)
			return nil
		}

		list := &platform.SecuredClusterList{}
		if err := direct.List(ctx, list); err != nil {
			return errors.Wrap(err, "listing SecuredCluster resources for singleton check")
		}

		var conflicts []string
		for i := range list.Items {
			item := &list.Items[i]
			if (u.GetUID() != "" && item.GetUID() != "" && u.GetUID() == item.GetUID()) ||
				((u.GetUID() == "" || item.GetUID() == "") && u.GetNamespace() == item.GetNamespace() && u.GetName() == item.GetName()) {
				continue
			}
			if !preemptsUnreconciled(item, u) {
				continue
			}
			conflicts = append(conflicts, fmt.Sprintf("%s/%s", item.GetNamespace(), item.GetName()))
		}

		if len(conflicts) == 0 {
			clearSingletonViolation(u, statusUpdater)
			return nil
		}

		slices.Sort(conflicts)
		msg := fmt.Sprintf(
			"Multiple SecuredCluster resources are not allowed in the same cluster; existing SecuredCluster(s): %s. "+
				"Delete this duplicate SecuredCluster or set ALLOW_MULTIPLE_SECURED_CLUSTERS=true on the RHACS Operator Deployment.",
			strings.Join(conflicts, ", "),
		)
		statusUpdater(utils.UpdateStatusCondition(
			string(platform.ConditionSingletonViolation),
			metav1.ConditionTrue,
			string(platform.ReasonMultipleSecuredClustersNotAllowed),
			msg,
		))
		if recorder != nil {
			recorder.Eventf(u, nil, corev1.EventTypeWarning, string(platform.ReasonMultipleSecuredClustersNotAllowed), "Reconcile", "%s", msg)
		}
		logger.Error(errors.New("multiple SecuredCluster resources detected"),
			"Refusing to reconcile duplicate SecuredCluster",
			"namespace", u.GetNamespace(), "name", u.GetName(), "existingSecuredClusters", conflicts,
		)
		return errors.New(msg)
	}
}

// preemptsUnreconciled reports whether other holds priority over unreconciled CR u.
// Any already-reconciled SecuredCluster always wins; when only unreconciled SecuredClusters
// exist, the earliest eligible CR wins (breaking same-second ties by namespace/name) so a
// later duplicate cannot deadlock an earlier install retrying its initial reconcile.
func preemptsUnreconciled(other *platform.SecuredCluster, u *unstructured.Unstructured) bool {
	if other.Status.ProductVersion != "" {
		return true
	}
	if other.DeletionTimestamp != nil {
		return false
	}
	if !commonExtensions.IsUnsafeRBACIgnored() {
		if cond := other.GetCondition(platform.ConditionTainted); cond != nil &&
			cond.Status == platform.StatusTrue && cond.Reason == platform.ReasonUnsafeRBAC {
			return false
		}
	}
	uCreated := u.GetCreationTimestamp().Time
	otherCreated := other.CreationTimestamp.Time
	if !otherCreated.Equal(uCreated) {
		return otherCreated.Before(uCreated)
	}
	return cmp.Or(
		strings.Compare(other.Namespace, u.GetNamespace()),
		strings.Compare(other.Name, u.GetName()),
	) < 0
}

func clearSingletonViolation(u *unstructured.Unstructured, statusUpdater func(extensions.UpdateStatusFunc)) {
	if cond := utils.FindStatusCondition(u.Object, string(platform.ConditionSingletonViolation)); cond != nil && cond.Status == metav1.ConditionTrue {
		statusUpdater(utils.UpdateStatusCondition(
			string(platform.ConditionSingletonViolation),
			metav1.ConditionFalse,
			"SingletonSatisfied",
			"No conflicting SecuredCluster resources found",
		))
	}
}
