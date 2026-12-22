package crtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/itchyny/gojq"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/crtest/internal/compiler"
	"github.com/stackrox/rox/pkg/crtest/internal/logic"
	"github.com/stackrox/rox/pkg/crtest/internal/parser"
	"github.com/stackrox/rox/pkg/crtest/internal/schemas"
	"github.com/stackrox/rox/pkg/sliceutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/kubectl/pkg/util/openapi"
	"k8s.io/kubectl/pkg/validation"
	"sigs.k8s.io/yaml"
)

type runner struct {
	t    *testing.T
	test *Test
	tgt  *Target
}

func (r *runner) Assert() *assert.Assertions {
	return assert.New(r.t)
}

func (r *runner) Require() *require.Assertions {
	return require.New(r.t)
}

// clusterSettings is the effective cluster specification of a test, resolved along the test hierarchy.
type clusterSettings struct {
	namespace        string
	kubeVersion      string
	visibleSchemas   schemas.Schemas
	availableSchemas schemas.Schemas
	apiVersions      *[]string
	objects          []*unstructured.Unstructured
}

func (r *runner) loadClusterSettings() clusterSettings {
	settings := clusterSettings{
		namespace: r.tgt.Namespace,
	}
	if settings.namespace == "" {
		settings.namespace = DefaultNamespace
	}

	var visibleSchemaNames, availableSchemaNames []string
	r.test.forEachScopeTopDown(func(t *Test) {
		cluster := t.Cluster
		if cluster == nil {
			return
		}
		if cluster.Namespace != "" {
			settings.namespace = cluster.Namespace
		}
		if cluster.KubeVersion != "" {
			settings.kubeVersion = cluster.KubeVersion
		}
		if cluster.APIVersions != nil {
			settings.apiVersions = cluster.APIVersions
		}
		if cluster.NoInherit {
			visibleSchemaNames = nil
			availableSchemaNames = nil
			settings.objects = nil
		}
		for _, schemaName := range cluster.AvailableSchemas {
			availableSchemaNames = append(availableSchemaNames, strings.ToLower(schemaName))
		}
		for _, schemaName := range cluster.VisibleSchemas {
			schemaName = strings.ToLower(schemaName)
			visibleSchemaNames = append(visibleSchemaNames, schemaName)
			// Every visible schema is also available (but not vice versa)
			availableSchemaNames = append(availableSchemaNames, schemaName)
		}
		for _, o := range cluster.Objects {
			settings.objects = append(settings.objects, &unstructured.Unstructured{Object: runtime.DeepCopyJSON(o)})
		}
	})

	schemaRegistry := r.tgt.SchemaRegistry
	if schemaRegistry == nil {
		schemaRegistry = schemas.BuiltinSchemas()
	}

	for _, schemaName := range sliceutils.Unique(availableSchemaNames) {
		schema, err := schemaRegistry.GetSchema(schemaName)
		r.Require().NoErrorf(err, "failed to load schema %q", schemaName)
		settings.availableSchemas = append(settings.availableSchemas, schema)
	}
	for _, schemaName := range sliceutils.Unique(visibleSchemaNames) {
		schema, err := schemaRegistry.GetSchema(schemaName)
		r.Require().NoErrorf(err, "failed to load schema %q", schemaName)
		settings.visibleSchemas = append(settings.visibleSchemas, schema)
	}

	return settings
}

func (r *runner) Run() {
	r.Require().NotNil(r.tgt.Renderer, "target has no renderer")

	var crDict, env map[string]interface{}
	r.test.forEachScopeTopDown(func(t *Test) {
		if len(t.CR) > 0 {
			crDict = mergeDicts(crDict, t.CR)
		}
		if len(t.Env) > 0 {
			env = mergeDicts(env, t.Env)
		}
	})

	settings := r.loadClusterSettings()

	cr := &unstructured.Unstructured{Object: crDict}
	if cr.Object == nil {
		cr.Object = make(map[string]interface{})
	}
	if cr.GetNamespace() == "" {
		cr.SetNamespace(settings.namespace)
	}

	input := RenderInput{
		CR:          cr,
		Env:         env,
		KubeVersion: settings.kubeVersion,
		Objects:     settings.objects,
	}
	switch {
	case settings.apiVersions != nil:
		input.APIVersions = append([]string{}, *settings.apiVersions...)
	case len(settings.visibleSchemas) > 0:
		input.APIVersions = settings.visibleSchemas.VersionSet()
	}

	world := r.instantiateWorld(input, settings.availableSchemas)
	r.evaluatePredicates(world)
}

func (r *runner) instantiateWorld(input RenderInput, resources openapi.Resources) map[string]interface{} {
	world := make(map[string]interface{})

	output, err := r.tgt.Renderer.Render(r.t.Context(), input)

	if *r.test.ExpectError {
		r.Require().Error(err, "expected rendering to fail")
		errStr := err.Error()
		// Store the error string normalized, to avoid impact of formatting.
		world["error"] = normalizeString(errStr)
		world["errorRaw"] = errStr
		return world
	}

	r.Require().NoError(err, "expected rendering to succeed")
	r.Require().NotNil(output, "renderer returned no output")

	if output.CR != nil {
		world["cr"] = runtime.DeepCopyJSON(output.CR.Object)
	}

	validator := validation.NewSchemaValidation(openAPIResourcesGetter{resources: resources})

	var allObjects []interface{}
	for _, obj := range output.Objects {
		if !r.validateObject(validator, resources, obj) {
			continue
		}

		kindPlural := strings.TrimSuffix(strings.ToLower(obj.GetKind()), "s") + "s"
		objsByKind, _ := world[kindPlural].(map[string]interface{})
		if objsByKind == nil {
			objsByKind = make(map[string]interface{})
			world[kindPlural] = objsByKind
		}
		if !r.Assert().NotContainsf(objsByKind, obj.GetName(), "duplicate object %s/%s", kindPlural, obj.GetName()) {
			continue
		}
		objCopy := runtime.DeepCopyJSON(obj.Object)
		objsByKind[obj.GetName()] = objCopy
		allObjects = append(allObjects, objCopy)
	}

	world["objects"] = allObjects
	return world
}

// validateObject validates the given object against the available schemas, and returns whether it passed validation.
func (r *runner) validateObject(validator validation.Schema, resources openapi.Resources, obj *unstructured.Unstructured) bool {
	objDesc := fmt.Sprintf("%s %s/%s", obj.GroupVersionKind(), obj.GetNamespace(), obj.GetName())

	yamlBytes, err := yaml.Marshal(obj.Object)
	if !r.Assert().NoErrorf(err, "could not marshal object %s to YAML", objDesc) {
		return false
	}
	ok := r.Assert().NoErrorf(validator.ValidateBytes(yamlBytes), "object %s failed validation", objDesc)
	ok = r.Assert().NotNilf(resources.LookupResource(obj.GroupVersionKind()), "object %s is of a kind not known in schema", objDesc) && ok
	return ok
}

func (r *runner) evaluatePredicates(world map[string]interface{}) {
	var allFuncDefs []*gojq.FuncDef
	var allPreds []*parser.ParsedQuery

	r.test.forEachScopeTopDown(func(t *Test) {
		allFuncDefs = append(allFuncDefs, t.funcDefs...)
		for _, pred := range t.predicates {
			predWithFuncs := pred.Copy()
			predWithFuncs.FuncDefs = make([]*gojq.FuncDef, 0, len(allFuncDefs)+len(pred.FuncDefs))
			predWithFuncs.FuncDefs = append(predWithFuncs.FuncDefs, allFuncDefs...)
			predWithFuncs.FuncDefs = append(predWithFuncs.FuncDefs, pred.FuncDefs...)
			allPreds = append(allPreds, predWithFuncs)
		}
	})

	for _, pred := range allPreds {
		code, err := compiler.Compile(pred.Query, gojq.WithVariables([]string{"$_"}))

		if !r.Assert().NoErrorf(err, "failed to compile predicate %q", pred) {
			continue
		}

		worldCopy := runtime.DeepCopyJSON(world)
		iter := code.Run(worldCopy, worldCopy)
		hadElem := false
		var errMsgs []string
		for result, ok := iter.Next(); ok; result, ok = iter.Next() {
			hadElem = true
			err, _ := result.(error)
			if errors.Is(err, logic.ErrAssumptionViolation) {
				continue
			}
			if err != nil {
				errMsgs = append(errMsgs, err.Error())
			} else if !logic.Truthy(result) {
				errMsgs = append(errMsgs, fmt.Sprintf("evaluated to falsy result %v", result))
			}
		}
		if !hadElem {
			errMsgs = append(errMsgs, "evaluated to empty sequence")
		}
		if len(errMsgs) == 0 {
			continue
		}
		var fullMsg strings.Builder
		fullMsg.WriteString("predicate")
		if sctx := pred.SourceCtx; !sctx.IsZero() {
			fmt.Fprintf(&fullMsg, " at %s", sctx)
		}
		fmt.Fprintf(&fullMsg, ":\n  %s\nerrors:\n", pred.Source)
		for _, errMsg := range errMsgs {
			fmt.Fprintf(&fullMsg, "  %s\n", errMsg)
		}
		r.Assert().Failf(fullMsg.String(), "error(s) evaluating predicate %q", pred)
	}
}
