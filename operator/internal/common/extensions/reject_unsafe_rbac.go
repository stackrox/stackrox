package extensions

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	"github.com/operator-framework/helm-operator-plugins/pkg/extensions"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/operator/internal/common"
	"github.com/stackrox/rox/operator/internal/common/admissionpolicy"
	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/env"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/events"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// envIgnoreUnsafeRBAC, if set to true, causes the operator to skip the check for unsafe RBAC.
	envIgnoreUnsafeRBAC = "IGNORE_UNSAFE_RBAC"
	// Field values for the tainted condition.
	taintedConditionType           = "Tainted"
	taintedConditionReason         = "UnsafeRBAC"
	taintedConditionMessage        = "The operator could not verify that RBAC was safe for this resource. " + unsafeRBACRecoveryInstructions
	unsafeRBACRecoveryInstructions = "Review this resource and correct unsafe RBAC before deleting and recreating it from a trusted manifest. " +
		"For background on the vulnerability, see https://access.redhat.com/security/vulnerabilities/RHSB-2026-022. " + rhacsRecoveryGuidance
	rhacsRecoveryGuidance = "For RHACS-specific instructions, see https://access.redhat.com/kb/7151037."

	// Event values for a taint condition cleared at the operator's administrator request.
	unsafeRBACIgnoredReason  = "UnsafeRBACIgnored"
	unsafeRBACIgnoredMessage = "The operator removed the Tainted condition because " + envIgnoreUnsafeRBAC + " is set to true, skipping the unsafe RBAC check."
)

var (
	ignoreUnsafeRBAC = env.RegisterBooleanSetting(envIgnoreUnsafeRBAC, false)
)

func RejectUnsafeRBAC(client ctrlClient.Reader, recorder events.EventRecorder, resource string) extensions.ReconcileExtension {
	if ignoreUnsafeRBAC.BooleanSetting() {
		return func(ctx context.Context, u *unstructured.Unstructured, statusUpdater func(extensions.UpdateStatusFunc), l logr.Logger) error {
			return clearTaint(recorder, u, l, statusUpdater)
		}
	}
	return func(ctx context.Context, u *unstructured.Unstructured, statusUpdater func(extensions.UpdateStatusFunc), l logr.Logger) error {
		return rejectUnsafeRBAC(ctx, client, recorder, u, l, resource, statusUpdater)
	}
}

// clearTaint removes a Tainted condition set by an earlier unsafe RBAC check,
// letting reconciliation of the resource resume.
func clearTaint(recorder events.EventRecorder, u *unstructured.Unstructured, logger logr.Logger, statusUpdater func(extensions.UpdateStatusFunc)) error {
	logger = logger.WithName("extension-clear-taint")

	// Let deletion proceed without a status update, mirroring the tainting flow.
	if u.GetDeletionTimestamp() != nil {
		return nil
	}

	if tainted, _ := isTainted(u); !tainted {
		return nil
	}

	logger.Info("Clearing Tainted condition")
	statusUpdater(utils.RemoveStatusCondition(taintedConditionType))
	recorder.Eventf(u, nil, corev1.EventTypeNormal, unsafeRBACIgnoredReason, "Reconcile", "%s", unsafeRBACIgnoredMessage)
	return nil
}

func rejectUnsafeRBAC(ctx context.Context, client ctrlClient.Reader, recorder events.EventRecorder, u *unstructured.Unstructured, logger logr.Logger, resource string, statusUpdater func(extensions.UpdateStatusFunc)) error {
	logger = logger.WithName("extension-reject-unsafe-rbac")

	// Let deletion proceed so the uninstall finalizer can be removed. Uninstalling cannot escalate privileges.
	if u.GetDeletionTimestamp() != nil {
		return nil
	}

	if tainted, message := isTainted(u); tainted {
		logger.Info("Tainted resource", "message", message)
		return reconcile.TerminalError(errors.Errorf("tainted resource: %s", message))
	}

	// We accept pre-existing instances:
	// - if they are legit, we should avoid breaking them
	// - if they are rogue, the milk is already spilt
	if common.CustomResourceAlreadyReconciled(u) {
		return nil
	}

	// Skip the RBAC check only if we can verify that the admission policy was
	// active when this CR was created. If either timestamp is missing or the CR
	// is too old, check RBAC below. If the policy lookup fails, return the error
	// so reconciliation retries without tainting the CR.
	var activationTime time.Time
	created := u.GetCreationTimestamp()
	if !created.IsZero() {
		var err error
		activationTime, err = admissionpolicy.ActivationTime(ctx, client)
		if err != nil {
			return errors.Wrap(err, "could not verify RHACS admission policy")
		}
		if !activationTime.IsZero() && created.Time.After(activationTime) {
			return nil
		}
	}

	unsafe, err := common.FindUnsafeRBAC(ctx, client, resource)
	if err == nil && unsafe {
		err = errors.New("default edit or admin ClusterRole allows creating " + resource)
	}
	if err != nil {
		// Covers both transient lookup errors and evidence of unsafe RBAC.
		logger.Info("Unsafe RBAC check failed", "error", err)
		message := taintedConditionMessage
		errorContext := "unsafe RBAC check failed. " + unsafeRBACRecoveryInstructions
		if !activationTime.IsZero() {
			message = fmt.Sprintf("The operator stopped this deployment because it couldn't verify that the account "+
				"that created this resource had the required cluster-wide permissions. "+
				"Delete and recreate the resource from a trusted manifest after %s. "+rhacsRecoveryGuidance, activationTime.Format(time.RFC3339Nano))
			errorContext = message
		}
		statusUpdater(utils.UpdateStatusCondition(
			taintedConditionType,
			metav1.ConditionTrue,
			taintedConditionReason,
			message))
		recorder.Eventf(u, nil, corev1.EventTypeWarning, taintedConditionReason, "Reconcile", "%s", message)
		return errors.Wrap(err, errorContext)
	}

	return nil
}

func isTainted(u *unstructured.Unstructured) (bool, string) {
	if u == nil {
		return false, ""
	}
	status, ok := u.Object["status"].(map[string]interface{})
	if !ok {
		return false, ""
	}
	conditions, ok := status["conditions"].([]interface{})
	if !ok {
		return false, ""
	}
	for _, condition := range conditions {
		condMap, ok := condition.(map[string]interface{})
		if !ok {
			continue
		}
		cType, ok := condMap["type"].(string)
		if !ok || cType != taintedConditionType {
			continue
		}
		cStatus, ok := condMap["status"].(string)
		if !ok || cStatus != string(metav1.ConditionTrue) {
			continue
		}
		cReason, ok := condMap["reason"].(string)
		if !ok || cReason != taintedConditionReason {
			continue
		}
		message, ok := condMap["message"].(string)
		if !ok || message == "" {
			message = taintedConditionMessage
		}
		return true, message
	}
	return false, ""
}
