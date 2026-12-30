package e2etests

import (
	"context"
	"fmt"
	"slices"
	"testing"

	vuln "github.com/stackrox/rox/scanner/matcher/updater/vuln"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVulnerabilityBundleNamesUnique verifies that the vulnerability bundle
// files loaded into the Scanner V4 DB normalize to unique bundle names.
//
// Central aggregates per bundle name and keeps the newest timestamp on
// duplicates, so two bundle files sharing a normalized name would silently
// drop one source from System Health.
//
// The test requires a Scanner V4 DB with vulnerability data loaded; see
// TestVulnerabilityBundleUpdates for an example invocation.
func TestVulnerabilityBundleNamesUnique(t *testing.T) {
	store := connectMatcherMetadataStore(t)

	t.Log("Querying vulnerability bundle update times")
	updates, err := store.GetVulnerabilityUpdates(context.Background())
	require.NoError(t, err)
	require.NotEmptyf(t, updates,
		"No vulnerability bundle update times found, verify vulnerability data has been loaded into Scanner V4 DB")

	// keysByName groups the raw bundle keys by the bundle name they normalize
	// to, so that collisions can be reported with their full context.
	keysByName := make(map[string][]string, len(updates))
	for key := range updates {
		name := vuln.BundleName(key)
		keysByName[name] = append(keysByName[name], key)
	}

	collisions := make([]string, 0)
	for name, keys := range keysByName {
		if len(keys) > 1 {
			slices.Sort(keys)
			collisions = append(collisions, fmt.Sprintf("%s <- %v", name, keys))
		}
	}
	slices.Sort(collisions)
	assert.Empty(t, collisions,
		"Bundle names must be unique; Central aggregates per bundle name and keeps the newest timestamp on "+
			"duplicates, so these sources would be silently dropped from System Health")
}
