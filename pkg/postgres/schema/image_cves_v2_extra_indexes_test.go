package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageCvesV2CoveringIndexIsRegistered(t *testing.T) {
	const indexName = "imagecvesv2_severity_state_isfixable_cve"
	for _, idx := range GetAllIndexDefinitions() {
		if idx.Name == indexName {
			require.NotNil(t, idx)
			assert.Contains(t, idx.CreateSQL, "(severity, state, isfixable, cvebaseinfo_cve)")
			return
		}
	}
	t.Fatalf("index %q is not part of the reconciled index definitions", indexName)
}
