//go:build sql_integration

package imagecve

import (
	"context"
	"testing"

	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/testconsts"
	"github.com/stackrox/rox/pkg/search"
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

	osForVuln := func(cve string, fixableOnly bool) set.Set[string] {
		ret := set.NewStringSet()
		for _, img := range s.testImages {
			for _, comp := range img.GetScan().GetComponents() {
				for _, v := range comp.GetVulns() {
					if v.GetCve() != cve {
						continue
					}
					if fixableOnly && v.GetFixedBy() == "" {
						continue
					}
					ret.Add(img.GetScan().GetOperatingSystem())
				}
			}
		}
		return ret
	}

	expectedOS := osForVuln(cve, false)
	s.Require().GreaterOrEqual(expectedOS.Cardinality(), 2, "fixture CVE %s should appear in at least two operating systems", cve)

	tuples, err := DistroTuplesForCVE(ctx, s.testDB.DB, cve, nil)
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
		tuples, err := DistroTuplesForCVE(ctx, s.testDB.DB, "CVE-1999-0000", nil)
		assert.NoError(t, err)
		assert.Empty(t, tuples)
	})

	s.T().Run("namespace scope query restricts the buckets through image joins", func(t *testing.T) {
		// deployments in the fixture put image[1] in namespaceA (twice, on cluster1 and cluster2)
		// and namespaceB; image[2] is only in namespaceB.
		nsA := search.NewQueryBuilder().AddExactMatches(search.Namespace, testconsts.NamespaceA).ProtoQuery()
		tuplesA, err := DistroTuplesForCVE(ctx, s.testDB.DB, "CVE-2005-2541", nsA)
		require.NoError(s.T(), err)
		for _, tuple := range tuplesA {
			assert.Equal(s.T(), s.testImages[1].GetScan().GetOperatingSystem(), tuple.OperatingSystem)
		}

		// namespaceB covers image[1] and image[2], both centos:6; the debian:8 image is not
		// deployed anywhere, so its bucket must be excluded from every namespace scope here.
		nsB := search.NewQueryBuilder().AddExactMatches(search.Namespace, testconsts.NamespaceB).ProtoQuery()
		tuplesB, err := DistroTuplesForCVE(ctx, s.testDB.DB, "CVE-2005-2541", nsB)
		require.NoError(s.T(), err)
		gotOSB := set.NewStringSet()
		for _, tuple := range tuplesB {
			gotOSB.Add(tuple.OperatingSystem)
		}
		assert.Equal(t, set.NewStringSet(s.testImages[1].GetScan().GetOperatingSystem(), s.testImages[2].GetScan().GetOperatingSystem()), gotOSB)
		assert.NotContains(t, gotOSB, s.testImages[3].GetScan().GetOperatingSystem())
	})

	s.T().Run("scope query restricts the buckets", func(t *testing.T) {
		// CVE-2016-4975 is fixable in debian:8 fixture images but not in centos:6.
		const scopedCVE = "CVE-2016-4975"
		fixableScope := search.NewQueryBuilder().AddBools(search.Fixable, true).ProtoQuery()

		expectedFixableOS := osForVuln(scopedCVE, true)
		expectedAllOS := osForVuln(scopedCVE, false)
		s.Require().NotEmpty(expectedFixableOS, "fixture CVE %s should be fixable in at least one operating system", scopedCVE)
		s.Require().Greater(expectedAllOS.Cardinality(), expectedFixableOS.Cardinality(), "fixture CVE %s should exercise partial fixability", scopedCVE)

		tuples, err := DistroTuplesForCVE(ctx, s.testDB.DB, scopedCVE, fixableScope)
		require.NoError(s.T(), err)
		gotOS := set.NewStringSet()
		for _, tuple := range tuples {
			gotOS.Add(tuple.OperatingSystem)
			assert.Equal(s.T(), scopedCVE, tuple.Vuln.GetCveBaseInfo().GetCve())
		}
		assert.Equal(s.T(), expectedFixableOS, gotOS)
	})
}
