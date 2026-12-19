package render

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/operator-framework/helm-operator-plugins/pkg/client"
	"github.com/pkg/errors"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/kube"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/resource"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	restfake "k8s.io/client-go/rest/fake"
	"k8s.io/client-go/tools/clientcmd"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// clusterScopedKinds are the kinds known to be cluster-scoped. All other kinds are assumed to be namespaced.
var clusterScopedKinds = sets.New(
	schema.GroupKind{Kind: "Namespace"},
	schema.GroupKind{Kind: "Node"},
	schema.GroupKind{Kind: "PersistentVolume"},
	schema.GroupKind{Group: "rbac.authorization.k8s.io", Kind: "ClusterRole"},
	schema.GroupKind{Group: "rbac.authorization.k8s.io", Kind: "ClusterRoleBinding"},
	schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"},
	schema.GroupKind{Group: "admissionregistration.k8s.io", Kind: "ValidatingWebhookConfiguration"},
	schema.GroupKind{Group: "admissionregistration.k8s.io", Kind: "MutatingWebhookConfiguration"},
	schema.GroupKind{Group: "storage.k8s.io", Kind: "StorageClass"},
	schema.GroupKind{Group: "scheduling.k8s.io", Kind: "PriorityClass"},
	schema.GroupKind{Group: "policy", Kind: "PodSecurityPolicy"},
	schema.GroupKind{Group: "security.openshift.io", Kind: "SecurityContextConstraints"},
	schema.GroupKind{Group: "console.openshift.io", Kind: "ConsolePlugin"},
)

// offlineRESTMapper is a RESTMapper that does not require API discovery. It maps every kind to its guessed plural
// resource, and determines the scope via clusterScopedKinds.
type offlineRESTMapper struct{}

var _ meta.RESTMapper = offlineRESTMapper{}

func (offlineRESTMapper) RESTMapping(gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	if len(versions) == 0 || versions[0] == "" {
		return nil, errors.Errorf("no version specified for %s", gk)
	}
	gvk := gk.WithVersion(versions[0])
	plural, _ := meta.UnsafeGuessKindToResource(gvk)
	scope := meta.RESTScopeNamespace
	if clusterScopedKinds.Has(gk) {
		scope = meta.RESTScopeRoot
	}
	return &meta.RESTMapping{Resource: plural, GroupVersionKind: gvk, Scope: scope}, nil
}

func (m offlineRESTMapper) RESTMappings(gk schema.GroupKind, versions ...string) ([]*meta.RESTMapping, error) {
	mapping, err := m.RESTMapping(gk, versions...)
	if err != nil {
		return nil, err
	}
	return []*meta.RESTMapping{mapping}, nil
}

func (offlineRESTMapper) KindFor(resource schema.GroupVersionResource) (schema.GroupVersionKind, error) {
	return schema.GroupVersionKind{}, errors.Errorf("offline REST mapper cannot map resource %s to a kind", resource)
}

func (offlineRESTMapper) KindsFor(resource schema.GroupVersionResource) ([]schema.GroupVersionKind, error) {
	return nil, errors.Errorf("offline REST mapper cannot map resource %s to kinds", resource)
}

func (offlineRESTMapper) ResourceFor(input schema.GroupVersionResource) (schema.GroupVersionResource, error) {
	return schema.GroupVersionResource{}, errors.Errorf("offline REST mapper cannot resolve resource %s", input)
}

func (offlineRESTMapper) ResourcesFor(input schema.GroupVersionResource) ([]schema.GroupVersionResource, error) {
	return nil, errors.Errorf("offline REST mapper cannot resolve resource %s", input)
}

func (offlineRESTMapper) ResourceSingularizer(resource string) (string, error) {
	return "", errors.Errorf("offline REST mapper cannot singularize resource %s", resource)
}

// notFoundRESTClient returns a REST client that responds to every request with 404 Not Found, i.e., it models an
// empty cluster from Helm's perspective (e.g., when checking for conflicts with existing resources).
func notFoundRESTClient() *restfake.RESTClient {
	return &restfake.RESTClient{
		NegotiatedSerializer: scheme.Codecs.WithoutConversion(),
		Client: restfake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader("{}")),
				Request:    req,
			}, nil
		}),
	}
}

// offlineKubeClient is a Helm kube client that does not talk to a cluster. Build parses manifests offline, which is
// what the post-renderers rely on; all other operations are no-ops.
type offlineKubeClient struct {
	*kubefake.PrintingKubeClient
	namespace string
}

var _ kube.Interface = (*offlineKubeClient)(nil)

func newOfflineKubeClient(namespace string) *offlineKubeClient {
	return &offlineKubeClient{
		PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard},
		namespace:          namespace,
	}
}

// Build parses the given manifests into a resource list. Like Helm's kube client, it defaults the namespace of
// namespaced objects to the client's namespace.
func (c *offlineKubeClient) Build(reader io.Reader, _ bool) (kube.ResourceList, error) {
	var result kube.ResourceList
	restClient := notFoundRESTClient()
	decoder := utilyaml.NewYAMLOrJSONDecoder(reader, 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := decoder.Decode(&obj.Object); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, errors.Wrap(err, "decoding manifest")
		}
		if len(obj.Object) == 0 {
			continue
		}
		gvk := obj.GroupVersionKind()
		mapping, err := offlineRESTMapper{}.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return nil, err
		}
		if mapping.Scope.Name() == meta.RESTScopeNameNamespace && obj.GetNamespace() == "" {
			obj.SetNamespace(c.namespace)
		}
		result = append(result, &resource.Info{
			Client:    restClient,
			Mapping:   mapping,
			Namespace: obj.GetNamespace(),
			Name:      obj.GetName(),
			Object:    obj,
		})
	}
	return result, nil
}

func (c *offlineKubeClient) BuildTable(reader io.Reader, validate bool) (kube.ResourceList, error) {
	return c.Build(reader, validate)
}

// offlineRESTClientGetter provides the offline REST mapper. It cannot provide a REST config or discovery client.
type offlineRESTClientGetter struct{}

var _ genericclioptions.RESTClientGetter = offlineRESTClientGetter{}

func (offlineRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return nil, errors.New("offline rendering has no REST config")
}

func (offlineRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	return nil, errors.New("offline rendering has no discovery client")
}

func (offlineRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	return offlineRESTMapper{}, nil
}

func (offlineRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return nil
}

// offlineActionConfigGetter provides Helm action configurations that render offline, with the given capabilities.
type offlineActionConfigGetter struct {
	capabilities *chartutil.Capabilities
}

var _ client.ActionConfigGetter = offlineActionConfigGetter{}

func (g offlineActionConfigGetter) ActionConfigFor(_ context.Context, obj ctrlClient.Object) (*action.Configuration, error) {
	mem := driver.NewMemory()
	mem.SetNamespace(obj.GetNamespace())
	return &action.Configuration{
		RESTClientGetter: offlineRESTClientGetter{},
		KubeClient:       newOfflineKubeClient(obj.GetNamespace()),
		Releases:         storage.Init(mem),
		Capabilities:     g.capabilities,
		Log:              func(string, ...interface{}) {},
	}, nil
}

// dryRunInstall makes installs client-side dry runs, which render the release without applying it.
func dryRunInstall(install *action.Install) error {
	install.DryRun = true
	install.DryRunOption = "client"
	return nil
}

// capturingActionClientGetter records the release of the last successful install.
type capturingActionClientGetter struct {
	client.ActionClientGetter
	release *release.Release
}

func (g *capturingActionClientGetter) ActionClientFor(ctx context.Context, obj ctrlClient.Object) (client.ActionInterface, error) {
	actionClient, err := g.ActionClientGetter.ActionClientFor(ctx, obj)
	if err != nil {
		return nil, err
	}
	return &capturingActionClient{ActionInterface: actionClient, getter: g}, nil
}

type capturingActionClient struct {
	client.ActionInterface
	getter *capturingActionClientGetter
}

func (c *capturingActionClient) Install(name, namespace string, chrt *chart.Chart, vals map[string]interface{}, opts ...client.InstallOption) (*release.Release, error) {
	rel, err := c.ActionInterface.Install(name, namespace, chrt, vals, opts...)
	if err == nil {
		c.getter.release = rel
	}
	return rel, err
}

// releaseObjects returns all objects of the given release, including hooks.
func releaseObjects(rel *release.Release) ([]*unstructured.Unstructured, error) {
	objs, err := parseManifests(rel.Manifest)
	if err != nil {
		return nil, errors.Wrap(err, "parsing release manifest")
	}
	for _, hook := range rel.Hooks {
		hookObjs, err := parseManifests(hook.Manifest)
		if err != nil {
			return nil, errors.Wrapf(err, "parsing manifest of hook %s", hook.Name)
		}
		objs = append(objs, hookObjs...)
	}
	return objs, nil
}

func parseManifests(manifests string) ([]*unstructured.Unstructured, error) {
	var objs []*unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(manifests), 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := decoder.Decode(&obj.Object); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if len(obj.Object) == 0 {
			continue
		}
		objs = append(objs, obj)
	}
	return objs, nil
}
