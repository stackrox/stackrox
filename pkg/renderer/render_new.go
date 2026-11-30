package renderer

import (
	"path"
	"strings"

	"github.com/pkg/errors"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/helm/charts"
	helmUtil "github.com/stackrox/rox/pkg/helm/util"
	"github.com/stackrox/rox/pkg/images/defaults"
	"github.com/stackrox/rox/pkg/zip"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
)

func renderHelmChart(chartFiles []*loader.BufferedFile, mode mode, valuesFiles []*zip.File) ([]*zip.File, error) {
	ch, err := loader.LoadFiles(chartFiles)
	if err != nil {
		return nil, errors.Wrap(err, "failed to load central services chart")
	}

	values, err := loadAndMergeValues(valuesFiles)
	if err != nil {
		return nil, errors.Wrap(err, "loading generated values")
	}

	rendered, err := helmUtil.Render(ch, values, helmUtil.Options{
		ReleaseOptions: chartutil.ReleaseOptions{
			Name:      "stackrox-central-services",
			Namespace: "stackrox",
		},
	})
	if err != nil {
		return nil, errors.Wrap(err, "rendering Helm chart")
	}

	var renderedFiles []*zip.File
	// Filter out non-empty YAML files, and partition them into central and scanner files.
	for fileName, contents := range rendered {
		if path.Ext(fileName) != ".yaml" {
			continue
		}
		contents = strings.TrimSpace(contents)
		if contents == "" {
			continue
		}
		contents += "\n"

		subDir := "central"
		if strings.HasPrefix(path.Base(fileName), "02-scanner-v4-") {
			subDir = "scanner-v4"
		}
		renderedFiles = append(renderedFiles, zip.NewFile(path.Join(subDir, path.Base(fileName)), []byte(contents), 0))
	}

	return renderedFiles, nil
}

func renderNewBasicFiles(c Config, mode mode, imageFlavor defaults.ImageFlavor) ([]*zip.File, error) {
	helmImage := c.HelmImage
	valuesFiles, err := renderNewHelmValues(c)
	if err != nil {
		return nil, errors.Wrap(err, "rendering new helm values")
	}

	if c.K8sConfig.DeploymentFormat == v1.DeploymentFormat_HELM_VALUES {
		return valuesFiles, nil
	}

	// Helm (full) or kubectl

	chTpl, err := helmImage.GetCentralServicesChartTemplate()
	if err != nil {
		return nil, errors.Wrap(err, "failed to obtain central services chart template")
	}

	metaVals := charts.GetMetaValuesForFlavor(imageFlavor)
	metaVals.RenderMode = mode.String()
	// Modify metaVals depending on deployment format:
	metaVals.EnablePodSecurityPolicies = c.EnablePodSecurityPolicies
	metaVals.TelemetryEnabled = c.K8sConfig.Telemetry.Enabled
	metaVals.TelemetryKey = c.K8sConfig.Telemetry.StorageKey
	metaVals.TelemetryEndpoint = c.K8sConfig.Telemetry.StorageEndpoint
	// First we run the chart through meta-templating with KubectlOutput=false,
	// this will yield the Helm chart to be included in the `chart` directory in the bundle.
	metaVals.KubectlOutput = false
	chartFiles, err := chTpl.InstantiateRaw(metaVals)
	if err != nil {
		return nil, errors.Wrap(err, "failed to instantiate central services chart template as a Helm chart")
	}
	var helmChartFiles []*zip.File
	helmChartFiles = append(helmChartFiles, valuesFiles...)
	helmChartFiles = append(helmChartFiles, withPrefix("chart", convertBufferedFiles(chartFiles))...)

	if c.K8sConfig.DeploymentFormat == v1.DeploymentFormat_HELM {
		return helmChartFiles, nil
	}

	// Now we allow KubectlOutput to be true, depending on the DeploymentFormant, this will be used for
	// assembling the remaining parts of the bundle, which is not simply the Helm chart.
	metaVals.KubectlOutput = c.K8sConfig.DeploymentFormat == v1.DeploymentFormat_KUBECTL
	if metaVals.KubectlOutput {
		metaVals.AutoSensePodSecurityPolicies = false
	}
	chartFiles, err = chTpl.InstantiateRaw(metaVals)
	if err != nil {
		return nil, errors.Wrap(err, "failed to instantiate central services chart template")
	}

	if c.K8sConfig.DeploymentFormat != v1.DeploymentFormat_KUBECTL {
		return nil, errors.Errorf("unsupported deployment format %v", c.K8sConfig.DeploymentFormat)
	}

	renderedFiles, err := renderHelmChart(chartFiles, mode, valuesFiles)
	if err != nil {
		return nil, errors.Wrap(err, "rendering helm chart")
	}

	return renderedFiles, nil
}

func renderNew(c Config, mode mode, imageFlavor defaults.ImageFlavor) ([]*zip.File, error) {
	var allFiles []*zip.File

	basicFiles, err := renderNewBasicFiles(c, mode, imageFlavor)
	if err != nil {
		return nil, errors.Wrap(err, "rendering basic output files")
	}
	allFiles = append(allFiles, basicFiles...)

	return allFiles, nil
}
