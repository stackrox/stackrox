package admissionpolicy

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/stackrox/rox/operator/internal/utils"
	"github.com/stackrox/rox/pkg/env"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

const (
	// activationKey names an annotation on the ValidatingAdmissionPolicyBinding,
	// which tells the API server to enforce the ValidatingAdmissionPolicy.
	// The operator uses the annotation to verify that neither object was replaced
	// or had its spec changed, and to determine which operand CRs were created after
	// the recorded activation time and can skip the reconcile-time RBAC check.
	activationKey = "platform.stackrox.io/admission-policy-activation"

	// API servers may take time to enforce a policy after the operator writes
	// the policy and binding. admissionPolicyActivationDelay is a heuristic:
	// CRs created during this delay still go through the RBAC guard.
	admissionPolicyActivationDelay = 30 * time.Second
)

var (
	disabled = env.RegisterBooleanSetting("DISABLE_ADMISSION_POLICY", false)

	//go:embed rhacs-require-cluster-privileges.yaml
	manifest                      string
	desiredPolicy, desiredBinding = loadManifest()
)

func loadManifest() (*admissionv1.ValidatingAdmissionPolicy, *admissionv1.ValidatingAdmissionPolicyBinding) {
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), len(manifest))
	policy := &admissionv1.ValidatingAdmissionPolicy{}
	binding := &admissionv1.ValidatingAdmissionPolicyBinding{}
	for _, obj := range []ctrlClient.Object{policy, binding} {
		if err := decoder.Decode(obj); err != nil {
			panic(fmt.Errorf("decoding embedded RHACS admission policy: %w", err))
		}
	}
	return policy, binding
}

type policyReconciler struct {
	client ctrlClient.Client
	reader ctrlClient.Reader
}

// SetupWithManager registers the controller only when both v1 admission policy APIs are served.
func SetupWithManager(mgr ctrl.Manager) error {
	if disabled.BooleanSetting() {
		return nil
	}
	log := mgr.GetLogger().WithName("admission-policy")
	for _, obj := range []ctrlClient.Object{desiredPolicy, desiredBinding} {
		gvk := obj.GetObjectKind().GroupVersionKind()
		if _, err := mgr.GetRESTMapper().RESTMapping(gvk.GroupKind(), gvk.Version); err != nil {
			if meta.IsNoMatchError(err) {
				log.Info("Admission policy API unavailable; using the reconcile-time RBAC guard", "kind", gvk.String())
				return nil
			}
			return fmt.Errorf("discovering %s: %w", gvk, err)
		}
	}

	// Queue one reconcile at startup: if neither object exists yet, the watches emit no events.
	startup := make(chan event.GenericEvent, 1)
	startup <- event.GenericEvent{Object: desiredPolicy.DeepCopy()}
	enqueue := &handler.EnqueueRequestForObject{}
	return ctrl.NewControllerManagedBy(mgr).
		Named("rhacs-admission-policy").
		Watches(&admissionv1.ValidatingAdmissionPolicy{}, enqueue,
			builder.WithPredicates(&utils.ResourceWithNamePredicate[ctrlClient.Object]{Name: desiredPolicy.Name})).
		Watches(&admissionv1.ValidatingAdmissionPolicyBinding{}, enqueue,
			builder.WithPredicates(&utils.ResourceWithNamePredicate[ctrlClient.Object]{Name: desiredBinding.Name})).
		WatchesRawSource(source.Channel(startup, enqueue)).
		Complete(&policyReconciler{client: mgr.GetClient(), reader: mgr.GetAPIReader()})
}

func (r *policyReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, r.sync(ctx, time.Now)
}

func (r *policyReconciler) sync(ctx context.Context, now func() time.Time) error {
	policy, binding, err := read(ctx, r.reader)
	if err != nil {
		return err
	}
	if !policy.DeletionTimestamp.IsZero() || !binding.DeletionTimestamp.IsZero() {
		return nil
	}

	previousActivation := recordedActivation(binding)
	// The policy and binding may already have been installed manually. Count the
	// time they have already existed toward propagation only if neither spec has
	// changed since creation, including after we write the desired specs below.
	preExistingPolicyUnchanged := policy.Generation == 1 && binding.Generation == 1 &&
		!policy.CreationTimestamp.IsZero() && !binding.CreationTimestamp.IsZero()

	// Take over the existing policy and binding by name, including ones customers
	// applied from the KCS, by replacing their specs with the operator's manifest.
	policy.Spec = *desiredPolicy.Spec.DeepCopy()
	binding.Spec = *desiredBinding.Spec.DeepCopy()
	for _, obj := range []ctrlClient.Object{policy, binding} {
		if err := r.write(ctx, obj); err != nil {
			return fmt.Errorf("writing admission policy object %q: %w", obj.GetName(), err)
		}
	}
	if previousActivation.matches(policy, binding) {
		// Neither object was replaced and neither spec changed. Moving the activation
		// time forward would send CRs already covered by the policy through the RBAC check.
		return nil
	}
	propagationStart := now()
	if preExistingPolicyUnchanged && policy.Generation == 1 && binding.Generation == 1 {
		propagationStart = policy.CreationTimestamp.Time
		if binding.CreationTimestamp.Time.After(propagationStart) {
			propagationStart = binding.CreationTimestamp.Time
		}
	}
	// Record the server-returned generations only after both spec writes succeed.
	value, err := json.Marshal(activation{
		Policy:  revision(policy),
		Binding: revision(binding),
		After:   propagationStart.Add(admissionPolicyActivationDelay).UTC(),
	})
	if err != nil {
		return err
	}
	if binding.Annotations == nil {
		binding.Annotations = make(map[string]string)
	}
	binding.Annotations[activationKey] = string(value)
	return r.client.Update(ctx, binding)
}

func (r *policyReconciler) write(ctx context.Context, obj ctrlClient.Object) error {
	if obj.GetUID() == "" {
		return r.client.Create(ctx, obj)
	}
	// The API server applies defaults and skips persisting an unchanged object.
	return r.client.Update(ctx, obj)
}

type activation struct {
	Policy  string    `json:"policy"`
	Binding string    `json:"binding"`
	After   time.Time `json:"after"`
}

func recordedActivation(binding *admissionv1.ValidatingAdmissionPolicyBinding) activation {
	var checkpoint activation
	if err := json.Unmarshal([]byte(binding.Annotations[activationKey]), &checkpoint); err != nil {
		return activation{}
	}
	return checkpoint
}

func revision(obj ctrlClient.Object) string {
	return fmt.Sprintf("%s/%d", obj.GetUID(), obj.GetGeneration())
}

func (a activation) matches(policy, binding ctrlClient.Object) bool {
	return !a.After.IsZero() && policy.GetUID() != "" && binding.GetUID() != "" &&
		a.Policy == revision(policy) && a.Binding == revision(binding)
}

// ActivationTime returns the recorded time after which new CRs are considered protected.
// A zero time means there is no valid activation record for the live policy and binding.
func ActivationTime(ctx context.Context, reader ctrlClient.Reader) (time.Time, error) {
	if disabled.BooleanSetting() {
		return time.Time{}, nil
	}
	policy, binding, err := read(ctx, reader)
	if meta.IsNoMatchError(err) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	checkpoint := recordedActivation(binding)
	if !policy.DeletionTimestamp.IsZero() || !binding.DeletionTimestamp.IsZero() || !checkpoint.matches(policy, binding) {
		return time.Time{}, nil
	}
	return checkpoint.After, nil
}

func read(ctx context.Context, reader ctrlClient.Reader) (*admissionv1.ValidatingAdmissionPolicy, *admissionv1.ValidatingAdmissionPolicyBinding, error) {
	policy := &admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: desiredPolicy.Name}}
	binding := &admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: desiredBinding.Name}}
	for _, obj := range []ctrlClient.Object{policy, binding} {
		if err := reader.Get(ctx, ctrlClient.ObjectKeyFromObject(obj), obj); err != nil && !apierrors.IsNotFound(err) {
			return nil, nil, fmt.Errorf("reading admission policy object %q: %w", obj.GetName(), err)
		}
	}
	return policy, binding, nil
}
