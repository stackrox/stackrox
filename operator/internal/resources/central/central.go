// Package central contains the Go-defined resources of the stackrox-central-services chart.
package central

import (
	"context"

	"github.com/pkg/errors"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stackrox/rox/operator/internal/reconciler"
	"github.com/stackrox/rox/operator/internal/resources"
	"helm.sh/helm/v3/pkg/chart"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

const partOf = "stackrox-central-services"

type (
	// RenderContext is the render context for a Central.
	RenderContext = resources.RenderContext[*platform.Central]
	// ResourceContext is the resource context for a Central.
	ResourceContext = resources.ResourceContext[*platform.Central]
	// Resource is a Go-defined resource of the Central chart.
	Resource = resources.Resource[*platform.Central]
	// Component is a component of the Central chart.
	Component = resources.Component[*platform.Central]
)

// components are all Go-defined resources of the Central chart.
var components = []Component{
	{
		Name: "central",
		Resources: []Resource{
			diagnosticsRole,
			diagnosticsRoleBinding,
			cloudCredentialsRole,
			cloudCredentialsRoleBinding,
		},
	},
}

// NewRenderContext returns the render context for the given Central CR, which is part of a release of the given
// chart. The CR must be passed as it is passed to the values translator, i.e., including in-memory defaults.
func NewRenderContext(cr *unstructured.Unstructured, chrt *chart.Chart) (*RenderContext, error) {
	// Prepare the typed CR like the values translator does (see centralTranslation.Translator).
	central := &platform.Central{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(cr.Object, central); err != nil {
		return nil, errors.Wrap(err, "converting CR to Central")
	}
	if err := platform.AddUnstructuredDefaultsToCentral(central, cr); err != nil {
		return nil, err
	}
	if err := platform.MergeCentralDefaultsIntoSpec(central); err != nil {
		return nil, err
	}

	return &RenderContext{
		CR:        central,
		Customize: central.Spec.Customize,
		Chart:     resources.ChartIdentityFromChart(chrt, partOf),
	}, nil
}

// GoResources returns the Go-defined resources of the Central chart.
func GoResources() reconciler.GoResources {
	return goResources{}
}

type goResources struct{}

func (goResources) Declared() []string {
	var keys []string
	for _, component := range components {
		for _, res := range component.Resources {
			keys = append(keys, res.Kind+"/"+res.Name)
		}
	}
	return keys
}

func (goResources) Render(_ context.Context, cr *unstructured.Unstructured, chrt *chart.Chart) ([]ctrlClient.Object, error) {
	rc, err := NewRenderContext(cr, chrt)
	if err != nil {
		return nil, err
	}
	return resources.Render(rc, components)
}
