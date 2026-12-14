package crtest

import (
	"context"

	"github.com/stackrox/rox/pkg/crtest/internal/schemas"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// DefaultNamespace is the namespace used for the CR under test if neither the CR, nor the test cluster
// specification, nor the Target specify one.
const DefaultNamespace = "stackrox"

// SchemaRegistry allows retrieving OpenAPI schemas by name.
type SchemaRegistry = schemas.Registry

// Target is the system under test. It consists of a Renderer that turns a CR into the set of Kubernetes objects
// that would be created for it.
type Target struct {
	Renderer Renderer
	// Namespace is the default namespace for the CR under test. Defaults to DefaultNamespace.
	Namespace string

	// SchemaRegistry is the registry to look up the schemas referenced in tests. Defaults to the built-in schemas.
	SchemaRegistry SchemaRegistry
}

// RenderInput is the input for a single render invocation.
type RenderInput struct {
	// CR is the custom resource under test, with its namespace set.
	CR *unstructured.Unstructured
	// Env is the merged `env` section of the test hierarchy.
	Env map[string]interface{}
	// KubeVersion is the Kubernetes version of the cluster, if specified.
	KubeVersion string
	// APIVersions are the API versions (Group, Group/Version, Group/Version/Kind) discoverable in the cluster. Nil
	// if the test does not specify them (the renderer should then use a default), but possibly empty.
	APIVersions []string
	// Objects are the objects that already exist in the cluster.
	Objects []*unstructured.Unstructured
}

// RenderOutput is the output of a single render invocation.
type RenderOutput struct {
	// Objects are all Kubernetes objects that would be created for the CR.
	Objects []*unstructured.Unstructured
	// CR is the custom resource after rendering, e.g. including defaults and status. Optional.
	CR *unstructured.Unstructured
}

// Renderer turns a CR into the set of Kubernetes objects that would be created for it.
type Renderer interface {
	Render(ctx context.Context, in RenderInput) (*RenderOutput, error)
}

// RendererFunc is a function implementing the Renderer interface.
type RendererFunc func(ctx context.Context, in RenderInput) (*RenderOutput, error)

// Render implements the Renderer interface.
func (f RendererFunc) Render(ctx context.Context, in RenderInput) (*RenderOutput, error) {
	return f(ctx, in)
}
