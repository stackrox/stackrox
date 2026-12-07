/*
Copyright 2024.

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

package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/pkg/errors"
	configstackroxiov1alpha1 "github.com/stackrox/rox/config-controller/api/v1alpha1"
	"github.com/stackrox/rox/config-controller/pkg/client"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/policyutils"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const (
	policyFinalizer = "securitypolicies.config.stackrox.io/finalizer"
)

var (
	log = logging.LoggerForModule()
)

// SecurityPolicyReconciler reconciles a SecurityPolicy object
type SecurityPolicyReconciler struct {
	K8sClient     ctrlClient.Client
	Scheme        *runtime.Scheme
	CentralClient client.CachedCentralClient
	apiReader     ctrlClient.Reader
}

//+kubebuilder:rbac:groups=config.stackrox.io,resources=policies,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=config.stackrox.io,resources=policies/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=config.stackrox.io,resources=policies/finalizers,verbs=update

func (r *SecurityPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log.Infof("Reconciling resource %q/%q", req.Namespace, req.Name)

	// Read persisted status so a retry sees a pending write even before the informer catches up.
	policyCR := &configstackroxiov1alpha1.SecurityPolicy{}
	if err := r.apiReader.Get(ctx, req.NamespacedName, policyCR); err != nil {
		if k8serr.IsNotFound(err) {
			// Must have been deleted
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, errors.Wrapf(err, "failed to get policy: namespace=%s, name=%s", req.Namespace, req.Name)
	}

	if ok, err := policyCR.Spec.IsValid(); !ok {
		return ctrl.Result{}, errors.Wrapf(err, "Invalid policy resource: namespace=%s, name=%s", req.Namespace, req.Name)
	}
	lastStatus := policyCR.Status.DeepCopy()

	if len(policyCR.Status.Conditions) == 0 {
		policyCR.Status.Conditions = configstackroxiov1alpha1.SecurityPolicyConditions{
			configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:               configstackroxiov1alpha1.CentralDataFresh,
				Message:            "",
				Status:             "False",
				LastTransitionTime: metav1.Now(),
			},
			configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:               configstackroxiov1alpha1.PolicyValidated,
				Message:            "",
				Status:             "False",
				LastTransitionTime: metav1.Now(),
			},
			configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:               configstackroxiov1alpha1.AcceptedByCentral,
				Message:            "",
				Status:             "False",
				LastTransitionTime: metav1.Now(),
			},
		}
	}

	if err := r.updateCentralCaches(ctx, policyCR, lastStatus, r.CentralClient.EnsureFresh); err != nil {
		return ctrl.Result{}, err
	}

	desiredState, err := policyCR.Spec.ToProtobuf(map[configstackroxiov1alpha1.CacheType]map[string]string{
		configstackroxiov1alpha1.Notifier: r.CentralClient.GetNotifiers(),
		configstackroxiov1alpha1.Cluster:  r.CentralClient.GetClusters(),
	})
	if err != nil {
		retErr := errorhelpers.NewErrorList("")
		retErr.AddError(err)
		// Persist the validation result along with the cache refresh condition.
		policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
			Type:    configstackroxiov1alpha1.PolicyValidated,
			Status:  "False",
			Message: fmt.Sprintf("Unable to convert given spec to protobuf: %v", err),
		})
		// Attempt to refresh central caches and add error to error list if there was a problem updating the status of the CR
		if refreshErr := r.updateCentralCaches(ctx, policyCR, lastStatus, r.CentralClient.FlushCache); refreshErr != nil {
			retErr.AddError(err)
		}
		return ctrl.Result{}, errors.Wrap(retErr.ToError(), "Failed to convert policy to protobuf")
	}

	// Ensure a finalizer is added to each policy custom resource if it is not being deleted
	if policyCR.ObjectMeta.DeletionTimestamp.IsZero() {
		// The policy is not being deleted, so if it does not have our finalizer,
		// then lets update the policy to add the finalizer. This is equivalent
		// to registering our finalizer in preparation for a future delete.
		if !controllerutil.ContainsFinalizer(policyCR, policyFinalizer) {
			controllerutil.AddFinalizer(policyCR, policyFinalizer)
			if err := r.K8sClient.Update(ctx, policyCR); err != nil {
				return ctrl.Result{},
					errors.Wrapf(err, "failed to add finalizer to policy %q", policyCR.GetName())
			}
		}
	} else {
		// The policy is being deleted since k8s set the deletion timestamp

		// finalizer is present, so lets handle the external dependency of deleting policy in central
		if controllerutil.ContainsFinalizer(policyCR, policyFinalizer) {
			// Only try to delete a policy from Central if the policy is active in Central
			if policyCR.Status.Conditions.IsAcceptedByCentral() && policyCR.Status.PolicyId != "" {
				if err := r.CentralClient.DeletePolicy(ctx, policyCR.Status.PolicyId); err != nil {
					// if we failed to delete the policy in central, return with error
					// so that reconciliation can be retried.
					return ctrl.Result{}, errors.Wrapf(err, "failed to delete policy %q", policyCR.GetName())
				}
			}

			// delete on central was successful, so remove our finalizer from the list and update the resource.
			controllerutil.RemoveFinalizer(policyCR, policyFinalizer)
			if err := r.K8sClient.Update(ctx, policyCR); err != nil {
				return ctrl.Result{},
					errors.Wrapf(err, "failed to remove finalizer from policy %q", policyCR.GetName())
			}
		}
		// Stop reconciliation as the policy has been deleted
		return ctrl.Result{}, nil
	}

	existingPolicy, exists, err := r.CentralClient.GetPolicy(ctx, desiredState.GetName())
	if err != nil {
		return ctrl.Result{}, errors.Wrap(err, "Failed to fetch policy")
	}

	// A missing policy or a rename uses the ID from status. New resources have no ID yet.
	if exists {
		desiredState.Id = existingPolicy.GetId()
	} else {
		desiredState.Id = policyCR.Status.PolicyId
	}

	if exists && existingPolicy.GetIsDefault() {
		retErr := errors.New(fmt.Sprintf("Failed to reconcile: existing default policy with the same name '%s' exists", desiredState.GetName()))
		policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
			Type:    configstackroxiov1alpha1.PolicyValidated,
			Status:  "False",
			Message: retErr.Error(),
		})
		if err := r.K8sClient.Status().Update(ctx, policyCR); err != nil {
			errMsg := fmt.Sprintf("error updating status for securitypolicy '%s'", policyCR.GetName())
			log.Debug(errMsg)
			return ctrl.Result{}, errors.Wrap(err, errMsg)
		}
		// We do not want this reconcile request to be requeued since it has a name collision
		// with an existing default policy hence return nil error.
		return ctrl.Result{}, nil
	}

	policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
		Type:    configstackroxiov1alpha1.PolicyValidated,
		Status:  "True",
		Message: "Policy successfully validated.",
	})
	if err := r.updateStatus(ctx, policyCR, lastStatus); err != nil {
		return ctrl.Result{}, err
	}

	accepted := policyCR.Status.Conditions.GetCondition(configstackroxiov1alpha1.AcceptedByCentral)
	if desiredState.GetId() != "" && exists && accepted != nil && accepted.Status == "True" &&
		policyCR.Status.PolicyId == existingPolicy.GetId() && policiesMatch(desiredState, existingPolicy) {
		log.Debugf("Skipping update for unchanged policy %q (ID: %q)", desiredState.GetName(), desiredState.GetId())
		return ctrl.Result{}, nil
	}

	// Central can persist a policy before propagation fails. Persist the retry marker before writing to Central.
	if accepted == nil || accepted.Status != "False" {
		pending := configstackroxiov1alpha1.SecurityPolicyCondition{
			Type:    configstackroxiov1alpha1.AcceptedByCentral,
			Status:  "False",
			Message: "Policy write pending.",
		}
		if accepted == nil {
			pending.LastTransitionTime = metav1.Now()
			policyCR.Status.Conditions = append(policyCR.Status.Conditions, pending)
		} else {
			policyCR.Status.Conditions.UpdateCondition(pending)
		}
		if err := r.updateStatus(ctx, policyCR, lastStatus); err != nil {
			return ctrl.Result{}, err
		}
	}

	// policy create or update flow
	var retErr error
	if desiredState.GetId() != "" {
		log.Debugf("Updating policy %q (ID: %q)", desiredState.GetName(), desiredState.GetId())
		if err := r.CentralClient.UpdatePolicy(ctx, desiredState); err != nil {
			retErr = errors.Wrap(err, fmt.Sprintf("Failed to update policy '%s'", desiredState.GetName()))
			policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:    configstackroxiov1alpha1.AcceptedByCentral,
				Status:  "False",
				Message: retErr.Error(),
			})
		} else {
			policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:    configstackroxiov1alpha1.AcceptedByCentral,
				Status:  "True",
				Message: "Policy was updated in Central.",
			})
			policyCR.Status.PolicyId = desiredState.GetId()
		}
	} else {
		log.Debugf("Creating policy with name %q", desiredState.GetName())
		if createdPolicy, err := r.CentralClient.CreatePolicy(ctx, desiredState); err != nil {
			retErr = errors.Wrap(err, fmt.Sprintf("Failed to create policy '%s'", desiredState.GetName()))
			policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:    configstackroxiov1alpha1.AcceptedByCentral,
				Status:  "False",
				Message: retErr.Error(),
			})
		} else {
			// Create was successful so persist the policy ID received from Central
			policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
				Type:    configstackroxiov1alpha1.AcceptedByCentral,
				Status:  "True",
				Message: "Policy was accepted by Central.",
			})
			policyCR.Status.PolicyId = createdPolicy.GetId()
		}
	}

	if retErr != nil {
		// Perhaps the cache is stale, ignore errors since this is best effort
		_ = r.CentralClient.FlushCache(ctx)
	}

	if err := r.updateStatus(ctx, policyCR, lastStatus); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, retErr
}

func policiesMatch(desired, stored *storage.Policy) bool {
	// GetPolicy substitutes this label when there are no category edges.
	if slices.Equal(stored.GetCategories(), []string{"Uncategorized"}) {
		return false
	}

	desired, stored = desired.CloneVT(), stored.CloneVT()
	desired.Name = strings.TrimSpace(desired.GetName())
	desired.EnforcementActions = slices.DeleteFunc(desired.GetEnforcementActions(), func(action storage.EnforcementAction) bool {
		// Match policyValidator.removeEnforcementsForMissingLifecycles on the write path.
		switch action {
		case storage.EnforcementAction_FAIL_BUILD_ENFORCEMENT:
			return !slices.Contains(desired.GetLifecycleStages(), storage.LifecycleStage_BUILD)
		case storage.EnforcementAction_KILL_POD_ENFORCEMENT, storage.EnforcementAction_FAIL_KUBE_REQUEST_ENFORCEMENT:
			return !slices.Contains(desired.GetLifecycleStages(), storage.LifecycleStage_RUNTIME)
		// The validator's map defaults to DEPLOY for known actions without an entry.
		case storage.EnforcementAction_SCALE_TO_ZERO_ENFORCEMENT, storage.EnforcementAction_UNSATISFIABLE_NODE_CONSTRAINT_ENFORCEMENT,
			storage.EnforcementAction_UNSET_ENFORCEMENT, storage.EnforcementAction_FAIL_DEPLOYMENT_CREATE_ENFORCEMENT,
			storage.EnforcementAction_FAIL_DEPLOYMENT_UPDATE_ENFORCEMENT:
			return !slices.Contains(desired.GetLifecycleStages(), storage.LifecycleStage_DEPLOY)
		default:
			return false
		}
	})
	// Central sorts lifecycle stages when filling its sort helpers and title-cases categories on write.
	policyutils.FillSortHelperFields(desired)
	titleCase := cases.Title(language.English, cases.NoLower)
	for i, category := range desired.GetCategories() {
		desired.Categories[i] = titleCase.String(category)
	}

	for _, policy := range []*storage.Policy{desired, stored} {
		policy.LastUpdated = nil
		policy.SORTName = ""
		policy.SORTLifecycleStage = ""
		policy.SORTEnforcement = false
		slices.Sort(policy.GetCategories())
		if proto.Equal(policy.GetEvaluationFilter(), &storage.EvaluationFilter{}) {
			policy.EvaluationFilter = nil
		}
	}
	return proto.Equal(desired, stored)
}

func (r *SecurityPolicyReconciler) updateCentralCaches(ctx context.Context, policyCR *configstackroxiov1alpha1.SecurityPolicy, lastStatus *configstackroxiov1alpha1.SecurityPolicyStatus, refreshFunc func(context.Context) error) error {
	if err := refreshFunc(ctx); err != nil {
		policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
			Type:    configstackroxiov1alpha1.CentralDataFresh,
			Status:  "False",
			Message: fmt.Sprintf("Unable to refresh Central caches: %v", err),
		})
	} else {
		policyCR.Status.Conditions.UpdateCondition(configstackroxiov1alpha1.SecurityPolicyCondition{
			Type:    configstackroxiov1alpha1.CentralDataFresh,
			Status:  "True",
			Message: "Central caches refreshed successfully.",
		})
	}
	return r.updateStatus(ctx, policyCR, lastStatus)
}

func (r *SecurityPolicyReconciler) updateStatus(ctx context.Context, policyCR *configstackroxiov1alpha1.SecurityPolicy, lastStatus *configstackroxiov1alpha1.SecurityPolicyStatus) error {
	if equality.Semantic.DeepEqual(*lastStatus, policyCR.Status) {
		return nil
	}
	if err := r.K8sClient.Status().Update(ctx, policyCR); err != nil {
		errMsg := fmt.Sprintf("Error updating status for SecurityPolicy '%s'", policyCR.GetName())
		log.Debug(errMsg)
		return errors.Wrap(err, errMsg)
	}
	policyCR.Status.DeepCopyInto(lastStatus)
	return nil
}

func getEventFilter() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
				e.ObjectOld.GetResourceVersion() == e.ObjectNew.GetResourceVersion()
		},
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *SecurityPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.apiReader = mgr.GetAPIReader()
	err := ctrl.NewControllerManagedBy(mgr).
		For(&configstackroxiov1alpha1.SecurityPolicy{}).
		WithEventFilter(getEventFilter()).
		Complete(r)

	if err != nil {
		return errors.Wrap(err, "Failed to set up reconciler")
	}
	return nil
}
