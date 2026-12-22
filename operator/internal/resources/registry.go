package resources

import (
	"reflect"
	"strings"

	"github.com/pkg/errors"
	"k8s.io/client-go/kubernetes/scheme"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// Resource is a single Go-defined Kubernetes object.
type Resource[T ctrlClient.Object] struct {
	// Kind is the lowercase kind of the object, e.g. "role".
	Kind string
	// Name is the name of the object.
	Name string
	// Build renders the object. It returns nil if the object is not rendered for the given context.
	Build func(c *ResourceContext[T]) (ctrlClient.Object, error)
}

// Component is a group of resources sharing the `app.kubernetes.io/component` label.
type Component[T ctrlClient.Object] struct {
	// Name is the value of the `app.kubernetes.io/component` label. Empty means no such label.
	Name      string
	Resources []Resource[T]
}

// Render renders the resources of all given components. It verifies that each rendered object has the declared
// kind and name, and sets its API version and kind.
func Render[T ctrlClient.Object](rc *RenderContext[T], components []Component[T]) ([]ctrlClient.Object, error) {
	var objs []ctrlClient.Object
	for _, component := range components {
		cc := &ComponentContext[T]{RenderContext: rc, Component: component.Name}
		for _, res := range component.Resources {
			obj, err := res.Build(&ResourceContext[T]{ComponentContext: cc, Kind: res.Kind, Name: res.Name})
			if err != nil {
				return nil, errors.Wrapf(err, "rendering %s %s", res.Kind, res.Name)
			}
			if isNil(obj) {
				continue
			}
			if err := setAndVerifyType(obj, res.Kind); err != nil {
				return nil, errors.Wrapf(err, "rendering %s %s", res.Kind, res.Name)
			}
			if obj.GetName() != res.Name {
				return nil, errors.Errorf("rendering %s %s: rendered object has name %q", res.Kind, res.Name, obj.GetName())
			}
			objs = append(objs, obj)
		}
	}
	return objs, nil
}

func setAndVerifyType(obj ctrlClient.Object, kind string) error {
	gvk, err := apiutil.GVKForObject(obj, scheme.Scheme)
	if err != nil {
		return errors.Wrap(err, "determining type of rendered object")
	}
	if strings.ToLower(gvk.Kind) != kind {
		return errors.Errorf("rendered object is of kind %s", gvk.Kind)
	}
	obj.GetObjectKind().SetGroupVersionKind(gvk)
	return nil
}

// isNil returns whether obj is nil, including typed nil pointers.
func isNil(obj ctrlClient.Object) bool {
	if obj == nil {
		return true
	}
	v := reflect.ValueOf(obj)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
