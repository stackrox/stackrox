//go:build sql_integration

package imagecve

import (
	"context"
	"testing"

	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/set"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDistroTuplesForCVE verifies the bucket query returns exactly one representative row per
// distinct operating system for a CVE and that the representatives unmarshal correctly.
func (s *ImageCVEViewTestSuite) TestDistroTuplesForCVE() {
	ctx := sac.WithAllAccess(context.Background())

	// Find a fixture CVE that appears in more than one operating system so the reduction is
	// observable. CVE-2005-2541 appears in both centos:6 and debian:8 fixture images.
	const cve = "CVE-2005-2541"

	expectedOS := set.NewStringSet()
	for _, img := range s.testImages {
		for _, comp := range img.GetScan().GetComponents() {
			for _, v := range comp.GetVulns() {
				if v.GetCve() == cve {
					expectedOS.Add(img.GetScan().GetOperatingSystem())
				}
			}
		}
	}
	s.Require().GreaterOrEqual(expectedOS.Cardinality(), 2, "fixture CVE %s should appear in at least two operating systems", cve)

	tuples, err := DistroTuplesForCVE(ctx, s.testDB.DB, cve)
	require.NoError(s.T(), err)
	require.Len(s.T(), tuples, expectedOS.Cardinality())

	gotOS := set.NewStringSet()
	repIDs := set.NewStringSet()
	for _, tuple := range tuples {
		gotOS.Add(tuple.OperatingSystem)
		assert.False(s.T(), repIDs.Contains(tuple.Vuln.GetId()), "representative IDs must be distinct")
		repIDs.Add(tuple.Vuln.GetId())

		vuln := tuple.Vuln
		assert.Equal(s.T(), cve, vuln.GetCveBaseInfo().GetCve())
		assert.NotEmpty(s.T(), vuln.GetComponentId())
		assert.NotEmpty(s.T(), tuple.OperatingSystem)
	}
	assert.Equal(s.T(), expectedOS, gotOS)

	s.T().Run("unknown CVE returns nothing", func(t *testing.T) {
		tuples, err := DistroTuplesForCVE(ctx, s.testDB.DB, "CVE-1999-0000")
		assert.NoError(t, err)
		assert.Empty(t, tuples)
	})
}
