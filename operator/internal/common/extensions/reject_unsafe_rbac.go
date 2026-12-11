package extensions

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/env"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var ignoreUnsafeRBAC = env.RegisterBooleanSetting("IGNORE_UNSAFE_RBAC", false)

// IsUnsafeRBACIgnored reports whether IGNORE_UNSAFE_RBAC=true is configured.
func IsUnsafeRBACIgnored() bool {
	return ignoreUnsafeRBAC.BooleanSetting()
}

// RejectUnsafeRBACExtension returns a pre-extension that refuses reconciliation of brand-new
// Central or SecuredCluster CRs when OLMv0 role aggregation labels are active for resource.
// Rejected CRs are stamped with ConditionTainted=True in status so they cannot auto-reconcile
// after role aggregation is later disabled (blocking the upgrade-race exploit).
func RejectUnsafeRBACExtension(direct ctrlClient.Reader, recorder events.EventRecorder, resource string) extensions.ReconcileExtension {
	return func(ctx context.Context, u *unstructured.Unstructured, statusUpdater func(extensions.UpdateStatusFunc), logger logr.Logger) error {
		logger = logger.WithName("extension-reject-unsafe-rbac")

		// Always allow deletion so helm-operator can remove the uninstall finalizer.
		if u.GetDeletionTimestamp() != nil {
			return nil
		}

		if ignoreUnsafeRBAC.BooleanSetting() {
			logger.Info("Skipping unsafe OLMv0 RBAC check because IGNORE_UNSAFE_RBAC=true",
				"resource", resource, "namespace", u.GetNamespace(), "name", u.GetName())
			return nil
		}

		if cond := utils.FindStatusCondition(u.Object, string(platform.ConditionTainted)); cond != nil &&
			cond.Status == metav1.ConditionTrue && cond.Reason == string(platform.ReasonUnsafeRBAC) {
			msg := cond.Message
			if msg == "" {
				msg = fmt.Sprintf(
					"Resource %s/%s is tainted due to unsafe OLMv0 role aggregation (%s). Delete and recreate this resource after disabling OLMv0 role aggregation.",
					u.GetNamespace(), u.GetName(), platform.ReasonUnsafeRBAC,
				)
			}
			return reconcile.TerminalError(errors.New(msg))
		}

		// Never disrupt pre-existing reconciled deployments.
		if common.CustomResourceAlreadyReconciled(u) {
			return nil
		}

		report, err := common.DetectUnsafeOLMRoleAggregation(ctx, direct)
		if err != nil {
			// Fail closed without permanently tainting on transient API failures.
			return errors.Wrap(err, "checking OLMv0 role aggregation status")
		}

		offending := report[resource]
		if len(offending) == 0 {
			return nil
		}

		msg := fmt.Sprintf(
			"OLMv0 role aggregation is enabled for %s.%s (ClusterRole(s): %s). "+
				"Disable role aggregation via OLMConfig.spec.features.roleAggregation.disable: true (CVE-2026-133354), "+
				"then delete and recreate this resource—or set IGNORE_UNSAFE_RBAC=true on the RHACS Operator Deployment if intentionally proceeding on an unpatched cluster.",
			resource, platform.GroupVersion.Group, strings.Join(offending, ", "),
		)

		statusUpdater(utils.UpdateStatusCondition(
			string(platform.ConditionTainted),
			metav1.ConditionTrue,
			string(platform.ReasonUnsafeRBAC),
			msg,
		))
		if recorder != nil {
			recorder.Eventf(u, nil, corev1.EventTypeWarning, string(platform.ReasonUnsafeRBAC), "Reconcile", "%s", msg)
		}
		logger.Error(errors.New("unsafe OLMv0 role aggregation active"),
			"Refusing and tainting new custom resource",
			"resource", resource, "namespace", u.GetNamespace(), "name", u.GetName(), "offendingClusterRoles", offending,
		)
		// Return a retryable error on the fresh-taint pass so a failed status write is retried;
		// once ConditionTainted is persisted, the next pass hits the already-tainted TerminalError return above.
		return errors.New(msg)
	}
}
