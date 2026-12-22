package reconciler

import (
	"context"
	"runtime"
	"strings"
	"weak"

	"github.com/operator-framework/helm-operator-plugins/pkg/client"
	"github.com/operator-framework/helm-operator-plugins/pkg/values"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/sync"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sRuntime "k8s.io/apimachinery/pkg/runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	// GoRenderingDisabledAnnotation is a temporary, internal CR annotation. By default, resources that have been
	// migrated to Go are rendered by Go code. If this annotation is set to "true", they are rendered by their chart
	// templates instead. It exists only during the migration, for comparing both rendering modes and as a fallback,
	// see image/templates/GO_DEFINED_RESOURCES_PLAN.md.
	GoRenderingDisabledAnnotation = "stackrox.io/internal-disable-go-rendering"

	// goRenderedValuesKey is the values key telling chart templates which objects are rendered by Go code (see
	// the srox.isGoRendered chart helper).
	goRenderedValuesKey = "_goRendered"
	// generatedObjectsFile is the chart file that Go-rendered objects are added as. It is emitted by the
	// generatedObjectsTemplate, which is added to the chart along with it.
	generatedObjectsFile         = "generated/objects.yaml"
	generatedObjectsTemplateName = "templates/zz-generated.yaml"
	// generatedObjectsTemplate emits the generated objects file verbatim: `.Files.Get` does not apply templating to
	// the file contents, so object contents need no escaping.
	generatedObjectsTemplate = `{{ .Files.Get "` + generatedObjectsFile + `" }}`
)

// GoResources are the resources of a chart that are rendered by Go code.
type GoResources interface {
	// Declared returns the keys ("<lowercase kind>/<name>") of all resources rendered by Go code, whether or not
	// they are rendered for a particular CR.
	Declared() []string
	// Render renders the resources for the given CR, which is part of a release of the given chart. The CR is
	// passed as it is passed to the values translator, i.e., including in-memory defaults.
	Render(ctx context.Context, cr *unstructured.Unstructured, chrt *chart.Chart) ([]ctrlClient.Object, error)
}

// GoRenderingEnabled returns whether Go rendering is enabled for the given CR, which is the default.
func GoRenderingEnabled(obj ctrlClient.Object) bool {
	return obj.GetAnnotations()[GoRenderingDisabledAnnotation] != "true"
}

// goRendering implements the Go rendering mode for a pipeline.
//
// Objects are rendered during values translation, because only then the CR has all in-memory information
// (the translator removes the feature defaults from the CR object). The rendered manifest is handed over to the
// action client, which adds it to the chart, keyed by the CR object (the same object is passed to the translator and
// the action client within a reconciliation).
type goRendering struct {
	goResources GoResources
	chart       *chart.Chart
	// manifests maps weak pointers to CR objects to their rendered manifests.
	manifests sync.Map
}

func (g *goRendering) storeManifest(cr *unstructured.Unstructured, manifest string) {
	key := weak.Make(cr)
	if _, loaded := g.manifests.Swap(key, manifest); !loaded {
		runtime.AddCleanup(cr, func(key weak.Pointer[unstructured.Unstructured]) { g.manifests.Delete(key) }, key)
	}
}

func (g *goRendering) loadManifest(cr *unstructured.Unstructured) (string, bool) {
	manifest, ok := g.manifests.Load(weak.Make(cr))
	if !ok {
		return "", false
	}
	return manifest.(string), true
}

// translator wraps the given translator. If Go rendering is enabled for the CR, it renders the Go resources, and
// adds values telling the chart templates which objects are rendered by Go code.
func (g *goRendering) translator(translator values.Translator) values.Translator {
	return values.TranslatorFunc(func(ctx context.Context, cr *unstructured.Unstructured) (chartutil.Values, error) {
		if !GoRenderingEnabled(cr) {
			return translator.Translate(ctx, cr)
		}
		crSnapshot := cr.DeepCopy()
		vals, err := translator.Translate(ctx, cr)
		if err != nil {
			return nil, err
		}
		objs, err := g.goResources.Render(ctx, crSnapshot, g.chart)
		if err != nil {
			return nil, errors.Wrap(err, "rendering Go resources")
		}
		manifest, err := serializeObjects(objs)
		if err != nil {
			return nil, err
		}
		g.storeManifest(cr, manifest)

		goRendered := make(map[string]interface{})
		for _, key := range g.goResources.Declared() {
			goRendered[key] = true
		}
		if vals == nil {
			vals = chartutil.Values{}
		}
		vals[goRenderedValuesKey] = goRendered
		return vals, nil
	})
}

// actionClientGetter wraps the given action client getter, such that the Go-rendered objects are added to the chart
// passed to Helm, if Go rendering is enabled for the CR.
func (g *goRendering) actionClientGetter(getter client.ActionClientGetter) client.ActionClientGetter {
	return &goResourcesActionClientGetter{ActionClientGetter: getter, goRendering: g}
}

type goResourcesActionClientGetter struct {
	client.ActionClientGetter
	goRendering *goRendering
}

func (g *goResourcesActionClientGetter) ActionClientFor(ctx context.Context, obj ctrlClient.Object) (client.ActionInterface, error) {
	actionClient, err := g.ActionClientGetter.ActionClientFor(ctx, obj)
	if err != nil {
		return nil, err
	}
	cr, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, errors.Errorf("unexpected type %T of reconciled object", obj)
	}
	return &goResourcesActionClient{ActionInterface: actionClient, cr: cr, goRendering: g.goRendering}, nil
}

type goResourcesActionClient struct {
	client.ActionInterface
	cr          *unstructured.Unstructured
	goRendering *goRendering
}

func (c *goResourcesActionClient) Install(name, namespace string, chrt *chart.Chart, vals map[string]interface{}, opts ...client.InstallOption) (*release.Release, error) {
	chrt, err := c.chartWithGoResources(chrt)
	if err != nil {
		return nil, err
	}
	return c.ActionInterface.Install(name, namespace, chrt, vals, opts...)
}

func (c *goResourcesActionClient) Upgrade(name, namespace string, chrt *chart.Chart, vals map[string]interface{}, opts ...client.UpgradeOption) (*release.Release, error) {
	chrt, err := c.chartWithGoResources(chrt)
	if err != nil {
		return nil, err
	}
	return c.ActionInterface.Upgrade(name, namespace, chrt, vals, opts...)
}

// chartWithGoResources returns a shallow copy of the given chart, with the Go-rendered objects added as a file and
// a template emitting it. If Go rendering is disabled, the chart is returned unchanged. The given chart is shared
// between reconciliations and must not be modified.
func (c *goResourcesActionClient) chartWithGoResources(chrt *chart.Chart) (*chart.Chart, error) {
	if !GoRenderingEnabled(c.cr) {
		return chrt, nil
	}
	manifest, ok := c.goRendering.loadManifest(c.cr)
	if !ok {
		return nil, errors.New("no Go-rendered objects found for the CR; values were not translated")
	}
	chrtCopy := *chrt
	chrtCopy.Files = append(append([]*chart.File{}, chrt.Files...), &chart.File{
		Name: generatedObjectsFile,
		Data: []byte(manifest),
	})
	chrtCopy.Templates = append(append([]*chart.File{}, chrt.Templates...), &chart.File{
		Name: generatedObjectsTemplateName,
		Data: []byte(generatedObjectsTemplate),
	})
	return &chrtCopy, nil
}

// serializeObjects serializes the given objects into a multi-document YAML manifest. Fields that typed objects
// always have, but chart templates do not render (a null creation timestamp, an empty status), are dropped.
func serializeObjects(objs []ctrlClient.Object) (string, error) {
	var sb strings.Builder
	for _, obj := range objs {
		u, err := k8sRuntime.DefaultUnstructuredConverter.ToUnstructured(obj)
		if err != nil {
			return "", errors.Wrapf(err, "converting %s %s", obj.GetObjectKind().GroupVersionKind().Kind, obj.GetName())
		}
		if ts, found, _ := unstructured.NestedFieldNoCopy(u, "metadata", "creationTimestamp"); found && ts == nil {
			unstructured.RemoveNestedField(u, "metadata", "creationTimestamp")
		}
		if status, found, _ := unstructured.NestedMap(u, "status"); found && len(status) == 0 {
			unstructured.RemoveNestedField(u, "status")
		}
		data, err := yaml.Marshal(u)
		if err != nil {
			return "", errors.Wrapf(err, "serializing %s %s", obj.GetObjectKind().GroupVersionKind().Kind, obj.GetName())
		}
		sb.WriteString("---\n")
		sb.Write(data)
	}
	return sb.String(), nil
}
