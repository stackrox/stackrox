package admissionpolicy

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestPolicyLifecycle(t *testing.T) {
	client := testClient(t)
	r := policyReconciler{client: client, reader: client}
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	clock := func() time.Time { return now }
	actual := func() (*admissionv1.ValidatingAdmissionPolicy, *admissionv1.ValidatingAdmissionPolicyBinding) {
		policy, binding, err := read(ctx, client)
		require.NoError(t, err)
		return policy, binding
	}
	assertProtected := func(created time.Time, want bool) {
		activationTime, err := ActivationTime(ctx, client)
		require.NoError(t, err)
		require.Equal(t, want, !activationTime.IsZero() && created.After(activationTime))
	}

	require.NoError(t, r.sync(ctx, clock))
	policy, binding := actual()
	require.NotEmpty(t, policy.UID)
	require.NotEmpty(t, binding.UID)
	require.NotNil(t, policy.Spec.MatchConstraints.MatchPolicy, "API default applied")
	require.Equal(t, bindingSpecActions(), binding.Spec.ValidationActions)
	require.NoError(t, r.sync(ctx, func() time.Time { return now.Add(time.Minute) }))
	samePolicy, sameBinding := actual()
	require.Equal(t, policy.ResourceVersion, samePolicy.ResourceVersion)
	require.Equal(t, binding.ResourceVersion, sameBinding.ResourceVersion)

	for name, tc := range map[string]struct {
		created time.Time
		want    bool
	}{
		"before activation":   {created: now},
		"activation boundary": {created: now.Add(admissionPolicyActivationDelay)},
		"after activation":    {created: now.Add(admissionPolicyActivationDelay + time.Second), want: true},
	} {
		t.Run(name, func(t *testing.T) {
			assertProtected(tc.created, tc.want)
		})
	}

	// A spec edit invalidates the checkpoint, and repairing it restarts the propagation delay.
	binding.Spec.ValidationActions = []admissionv1.ValidationAction{admissionv1.Audit}
	require.NoError(t, client.Update(ctx, binding))
	now = now.Add(5 * time.Minute)
	assertProtected(now, false)
	require.NoError(t, r.sync(ctx, clock))
	_, binding = actual()
	require.Equal(t, bindingSpecActions(), binding.Spec.ValidationActions)
	assertProtected(now, false)
	assertProtected(now.Add(admissionPolicyActivationDelay+time.Second), true)

	// A policy edit also invalidates the checkpoint on the binding.
	policy, _ = actual()
	failurePolicy := admissionv1.Ignore
	policy.Spec.FailurePolicy = &failurePolicy
	require.NoError(t, client.Update(ctx, policy))
	now = now.Add(5 * time.Minute)
	assertProtected(now, false)
	require.NoError(t, r.sync(ctx, clock))
	policy, binding = actual()
	require.Equal(t, desiredPolicy.Spec.FailurePolicy, policy.Spec.FailurePolicy)
	assertProtected(now, false)

	uid := binding.UID
	require.NoError(t, client.Delete(ctx, binding))
	now = now.Add(5 * time.Minute)
	assertProtected(now, false)
	require.NoError(t, r.sync(ctx, clock))
	_, binding = actual()
	require.NotEqual(t, uid, binding.UID)
	assertProtected(now, false)
	assertProtected(now.Add(admissionPolicyActivationDelay+time.Second), true)

	t.Setenv("DISABLE_ADMISSION_POLICY", "true")
	assertProtected(now.Add(admissionPolicyActivationDelay+time.Second), false)
}

func TestPolicyTakeover(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	for name, tc := range map[string]struct {
		bindingCreated   time.Time
		drifted          bool
		previouslyEdited bool
		wantStart        time.Time
	}{
		"long-standing matching policy":  {bindingCreated: now.Add(-time.Hour), wantStart: now.Add(-time.Hour)},
		"recent matching policy":         {bindingCreated: now.Add(-time.Second), wantStart: now.Add(-time.Second)},
		"policy and binding repaired":    {bindingCreated: now.Add(-time.Hour), drifted: true, wantStart: now},
		"matching but previously edited": {bindingCreated: now.Add(-time.Hour), previouslyEdited: true, wantStart: now},
	} {
		t.Run(name, func(t *testing.T) {
			policy := desiredPolicy.DeepCopy()
			policy.CreationTimestamp = metav1.NewTime(now.Add(-2 * time.Hour))
			binding := desiredBinding.DeepCopy()
			binding.CreationTimestamp = metav1.NewTime(tc.bindingCreated)
			if tc.drifted {
				policy.Spec.Validations[0].Expression += " || request.userInfo.username == 'gitops'"
				binding.Spec.ValidationActions = []admissionv1.ValidationAction{admissionv1.Audit}
			}
			client := testClient(t)
			require.NoError(t, client.Create(ctx, policy))
			require.NoError(t, client.Create(ctx, binding))
			if tc.previouslyEdited {
				binding.Spec.ValidationActions = []admissionv1.ValidationAction{admissionv1.Audit}
				require.NoError(t, client.Update(ctx, binding))
				binding.Spec = *desiredBinding.Spec.DeepCopy()
				require.NoError(t, client.Update(ctx, binding))
			}
			r := policyReconciler{client: client, reader: client}
			require.NoError(t, r.sync(ctx, func() time.Time { return now }))
			policy, binding, err := read(ctx, client)
			require.NoError(t, err)
			require.Equal(t, desiredPolicy.Spec.Validations, policy.Spec.Validations)
			require.Equal(t, bindingSpecActions(), binding.Spec.ValidationActions)
			activationTime, err := ActivationTime(ctx, client)
			require.NoError(t, err)
			require.Equal(t, tc.wantStart.Add(admissionPolicyActivationDelay), activationTime)
		})
	}
}

func bindingSpecActions() []admissionv1.ValidationAction {
	return []admissionv1.ValidationAction{admissionv1.Deny, admissionv1.Audit}
}

func testClient(t *testing.T) ctrlClient.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, admissionv1.AddToScheme(scheme))
	var nextUID int
	return fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, client ctrlClient.WithWatch, obj ctrlClient.Object, opts ...ctrlClient.CreateOption) error {
			nextUID++
			obj.SetUID(types.UID(strconv.Itoa(nextUID)))
			obj.SetGeneration(1)
			defaultPolicy(obj)
			return client.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, client ctrlClient.WithWatch, obj ctrlClient.Object, opts ...ctrlClient.UpdateOption) error {
			previous := obj.DeepCopyObject().(ctrlClient.Object)
			if err := client.Get(ctx, ctrlClient.ObjectKeyFromObject(obj), previous); err != nil {
				return err
			}
			defaultPolicy(obj)
			switch obj := obj.(type) {
			case *admissionv1.ValidatingAdmissionPolicy:
				if !equality.Semantic.DeepEqual(obj.Spec, previous.(*admissionv1.ValidatingAdmissionPolicy).Spec) {
					obj.Generation++
				}
			case *admissionv1.ValidatingAdmissionPolicyBinding:
				if !equality.Semantic.DeepEqual(obj.Spec, previous.(*admissionv1.ValidatingAdmissionPolicyBinding).Spec) {
					obj.Generation++
				}
			}
			// The fake client does not implement the API server's no-op updates.
			if equality.Semantic.DeepEqual(obj, previous) {
				return nil
			}
			return client.Update(ctx, obj, opts...)
		},
	}).Build()
}

func defaultPolicy(obj ctrlClient.Object) {
	if policy, ok := obj.(*admissionv1.ValidatingAdmissionPolicy); ok && policy.Spec.MatchConstraints.MatchPolicy == nil {
		equivalent := admissionv1.Equivalent
		policy.Spec.MatchConstraints.MatchPolicy = &equivalent
	}
}

type noMatchReader struct{ ctrlClient.Reader }

func (noMatchReader) Get(context.Context, ctrlClient.ObjectKey, ctrlClient.Object, ...ctrlClient.GetOption) error {
	return &meta.NoKindMatchError{}
}

func TestActivationTimeWithoutPolicyAPI(t *testing.T) {
	activationTime, err := ActivationTime(t.Context(), noMatchReader{})
	require.NoError(t, err)
	require.True(t, activationTime.IsZero())
}

type discoveryOnlyManager struct {
	ctrl.Manager
	mapper meta.RESTMapper
}

func (m discoveryOnlyManager) GetRESTMapper() meta.RESTMapper { return m.mapper }
func (discoveryOnlyManager) GetLogger() logr.Logger           { return logr.Discard() }

func TestSetupSkipsUnsupportedCluster(t *testing.T) {
	for name, kinds := range map[string][]string{
		"neither API served": nil,
		"only policy served": {"ValidatingAdmissionPolicy"},
	} {
		t.Run(name, func(t *testing.T) {
			mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{admissionv1.SchemeGroupVersion})
			for _, kind := range kinds {
				mapper.Add(admissionv1.SchemeGroupVersion.WithKind(kind), meta.RESTScopeRoot)
			}
			// Any attempt to register a controller would call the unimplemented manager methods.
			require.NoError(t, SetupWithManager(discoveryOnlyManager{mapper: mapper}))
		})
	}
}
