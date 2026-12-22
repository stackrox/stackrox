package crtest

import (
	"github.com/itchyny/gojq"
	"github.com/stackrox/rox/pkg/crtest/internal/parser"
)

// RawDict is an alias for map[string]interface{}, that is needed because `yaml.Unmarshal` and `json.Unmarshal` differ
// in that the latter will never produce int values, while the former may.
type RawDict map[string]interface{}

// Test defines a crtest test. A Test can be regarded as the equivalent of the *testing.T scope of a Go unit test.
// Tests are scoped, and a test may either define concrete expectations, or contain an arbitrary number of nested tests.
// See README.md in this directory for a more detailed explanation.
type Test struct {
	// Public section - fields settable via YAML

	Name string `json:"name,omitempty" yaml:"name,omitempty"`

	// CR is a fragment of the custom resource under test. Fragments are merged along the test hierarchy, with
	// fragments of nested tests taking precedence.
	CR RawDict `json:"cr,omitempty" yaml:"cr,omitempty"`
	// Set allows setting individual CR fields via dot-separated key paths (e.g., `spec.central.telemetry.enabled`).
	Set RawDict `json:"set,omitempty" yaml:"set,omitempty"`
	// Env describes the environment of the system under test (e.g., operator configuration that is not part of the
	// CR). It is merged along the test hierarchy like CR, and interpreted by the Renderer.
	Env RawDict `json:"env,omitempty" yaml:"env,omitempty"`

	Defs    string       `json:"defs,omitempty" yaml:"defs,omitempty"`
	Cluster *ClusterSpec `json:"cluster,omitempty" yaml:"cluster,omitempty"`

	Expect      string `json:"expect,omitempty" yaml:"expect,omitempty"`
	ExpectError *bool  `json:"expectError,omitempty" yaml:"expectError,omitempty"`

	Tests []*Test `json:"tests,omitempty" yaml:"tests,omitempty"`

	// Private section - the following fields are never set in the YAML, they are always populated by initialize
	// or during YAML parsing.
	parent *Test

	funcDefs   []*gojq.FuncDef
	predicates []*parser.ParsedQuery

	defsSrcCtx   parser.SourceContext
	expectSrcCtx parser.SourceContext
}

// ClusterSpec specifies the model of the cluster the CR is reconciled in.
type ClusterSpec struct {
	// Namespace is the namespace of the CR under test, unless the CR specifies one itself.
	Namespace string `json:"namespace,omitempty" yaml:"namespace,omitempty"`
	// KubeVersion is the Kubernetes version of the cluster (e.g., `v1.31.0`).
	KubeVersion string `json:"kubeVersion,omitempty" yaml:"kubeVersion,omitempty"`

	// AvailableSchemas are the names of schemas that are available on the cluster (i.e., that rendered objects must
	// pass validation against, but that are not necessarily discoverable).
	AvailableSchemas []string `json:"availableSchemas,omitempty" yaml:"availableSchemas,omitempty"`
	// VisibleSchemas are the names of schemas that are available on the cluster AND discoverable (i.e., part of the
	// API versions passed to the Renderer).
	VisibleSchemas []string `json:"visibleSchemas,omitempty" yaml:"visibleSchemas,omitempty"`
	// APIVersions, if set, are the API versions discoverable in the cluster, replacing the API versions of the
	// visible schemas. An empty list models a cluster without any discoverable API versions.
	APIVersions *[]string `json:"apiVersions,omitempty" yaml:"apiVersions,omitempty"`
	// Objects are objects that already exist in the cluster before the CR is reconciled.
	Objects []map[string]interface{} `json:"objects,omitempty" yaml:"objects,omitempty"`

	// NoInherit indicates that schemas and objects should *not* be inherited from the enclosing scope.
	NoInherit bool `json:"noInherit,omitempty" yaml:"noInherit,omitempty"`
}
