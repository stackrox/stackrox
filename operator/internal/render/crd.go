package render

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/sync"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	structuraldefaulting "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// crdSchemas maps the GVKs of custom resources to their structural schemas.
type crdSchemas map[schema.GroupVersionKind]*structuralschema.Structural

var (
	operatorCRDSchemas     crdSchemas
	operatorCRDSchemasErr  error
	operatorCRDSchemasOnce sync.Once
)

// operatorCRDDirectory returns the directory with the CRDs generated for the operator. It is located relative to
// this source file, so it is only available where the source tree is (e.g., in tests).
func operatorCRDDirectory() (string, error) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("cannot determine source location")
	}
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "config", "crd", "bases"), nil
}

func getOperatorCRDSchemas() (crdSchemas, error) {
	operatorCRDSchemasOnce.Do(func() {
		dir, err := operatorCRDDirectory()
		if err != nil {
			operatorCRDSchemasErr = err
			return
		}
		operatorCRDSchemas, operatorCRDSchemasErr = loadCRDSchemas(dir)
	})
	return operatorCRDSchemas, operatorCRDSchemasErr
}

func loadCRDSchemas(dir string) (crdSchemas, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, errors.Wrapf(err, "listing CRDs in %s", dir)
	}
	if len(files) == 0 {
		return nil, errors.Errorf("no CRDs found in %s", dir)
	}

	result := make(crdSchemas)
	for _, file := range files {
		contents, err := os.ReadFile(file)
		if err != nil {
			return nil, errors.Wrapf(err, "reading CRD file %s", file)
		}
		var crd apiextv1.CustomResourceDefinition
		if err := yaml.Unmarshal(contents, &crd); err != nil {
			return nil, errors.Wrapf(err, "parsing CRD file %s", file)
		}
		for _, version := range crd.Spec.Versions {
			if version.Schema == nil || version.Schema.OpenAPIV3Schema == nil {
				continue
			}
			var internalSchema apiextensions.JSONSchemaProps
			if err := apiextv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(version.Schema.OpenAPIV3Schema, &internalSchema, nil); err != nil {
				return nil, errors.Wrapf(err, "converting schema of %s version %s", crd.Name, version.Name)
			}
			structural, err := structuralschema.NewStructural(&internalSchema)
			if err != nil {
				return nil, errors.Wrapf(err, "building structural schema of %s version %s", crd.Name, version.Name)
			}
			gvk := schema.GroupVersionKind{Group: crd.Spec.Group, Version: version.Name, Kind: crd.Spec.Names.Kind}
			result[gvk] = structural
		}
	}
	return result, nil
}

// admit applies what the API server does to a custom resource on creation that matters for rendering: it rejects
// unknown fields (as with strict field validation, which also catches typos in test inputs), and applies the
// defaults from the CRD schema.
func (s crdSchemas) admit(obj *unstructured.Unstructured) error {
	structural := s[obj.GroupVersionKind()]
	if structural == nil {
		return errors.Errorf("no CRD schema found for %s", obj.GroupVersionKind())
	}
	unknownFields := pruning.PruneWithOptions(obj.Object, structural, true, structuralschema.UnknownFieldPathOptions{
		TrackUnknownFieldPaths: true,
	})
	if len(unknownFields) > 0 {
		slices.Sort(unknownFields)
		return errors.Errorf("unknown fields in %s: %s", obj.GroupVersionKind().Kind, strings.Join(unknownFields, ", "))
	}
	structuraldefaulting.Default(obj.Object, structural)
	return nil
}
