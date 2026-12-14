package central

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestGoResources(t *testing.T) {
	cr := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "platform.stackrox.io/v1alpha1",
		"kind":       "Central",
		"metadata":   map[string]interface{}{"name": "stackrox-central-services", "namespace": "stackrox"},
	}}
	chrt := &chart.Chart{Metadata: &chart.Metadata{Name: "stackrox-central-services", Version: "1.23.4", AppVersion: "1.2.3"}}

	objs, err := GoResources().Render(context.Background(), cr, chrt)
	require.NoError(t, err)

	var rendered []string
	for _, obj := range objs {
		rendered = append(rendered, obj.GetObjectKind().GroupVersionKind().Kind+"/"+obj.GetName())
	}
	assert.Equal(t, []string{
		"Role/stackrox-central-diagnostics",
		"RoleBinding/stackrox-central-diagnostics",
		"Role/central-sts-config-reader",
		"RoleBinding/central-sts-config-reader",
	}, rendered)
	assert.ElementsMatch(t, []string{
		"role/stackrox-central-diagnostics",
		"rolebinding/stackrox-central-diagnostics",
		"role/central-sts-config-reader",
		"rolebinding/central-sts-config-reader",
	}, GoResources().Declared())
}
