package render_test

import (
	"testing"

	centralReconciler "github.com/stackrox/rox/operator/internal/central/reconciler"
	"github.com/stackrox/rox/operator/internal/render"
	securedClusterReconciler "github.com/stackrox/rox/operator/internal/securedcluster/reconciler"
	"github.com/stackrox/rox/pkg/crtest"
	flavorUtils "github.com/stackrox/rox/pkg/images/defaults/testutils"
	"github.com/stretchr/testify/require"
)

func TestCentralSmoke(t *testing.T) {
	runSuite(t, "testdata/crtest/central", centralReconciler.NewPipeline)
}

func TestSecuredClusterSmoke(t *testing.T) {
	runSuite(t, "testdata/crtest/securedcluster", securedClusterReconciler.NewPipeline)
}

func runSuite(t *testing.T, dir string, newPipeline render.PipelineFactory) {
	suite, err := crtest.NewLoader(dir).LoadSuite()
	require.NoError(t, err)
	suite.Run(t, &crtest.Target{
		Renderer: render.NewCRTestRenderer(newPipeline, flavorUtils.MakeImageFlavorForTest(t)),
	})
}
