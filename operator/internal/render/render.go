// Package render runs the operator's rendering flow offline: it performs a single reconciliation of a CR, using the
// production reconciler and pipeline (see reconciler.Pipeline), against a fake cluster, and returns the objects that
// the operator would create, instead of applying them.
//
// It is intended for tests, see crtest.go.
package render

import (
	"context"
	"strings"

	"github.com/go-logr/logr"
	consolev1 "github.com/openshift/api/console/v1"
	helmClient "github.com/operator-framework/helm-operator-plugins/pkg/client"
	pkgReconciler "github.com/operator-framework/helm-operator-plugins/pkg/reconciler"
	"github.com/operator-framework/helm-operator-plugins/pkg/values"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/image"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/common"
	"github.com/stackrox/rox/operator/internal/reconciler"
	"github.com/stackrox/rox/operator/internal/tlsprofile"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/sync"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sRuntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	// crUID is the UID assigned to the CR under test, unless it has one.
	crUID = types.UID("00000000-0000-0000-0000-000000000001")
)

// PipelineFactory constructs the pipeline for a CR kind, e.g. the NewPipeline function of the Central reconciler.
type PipelineFactory func(deps reconciler.PipelineDeps) reconciler.Pipeline

// Options configure an offline render.
type Options struct {
	// Flavor is the image flavor the chart is instantiated with.
	Flavor defaults.ImageFlavor
	// KubeVersion is the Kubernetes version of the cluster (e.g., `v1.31.0`). Defaults to Helm's default.
	KubeVersion string
	// APIVersions are the API versions discoverable in the cluster. If nil, Helm's default is used.
	APIVersions []string
	// Objects are objects that exist in the cluster before the reconciliation.
	Objects []*unstructured.Unstructured
	// ProxyEnv are the proxy environment variables of the operator.
	ProxyEnv map[string]string
	// TLSProfile is the TLS profile of the operator.
	TLSProfile *tlsprofile.TLSProfile
}

// Result is the result of an offline render.
type Result struct {
	// Objects are the objects the operator would create: the objects of the Helm release (including hooks), and
	// the objects created by pre-extensions (e.g., generated secrets).
	Objects []*unstructured.Unstructured
	// CR is the custom resource after the reconciliation, including status.
	CR *unstructured.Unstructured
	// ReleaseObjects are the objects of the Helm release (including hooks), a subset of Objects.
	ReleaseObjects []*unstructured.Unstructured
	// CreatedObjects are the objects created by pre-extensions, a subset of Objects. Passing them as existing
	// objects to another render makes the extensions reuse them (e.g., generated certificates).
	CreatedObjects []*unstructured.Unstructured
}

// extensionObjectKinds are the kinds of objects that pre-extensions create directly, i.e. not via Helm.
var extensionObjectKinds = []schema.GroupVersionKind{
	corev1.SchemeGroupVersion.WithKind("Secret"),
	corev1.SchemeGroupVersion.WithKind("ConfigMap"),
	corev1.SchemeGroupVersion.WithKind("PersistentVolumeClaim"),
}

type chartKey struct {
	prefix image.ChartPrefix
	flavor defaults.ImageFlavor
}

var chartCache sync.Map // chartKey -> *chart.Chart

func loadChart(prefix image.ChartPrefix, flavor defaults.ImageFlavor) (*chart.Chart, error) {
	key := chartKey{prefix: prefix, flavor: flavor}
	if chrt, ok := chartCache.Load(key); ok {
		return chrt.(*chart.Chart), nil
	}
	chrt, err := reconciler.LoadChart(prefix, flavor)
	if err != nil {
		return nil, err
	}
	actual, _ := chartCache.LoadOrStore(key, chrt)
	return actual.(*chart.Chart), nil
}

// Render performs a single reconciliation of the given CR with the pipeline constructed by newPipeline, against a
// fake cluster containing opts.Objects, and returns the objects the operator would create.
//
// The CR is admitted like the API server would: unknown fields are rejected and CRD defaults are applied. Helm
// renders the release in a client-side dry run, with all post-renderers applied.
func Render(ctx context.Context, newPipeline PipelineFactory, cr *unstructured.Unstructured, opts Options) (*Result, error) {
	cr = cr.DeepCopy()
	if cr.GetNamespace() == "" {
		return nil, errors.New("CR has no namespace")
	}
	if cr.GetUID() == "" {
		cr.SetUID(crUID)
	}

	crdSchemas, err := getOperatorCRDSchemas()
	if err != nil {
		return nil, errors.Wrap(err, "loading CRD schemas")
	}
	if err := crdSchemas.admit(cr); err != nil {
		return nil, err
	}

	capabilities, err := newCapabilities(opts.KubeVersion, opts.APIVersions)
	if err != nil {
		return nil, err
	}

	scheme, err := newScheme()
	if err != nil {
		return nil, err
	}
	initialObjects := make([]ctrlClient.Object, 0, len(opts.Objects)+1)
	initialObjects = append(initialObjects, cr)
	for _, obj := range opts.Objects {
		initialObjects = append(initialObjects, obj.DeepCopy())
	}
	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(initialObjects...).
		WithStatusSubresource(&platform.Central{}, &platform.SecuredCluster{}).
		WithInterceptorFuncs(apiAvailabilityInterceptor(scheme, capabilities.APIVersions)).
		Build()

	pipeline := newPipeline(reconciler.PipelineDeps{
		Client:        fakeClient,
		APIReader:     fakeClient,
		EventRecorder: events.NewFakeRecorder(100),
		Logger:        logr.Discard(),
		ProxyEnv:      opts.ProxyEnv,
		TLSProfile:    opts.TLSProfile,
	})
	if pipeline.GVK != cr.GroupVersionKind() {
		return nil, errors.Errorf("pipeline is for %s, but CR is a %s", pipeline.GVK, cr.GroupVersionKind())
	}

	chrt, err := loadChart(pipeline.ChartPrefix, opts.Flavor)
	if err != nil {
		return nil, errors.Wrap(err, "loading chart")
	}

	var capturingGetter *capturingActionClientGetter
	reconcilerOpts, err := pipeline.ReconcilerOptions(chrt, reconciler.HelmEnv{
		ActionConfigGetter:             offlineActionConfigGetter{capabilities: capabilities},
		ExtraActionClientGetterOptions: []helmClient.ActionClientGetterOption{helmClient.AppendInstallOptions(dryRunInstall)},
		WrapActionClientGetter: func(getter helmClient.ActionClientGetter) helmClient.ActionClientGetter {
			capturingGetter = &capturingActionClientGetter{ActionClientGetter: getter}
			return capturingGetter
		},
	})
	if err != nil {
		return nil, err
	}
	reconcilerOpts = append(reconcilerOpts,
		// Defaults that the reconciler would otherwise obtain from the controller manager.
		pkgReconciler.WithClient(fakeClient),
		pkgReconciler.WithEventRecorder(record.NewFakeRecorder(100)),
		pkgReconciler.WithLog(logr.Discard()),
		pkgReconciler.WithValueMapper(values.MapperFunc(func(v chartutil.Values) chartutil.Values { return v })),
	)
	r, err := pkgReconciler.New(reconcilerOpts...)
	if err != nil {
		return nil, errors.Wrap(err, "creating reconciler")
	}

	if err := reconcileUntilDone(ctx, r, ctrlClient.ObjectKeyFromObject(cr)); err != nil {
		return nil, err
	}
	if capturingGetter.release == nil {
		return nil, errors.New("reconciliation did not install a release")
	}

	objs, err := releaseObjects(capturingGetter.release)
	if err != nil {
		return nil, err
	}
	for _, obj := range objs {
		// Hooks are not post-rendered, and hence their namespace isn't defaulted. Helm defaults it when applying them.
		if obj.GetNamespace() == "" && !isClusterScoped(obj) {
			obj.SetNamespace(cr.GetNamespace())
		}
	}

	extensionObjs, err := extensionCreatedObjects(ctx, fakeClient, cr.GetNamespace(), opts.Objects)
	if err != nil {
		return nil, err
	}
	releaseObjs := objs
	objs = append(append([]*unstructured.Unstructured{}, releaseObjs...), extensionObjs...)

	resultCR := &unstructured.Unstructured{}
	resultCR.SetGroupVersionKind(cr.GroupVersionKind())
	if err := fakeClient.Get(ctx, ctrlClient.ObjectKeyFromObject(cr), resultCR); err != nil {
		return nil, errors.Wrap(err, "retrieving CR after reconciliation")
	}

	return &Result{Objects: objs, CR: resultCR, ReleaseObjects: releaseObjs, CreatedObjects: extensionObjs}, nil
}

// maxReconcileAttempts bounds the number of reconciliations performed for a single render.
const maxReconcileAttempts = 5

// reconcileUntilDone reconciles the CR with the given key. Like the controller manager, it reconciles again when a
// reconciliation was deferred (e.g., because feature defaults were persisted first).
func reconcileUntilDone(ctx context.Context, r *pkgReconciler.Reconciler, key ctrlClient.ObjectKey) error {
	for range maxReconcileAttempts {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		if !errors.Is(err, common.ErrorAnnotationsUpdated) {
			return err
		}
	}
	return errors.Errorf("reconciliation still deferred after %d attempts", maxReconcileAttempts)
}

func newScheme() (*k8sRuntime.Scheme, error) {
	scheme := k8sRuntime.NewScheme()
	for _, addToScheme := range []func(*k8sRuntime.Scheme) error{
		clientgoscheme.AddToScheme,
		platform.AddToScheme,
		consolev1.Install,
	} {
		if err := addToScheme(scheme); err != nil {
			return nil, err
		}
	}
	return scheme, nil
}

// apiAvailabilityInterceptor makes reads of kinds whose API version is not available in the cluster fail with a
// NoKindMatchError, like a client backed by API discovery would. The operator relies on this, e.g., to detect
// OpenShift console support. The built-in Kubernetes APIs known to Helm are always considered available.
func apiAvailabilityInterceptor(scheme *k8sRuntime.Scheme, apiVersions chartutil.VersionSet) interceptor.Funcs {
	available := sets.New[string](apiVersions...)
	available.Insert(chartutil.DefaultCapabilities.APIVersions...)
	available.Insert(platform.GroupVersion.String())
	checkAvailable := func(obj k8sRuntime.Object) error {
		gvk, err := apiutil.GVKForObject(obj, scheme)
		if err != nil {
			return err
		}
		gvk.Kind = strings.TrimSuffix(gvk.Kind, "List")
		if !available.Has(gvk.GroupVersion().String()) {
			return &meta.NoKindMatchError{GroupKind: gvk.GroupKind(), SearchedVersions: []string{gvk.Version}}
		}
		return nil
	}
	return interceptor.Funcs{
		Get: func(ctx context.Context, c ctrlClient.WithWatch, key ctrlClient.ObjectKey, obj ctrlClient.Object, opts ...ctrlClient.GetOption) error {
			if err := checkAvailable(obj); err != nil {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c ctrlClient.WithWatch, list ctrlClient.ObjectList, opts ...ctrlClient.ListOption) error {
			if err := checkAvailable(list); err != nil {
				return err
			}
			return c.List(ctx, list, opts...)
		},
	}
}

func newCapabilities(kubeVersion string, apiVersions []string) (*chartutil.Capabilities, error) {
	capabilities := chartutil.DefaultCapabilities.Copy()
	if kubeVersion != "" {
		kv, err := chartutil.ParseKubeVersion(kubeVersion)
		if err != nil {
			return nil, errors.Wrapf(err, "parsing Kubernetes version %q", kubeVersion)
		}
		capabilities.KubeVersion = *kv
	}
	if apiVersions != nil {
		capabilities.APIVersions = apiVersions
	}
	return capabilities, nil
}

func isClusterScoped(obj *unstructured.Unstructured) bool {
	gvk := obj.GroupVersionKind()
	mapping, err := offlineRESTMapper{}.RESTMapping(gvk.GroupKind(), gvk.Version)
	return err == nil && mapping.Scope.Name() == meta.RESTScopeNameRoot
}

// extensionCreatedObjects returns the objects in the given namespace that did not exist before the reconciliation,
// i.e., that were created by pre-extensions.
func extensionCreatedObjects(ctx context.Context, c ctrlClient.Client, namespace string, existing []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	existingKeys := make(map[string]struct{}, len(existing))
	for _, obj := range existing {
		existingKeys[objectKey(obj)] = struct{}{}
	}

	var result []*unstructured.Unstructured
	for _, gvk := range extensionObjectKinds {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := c.List(ctx, list, ctrlClient.InNamespace(namespace)); err != nil {
			return nil, errors.Wrapf(err, "listing %s objects", gvk.Kind)
		}
		for i := range list.Items {
			obj := &list.Items[i]
			obj.SetGroupVersionKind(gvk)
			if _, ok := existingKeys[objectKey(obj)]; ok {
				continue
			}
			result = append(result, obj)
		}
	}
	return result, nil
}

func objectKey(obj *unstructured.Unstructured) string {
	gvk := obj.GroupVersionKind()
	return gvk.GroupKind().String() + "/" + obj.GetNamespace() + "/" + obj.GetName()
}
