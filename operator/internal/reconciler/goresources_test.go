package reconciler

import (
	"context"
	"testing"

	"github.com/operator-framework/helm-operator-plugins/pkg/values"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// fakeGoResources renders a ServiceAccount named after the "defaults" field of the CR, if present, which allows
// verifying that rendering sees the CR as passed to the translator.
type fakeGoResources struct{}

func (fakeGoResources) Declared() []string {
	return []string{"serviceaccount/test"}
}

func (fakeGoResources) Render(_ context.Context, cr *unstructured.Unstructured, _ *chart.Chart) ([]ctrlClient.Object, error) {
	name, _, _ := unstructured.NestedString(cr.Object, "defaults", "name")
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "stackrox"}}
	sa.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ServiceAccount"))
	return []ctrlClient.Object{sa}, nil
}

// removingTranslator mimics the Central translator, which removes the in-memory defaults from the CR.
var removingTranslator = values.TranslatorFunc(func(_ context.Context, cr *unstructured.Unstructured) (chartutil.Values, error) {
	delete(cr.Object, "defaults")
	return chartutil.Values{"foo": "bar"}, nil
})

func newTestCR(goRendering bool) *unstructured.Unstructured {
	cr := &unstructured.Unstructured{Object: map[string]interface{}{
		"defaults": map[string]interface{}{"name": "from-defaults"},
	}}
	cr.SetName("test")
	if !goRendering {
		cr.SetAnnotations(map[string]string{GoRenderingDisabledAnnotation: "true"})
	}
	return cr
}

func newTestChart() *chart.Chart {
	return &chart.Chart{
		Metadata:  &chart.Metadata{Name: "test-chart"},
		Templates: []*chart.File{{Name: "templates/a.yaml"}},
		Files:     []*chart.File{{Name: "internal/b.yaml"}},
	}
}

func TestGoRenderingDisabled(t *testing.T) {
	chrt := newTestChart()
	g := &goRendering{goResources: fakeGoResources{}, chart: chrt}
	cr := newTestCR(false)

	vals, err := g.translator(removingTranslator).Translate(context.Background(), cr)
	require.NoError(t, err)
	assert.Equal(t, chartutil.Values{"foo": "bar"}, vals)

	c := &goResourcesActionClient{cr: cr, goRendering: g}
	result, err := c.chartWithGoResources(chrt)
	require.NoError(t, err)
	assert.Same(t, chrt, result)
}

func TestGoRenderingEnabled(t *testing.T) {
	chrt := newTestChart()
	g := &goRendering{goResources: fakeGoResources{}, chart: chrt}
	cr := newTestCR(true)
	c := &goResourcesActionClient{cr: cr, goRendering: g}

	_, err := c.chartWithGoResources(chrt)
	assert.Error(t, err, "chart must not be prepared before values are translated")

	vals, err := g.translator(removingTranslator).Translate(context.Background(), cr)
	require.NoError(t, err)
	assert.Equal(t, chartutil.Values{
		"foo":         "bar",
		"_goRendered": map[string]interface{}{"serviceaccount/test": true},
	}, vals)

	result, err := c.chartWithGoResources(chrt)
	require.NoError(t, err)
	require.Len(t, result.Files, 2)
	assert.Equal(t, generatedObjectsFile, result.Files[1].Name)
	// The objects were rendered from the CR including the defaults removed by the translator.
	assert.Equal(t, "---\napiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: from-defaults\n  namespace: stackrox\n",
		string(result.Files[1].Data))
	require.Len(t, result.Templates, 2)
	assert.Equal(t, generatedObjectsTemplateName, result.Templates[1].Name)

	// The shared chart must not be modified.
	assert.Len(t, chrt.Files, 1)
	assert.Len(t, chrt.Templates, 1)
}
