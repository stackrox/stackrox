package crtest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// testRenderer renders a single ConfigMap reflecting its inputs, which allows testing the framework without an
// actual system under test.
func testRenderer(_ context.Context, in RenderInput) (*RenderOutput, error) {
	if fail, _, _ := unstructured.NestedBool(in.CR.Object, "spec", "fail"); fail {
		return nil, errors.New("failure requested by test")
	}

	data := map[string]interface{}{
		"kubeVersion":     in.KubeVersion,
		"openshift":       strconv.FormatBool(slices.Contains(in.APIVersions, "route.openshift.io/v1")),
		"existingObjects": strconv.Itoa(len(in.Objects)),
	}
	if in.APIVersions != nil {
		data["apiVersions"] = strconv.Itoa(len(in.APIVersions))
	}
	if replicas, found, _ := unstructured.NestedFieldNoCopy(in.CR.Object, "spec", "replicas"); found {
		data["replicas"] = fmt.Sprint(replicas)
	}
	if flavor, ok := in.Env["flavor"].(string); ok {
		data["flavor"] = flavor
	}

	cm := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]interface{}{
			"name":      in.CR.GetName() + "-config",
			"namespace": in.CR.GetNamespace(),
		},
		"data": data,
	}}

	cr := in.CR.DeepCopy()
	if err := unstructured.SetNestedField(cr.Object, true, "status", "observed"); err != nil {
		return nil, err
	}
	return &RenderOutput{Objects: []*unstructured.Unstructured{cm}, CR: cr}, nil
}

func TestFramework(t *testing.T) {
	suite, err := NewLoader("testdata/suite").LoadSuite()
	require.NoError(t, err)

	suite.Run(t, &Target{Renderer: RendererFunc(testRenderer)})
}

func TestMergeDicts(t *testing.T) {
	cases := map[string]struct {
		dst, src, expected map[string]interface{}
	}{
		"nil inputs": {
			expected: map[string]interface{}{},
		},
		"nested merge": {
			dst:      map[string]interface{}{"a": map[string]interface{}{"b": int64(1), "c": int64(2)}},
			src:      map[string]interface{}{"a": map[string]interface{}{"c": int64(3), "d": int64(4)}},
			expected: map[string]interface{}{"a": map[string]interface{}{"b": int64(1), "c": int64(3), "d": int64(4)}},
		},
		"non-map replaces map": {
			dst:      map[string]interface{}{"a": map[string]interface{}{"b": int64(1)}},
			src:      map[string]interface{}{"a": "x"},
			expected: map[string]interface{}{"a": "x"},
		},
		"nil removes key": {
			dst:      map[string]interface{}{"a": int64(1), "b": int64(2)},
			src:      map[string]interface{}{"a": nil},
			expected: map[string]interface{}{"b": int64(2)},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, c.expected, mergeDicts(c.dst, c.src))
		})
	}
}
