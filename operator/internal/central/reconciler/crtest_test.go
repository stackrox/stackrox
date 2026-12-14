package reconciler_test

import (
	"testing"

	"github.com/stackrox/rox/operator/internal/central/reconciler"
	"github.com/stackrox/rox/operator/internal/render"
	"github.com/stackrox/rox/pkg/crtest"
	flavorUtils "github.com/stackrox/rox/pkg/images/defaults/testutils"
	"github.com/stretchr/testify/require"
)

// TestRendering runs the crtest suite for the Central pipeline, see pkg/crtest.
func TestRendering(t *testing.T) {
	suite, err := crtest.NewLoader("testdata/crtest").LoadSuite()
	require.NoError(t, err)
	suite.Run(t, &crtest.Target{
		Renderer: render.NewCRTestRenderer(reconciler.NewPipeline, flavorUtils.MakeImageFlavorForTest(t)),
	})
}
