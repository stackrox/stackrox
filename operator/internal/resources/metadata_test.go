package resources

import (
	"maps"
	"strings"
	"testing"

	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func newTestResourceContext(customize *platform.CustomizeSpec, component string) *ResourceContext[*platform.Central] {
	central := &platform.Central{ObjectMeta: metav1.ObjectMeta{Name: "stackrox-central-services", Namespace: "stackrox"}}
	rc := &RenderContext[*platform.Central]{
		CR:        central,
		Customize: customize,
		Chart: ChartIdentity{
			Name:       "stackrox-central-services",
			Version:    "1.23.4",
			AppVersion: "1.2.3",
			PartOf:     "stackrox-central-services",
		},
	}
	return &ResourceContext[*platform.Central]{
		ComponentContext: &ComponentContext[*platform.Central]{RenderContext: rc, Component: component},
		Kind:             "role",
		Name:             "test-role",
	}
}

// The expected values were taken from the output of the chart templates (srox.labels, srox.annotations,
// srox.podLabels, srox.podAnnotations).
var (
	expectedDefaultLabels = map[string]string{
		"app.kubernetes.io/component":  "central",
		"app.kubernetes.io/instance":   "stackrox-central-services",
		"app.kubernetes.io/managed-by": "Helm",
		"app.kubernetes.io/name":       "stackrox",
		"app.kubernetes.io/part-of":    "stackrox-central-services",
		"app.kubernetes.io/version":    "1.2.3",
		"helm.sh/chart":                "stackrox-central-services-1.23.4",
	}
	expectedDefaultAnnotations = map[string]string{
		"email":                          "support@stackrox.com",
		"meta.helm.sh/release-name":      "stackrox-central-services",
		"meta.helm.sh/release-namespace": "stackrox",
		"owner":                          "stackrox",
	}
	testCustomize = &platform.CustomizeSpec{
		Labels:      map[string]string{"app.kubernetes.io/name": "custom", "foo": "bar", "extra": "customized"},
		Annotations: map[string]string{"owner": "me", "extra": "customized"},
	}
	testExtra = map[string]string{"extra": "extra-value"}
)

func withEntries(m map[string]string, kvs ...string) map[string]string {
	result := maps.Clone(m)
	for i := 0; i < len(kvs); i += 2 {
		result[kvs[i]] = kvs[i+1]
	}
	return result
}

func without(m map[string]string, keys ...string) map[string]string {
	result := maps.Clone(m)
	for _, k := range keys {
		delete(result, k)
	}
	return result
}

func TestLabels(t *testing.T) {
	cases := map[string]struct {
		customize *platform.CustomizeSpec
		component string
		extra     map[string]string
		expected  map[string]string
	}{
		"defaults": {
			component: "central",
			expected:  expectedDefaultLabels,
		},
		"no component": {
			expected: without(expectedDefaultLabels, "app.kubernetes.io/component"),
		},
		"extra labels": {
			component: "central",
			extra:     testExtra,
			expected:  withEntries(expectedDefaultLabels, "extra", "extra-value"),
		},
		"customize overrides defaults and extra labels": {
			customize: testCustomize,
			component: "central",
			extra:     testExtra,
			expected:  withEntries(expectedDefaultLabels, "app.kubernetes.io/name", "custom", "foo", "bar", "extra", "customized"),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.expected, newTestResourceContext(c.customize, c.component).Labels(c.extra))
		})
	}
}

func TestPodLabels(t *testing.T) {
	c := newTestResourceContext(testCustomize, "central")
	expected := withEntries(expectedDefaultLabels,
		"sidecar.istio.io/inject", "false",
		"app.kubernetes.io/name", "custom",
		"foo", "bar",
		// For pods, extra labels override customized labels.
		"extra", "extra-value")
	assert.Equal(t, expected, c.PodLabels(testExtra))
}

func TestAnnotations(t *testing.T) {
	cases := map[string]struct {
		customize *platform.CustomizeSpec
		extra     map[string]string
		expected  map[string]string
	}{
		"defaults": {
			expected: expectedDefaultAnnotations,
		},
		"extra annotations": {
			extra:    testExtra,
			expected: withEntries(expectedDefaultAnnotations, "extra", "extra-value"),
		},
		"customize overrides defaults and extra annotations": {
			customize: testCustomize,
			extra:     testExtra,
			expected:  withEntries(expectedDefaultAnnotations, "owner", "me", "extra", "customized"),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.expected, newTestResourceContext(c.customize, "central").Annotations(c.extra))
		})
	}
}

func TestPodAnnotations(t *testing.T) {
	c := newTestResourceContext(testCustomize, "central")
	// For pods, extra annotations override customized annotations, as observed for the central-db pod's
	// `openshift.io/required-scc` annotation.
	expected := withEntries(expectedDefaultAnnotations, "owner", "me", "extra", "extra-value")
	assert.Equal(t, expected, c.PodAnnotations(testExtra))
}

func TestObjectMeta(t *testing.T) {
	c := newTestResourceContext(nil, "central")
	meta := c.ObjectMeta(nil, nil)
	assert.Equal(t, "test-role", meta.Name)
	assert.Equal(t, "stackrox", meta.Namespace)
	assert.Equal(t, expectedDefaultLabels, meta.Labels)
	assert.Equal(t, expectedDefaultAnnotations, meta.Annotations)
}

func TestChartLabel(t *testing.T) {
	cases := map[string]struct {
		chart    ChartIdentity
		expected string
	}{
		"plain version": {
			chart:    ChartIdentity{Name: "stackrox-central-services", Version: "4.10.0"},
			expected: "stackrox-central-services-4.10.0",
		},
		"build metadata": {
			chart:    ChartIdentity{Name: "stackrox-central-services", Version: "4.10.0+abc"},
			expected: "stackrox-central-services-4.10.0_abc",
		},
		"truncated to 63 characters": {
			chart:    ChartIdentity{Name: strings.Repeat("a", 57), Version: "1.2.34"},
			expected: strings.Repeat("a", 57) + "-1.2.3",
		},
		"truncation removes trailing non-alphanumeric characters": {
			chart:    ChartIdentity{Name: strings.Repeat("a", 60), Version: "1.2.3"},
			expected: strings.Repeat("a", 60) + "-1",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			label := chartLabel(c.chart)
			assert.Equal(t, c.expected, label)
			assert.LessOrEqual(t, len(label), 63)
		})
	}
}
