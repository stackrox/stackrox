package securedclusterservices

import (
	"testing"

	"github.com/stackrox/rox/image"
	"github.com/stackrox/rox/pkg/helm/charts"
	helmChartTestUtils "github.com/stackrox/rox/pkg/helm/charts/testutils"
	"github.com/stackrox/rox/pkg/version/testutils"
)

// TestWithOperatorInstalledChart renders the chart as the operator embeds it,
// which is the only installation method that deploys the OpenShift console
// plugin and thereby exercises its dependency on the Sensor Central proxy.
func TestWithOperatorInstalledChart(t *testing.T) {
	testutils.SetVersion(t, testutils.GetExampleVersion(t))

	helmChartTestUtils.RunHelmTestSuite(t, "testdata/helmtest-operator", image.SecuredClusterServicesChartPrefix, helmChartTestUtils.RunHelmTestSuiteOpts{
		MetaValuesOverridesFunc: func(values *charts.MetaValues) {
			values.Operator = true
		},
	})
}
