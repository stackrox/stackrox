// Package resources contains the framework for defining the operator's Kubernetes resources as Go code, as an
// alternative to Helm chart templates.
//
// Resources are rendered by Build functions, organized in three context layers:
//
//   - RenderContext: one per chart rendering. It holds the typed CR, the environment and the chart identity.
//   - ComponentContext: one per component (e.g. "central", "scanner-v4"), which determines the
//     `app.kubernetes.io/component` label.
//   - ResourceContext: one per object, holding its kind and name. It provides helpers for metadata such as
//     labels and annotations, which reproduce the behavior of the chart's `srox.labels`/`srox.annotations`
//     helpers.
//
// See image/templates/GO_DEFINED_RESOURCES_PLAN.md for the migration plan.
package resources

import (
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"helm.sh/helm/v3/pkg/chart"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
)

// ChartIdentity identifies the chart that the rendered resources are part of. The Go-defined resources end up in
// the chart's Helm release, so their labels must match those of the chart templates.
type ChartIdentity struct {
	Name       string
	Version    string
	AppVersion string
	// PartOf is the value of the `app.kubernetes.io/part-of` label, e.g. "stackrox-central-services".
	PartOf string
}

// ChartIdentityFromChart returns the identity of the given chart.
func ChartIdentityFromChart(chrt *chart.Chart, partOf string) ChartIdentity {
	return ChartIdentity{
		Name:       chrt.Metadata.Name,
		Version:    chrt.Metadata.Version,
		AppVersion: chrt.Metadata.AppVersion,
		PartOf:     partOf,
	}
}

// Env describes the environment that resources are rendered for, beyond the CR.
type Env struct {
	// KubeVersion is the Kubernetes version of the cluster.
	KubeVersion string
	// APIVersions are the API versions available in the cluster.
	APIVersions []string
	// ImagePullSecrets are the names of the image pull secrets for the chart's service accounts, sorted.
	ImagePullSecrets []string
}

// RenderContext is the context of a single chart rendering, shared by all components and resources.
type RenderContext[T ctrlClient.Object] struct {
	// CR is the custom resource, after defaulting.
	CR T
	// Customize is the CR's customization section, if any.
	Customize *platform.CustomizeSpec
	Env       Env
	Chart     ChartIdentity
}

// Namespace returns the namespace resources are rendered into.
func (c *RenderContext[T]) Namespace() string {
	return c.CR.GetNamespace()
}

// ReleaseName returns the name of the Helm release, which is the name of the CR.
func (c *RenderContext[T]) ReleaseName() string {
	return c.CR.GetName()
}

// ComponentContext is the context of a component, shared by all its resources.
type ComponentContext[T ctrlClient.Object] struct {
	*RenderContext[T]
	// Component is the value of the `app.kubernetes.io/component` label. Empty means no such label.
	Component string
}

// ResourceContext is the context of a single resource.
type ResourceContext[T ctrlClient.Object] struct {
	*ComponentContext[T]
	// Kind is the lowercase kind of the resource, e.g. "role".
	Kind string
	// Name is the name of the resource.
	Name string
}
