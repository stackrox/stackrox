package resources

import (
	"maps"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	maxLabelValueLength = 63
	// helmReleaseService is the value of `.Release.Service` in Helm templates.
	helmReleaseService = "Helm"
)

var trailingNonAlphanumericRegex = regexp.MustCompile(`[^a-zA-Z0-9]+$`)

// Labels returns the labels for the resource: the default labels, then extraLabels, then the CR's customized
// labels, each overriding the previous ones.
func (c *ResourceContext[T]) Labels(extraLabels map[string]string) map[string]string {
	labels := c.defaultLabels()
	maps.Copy(labels, extraLabels)
	maps.Copy(labels, c.customizeLabels())
	return labels
}

// PodLabels returns the labels for the pod template of the resource (a workload). Unlike in Labels, extraLabels
// override the CR's customized labels, like in the chart templates.
func (c *ResourceContext[T]) PodLabels(extraLabels map[string]string) map[string]string {
	labels := map[string]string{"sidecar.istio.io/inject": "false"}
	maps.Copy(labels, c.defaultLabels())
	maps.Copy(labels, c.customizeLabels())
	maps.Copy(labels, extraLabels)
	return labels
}

// Annotations returns the annotations for the resource: the default annotations, then extraAnnotations, then the
// CR's customized annotations, each overriding the previous ones.
func (c *ResourceContext[T]) Annotations(extraAnnotations map[string]string) map[string]string {
	annotations := c.defaultAnnotations()
	maps.Copy(annotations, extraAnnotations)
	maps.Copy(annotations, c.customizeAnnotations())
	return annotations
}

// PodAnnotations returns the annotations for the pod template of the resource (a workload). Unlike in
// Annotations, extraAnnotations override the CR's customized annotations, like in the chart templates.
func (c *ResourceContext[T]) PodAnnotations(extraAnnotations map[string]string) map[string]string {
	annotations := c.defaultAnnotations()
	maps.Copy(annotations, c.customizeAnnotations())
	maps.Copy(annotations, extraAnnotations)
	return annotations
}

// ObjectMeta returns the metadata for the resource: its name, namespace, labels and annotations.
func (c *ResourceContext[T]) ObjectMeta(extraLabels, extraAnnotations map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:        c.Name,
		Namespace:   c.Namespace(),
		Labels:      c.Labels(extraLabels),
		Annotations: c.Annotations(extraAnnotations),
	}
}

func (c *ResourceContext[T]) defaultLabels() map[string]string {
	labels := map[string]string{
		"app.kubernetes.io/name":       "stackrox",
		"app.kubernetes.io/managed-by": helmReleaseService,
		"helm.sh/chart":                chartLabel(c.Chart),
		"app.kubernetes.io/instance":   c.ReleaseName(),
		"app.kubernetes.io/version":    c.Chart.AppVersion,
		"app.kubernetes.io/part-of":    c.Chart.PartOf,
	}
	if c.Component != "" {
		labels["app.kubernetes.io/component"] = c.Component
	}
	return labels
}

func (c *ResourceContext[T]) defaultAnnotations() map[string]string {
	return map[string]string{
		"meta.helm.sh/release-namespace": c.Namespace(),
		"meta.helm.sh/release-name":      c.ReleaseName(),
		"owner":                          "stackrox",
		"email":                          "support@stackrox.com",
	}
}

func (c *ResourceContext[T]) customizeLabels() map[string]string {
	if c.Customize == nil {
		return nil
	}
	return c.Customize.Labels
}

func (c *ResourceContext[T]) customizeAnnotations() map[string]string {
	if c.Customize == nil {
		return nil
	}
	return c.Customize.Annotations
}

// chartLabel returns the value of the `helm.sh/chart` label, which must be a valid label value.
func chartLabel(chart ChartIdentity) string {
	label := chart.Name + "-" + strings.ReplaceAll(chart.Version, "+", "_")
	if len(label) > maxLabelValueLength {
		label = trailingNonAlphanumericRegex.ReplaceAllString(label[:maxLabelValueLength], "")
	}
	return label
}
