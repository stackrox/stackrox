package render_test

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pmezard/go-difflib/difflib"
	platform "github.com/stackrox/rox/operator/api/v1alpha1"
	centralReconciler "github.com/stackrox/rox/operator/internal/central/reconciler"
	"github.com/stackrox/rox/operator/internal/reconciler"
	"github.com/stackrox/rox/operator/internal/render"
	flavorUtils "github.com/stackrox/rox/pkg/images/defaults/testutils"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// compareModesEnvVar holds the files or directories with CRs to compare, separated by colons.
const compareModesEnvVar = "COMPARE_RENDER_MODES"

// TestCompareRenderingModes is a tool for the manual, one-time comparison of the Helm and Go rendering modes
// before a migrated template is deleted (see image/templates/GO_DEFINED_RESOURCES_PLAN.md). It renders every
// Central CR found in the given files in both modes, and reports differences between the release objects.
//
//	COMPARE_RENDER_MODES=operator/config/samples:operator/tests/central \
//	  go test ./operator/internal/render/ -run TestCompareRenderingModes -v
//
// Files that are not plain YAML, or CRs that cannot be rendered (e.g. partial objects in kuttl assert files),
// are reported and skipped.
func TestCompareRenderingModes(t *testing.T) {
	paths := os.Getenv(compareModesEnvVar)
	if paths == "" {
		t.Skipf("set %s to run this comparison", compareModesEnvVar)
	}
	// Paths are relative to the repository root.
	require.NoError(t, os.Chdir("../../.."))

	var files []string
	for p := range strings.SplitSeq(paths, ":") {
		require.NoError(t, filepath.WalkDir(p, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".yaml") {
				files = append(files, path)
			}
			return err
		}))
	}

	var compared, identical, skipped int
	for _, file := range files {
		for i, cr := range readCentralCRs(t, file) {
			if cr.GetNamespace() == "" {
				cr.SetNamespace("stackrox")
			}
			for _, cluster := range clusterVariants {
				desc := fmt.Sprintf("%s#%d (%s) on %s", file, i, cr.GetName(), cluster.name)
				diff, err := compareModes(t, cr, cluster)
				if err != nil {
					t.Logf("SKIPPED %s: %v", desc, err)
					skipped++
					continue
				}
				compared++
				if diff == "" {
					identical++
					t.Logf("IDENTICAL %s", desc)
					continue
				}
				t.Errorf("DIFFERENT %s:\n%s", desc, diff)
			}
		}
	}
	t.Logf("compared %d CRs: %d identical, %d different; %d skipped", compared, identical, compared-identical, skipped)
}

type clusterVariant struct {
	name        string
	apiVersions []string
}

// clusterVariants are the clusters each CR is rendered for: Helm's default (vanilla Kubernetes), and OpenShift.
var clusterVariants = []clusterVariant{
	{name: "Kubernetes"},
	{name: "OpenShift", apiVersions: append(append([]string{}, chartutil.DefaultCapabilities.APIVersions...),
		"route.openshift.io/v1", "config.openshift.io/v1", "console.openshift.io/v1",
		"security.openshift.io/v1", "monitoring.coreos.com/v1")},
}

// referencedSecrets returns placeholder secrets for the password secrets referenced by the CR, which the
// operator requires to exist.
func referencedSecrets(cr *unstructured.Unstructured) []*unstructured.Unstructured {
	var secrets []*unstructured.Unstructured
	for _, path := range [][]string{
		{"spec", "central", "adminPasswordSecret", "name"},
		{"spec", "central", "db", "passwordSecret", "name"},
	} {
		name, _, _ := unstructured.NestedString(cr.Object, path...)
		if name == "" {
			continue
		}
		secret := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Secret",
			"metadata":   map[string]interface{}{"name": name, "namespace": cr.GetNamespace()},
			"data":       map[string]interface{}{"password": "cGxhY2Vob2xkZXI="}, // #nosec G101 -- placeholder test value
		}}
		secrets = append(secrets, secret)
	}
	return secrets
}

func readCentralCRs(t *testing.T, file string) []*unstructured.Unstructured {
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	var crs []*unstructured.Unstructured
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		obj := &unstructured.Unstructured{}
		if err := decoder.Decode(&obj.Object); err != nil {
			if err != io.EOF {
				t.Logf("SKIPPED %s: not plain YAML: %v", file, err)
			}
			break
		}
		if obj.GroupVersionKind() == platform.CentralGVK {
			unstructured.RemoveNestedField(obj.Object, "status")
			crs = append(crs, obj)
		}
	}
	return crs
}

// compareModes renders the CR in Helm mode (Go rendering disabled via annotation), then in Go mode (the default)
// against the same cluster state (so that generated secrets are reused), and returns a diff of the release objects.
func compareModes(t *testing.T, cr *unstructured.Unstructured, cluster clusterVariant) (string, error) {
	opts := render.Options{
		Flavor:      flavorUtils.MakeImageFlavorForTest(t),
		APIVersions: cluster.apiVersions,
		Objects:     referencedSecrets(cr),
	}
	helmCR := cr.DeepCopy()
	annotations := helmCR.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[reconciler.GoRenderingDisabledAnnotation] = "true"
	helmCR.SetAnnotations(annotations)
	helmResult, err := render.Render(t.Context(), centralReconciler.NewPipeline, helmCR, opts)
	if err != nil {
		return "", err
	}

	goCR := cr.DeepCopy()
	unstructured.RemoveNestedField(goCR.Object, "metadata", "annotations", reconciler.GoRenderingDisabledAnnotation)
	opts.Objects = append(opts.Objects, helmResult.CreatedObjects...)
	goResult, err := render.Render(t.Context(), centralReconciler.NewPipeline, goCR, opts)
	if err != nil {
		return "", fmt.Errorf("rendering in Go mode: %w", err)
	}

	helmObjs, err := manifestsByKey(helmResult.ReleaseObjects)
	if err != nil {
		return "", fmt.Errorf("in Helm mode: %w", err)
	}
	goObjs, err := manifestsByKey(goResult.ReleaseObjects)
	if err != nil {
		// Not a reason to skip the CR: this indicates a broken template guard.
		return fmt.Sprintf("in Go mode: %v\n", err), nil
	}
	keys := make([]string, 0, len(helmObjs))
	for key := range helmObjs {
		keys = append(keys, key)
	}
	for key := range goObjs {
		if _, ok := helmObjs[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	var sb strings.Builder
	for _, key := range keys {
		if helmObjs[key] == goObjs[key] {
			continue
		}
		diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
			A:        difflib.SplitLines(helmObjs[key]),
			B:        difflib.SplitLines(goObjs[key]),
			FromFile: "helm/" + key,
			ToFile:   "go/" + key,
			Context:  3,
		})
		if err != nil {
			return "", err
		}
		sb.WriteString(diff)
	}
	return sb.String(), nil
}

// manifestsByKey returns the YAML of the given objects by kind, namespace and name. Duplicate objects (e.g., an
// object rendered both by a template and by Go code) are an error.
func manifestsByKey(objs []*unstructured.Unstructured) (map[string]string, error) {
	result := make(map[string]string, len(objs))
	for _, obj := range objs {
		key := fmt.Sprintf("%s/%s/%s", obj.GetKind(), obj.GetNamespace(), obj.GetName())
		if _, ok := result[key]; ok {
			return nil, fmt.Errorf("duplicate object %s", key)
		}
		data, err := yaml.Marshal(obj.Object)
		if err != nil {
			return nil, err
		}
		result[key] = string(data)
	}
	return result, nil
}
