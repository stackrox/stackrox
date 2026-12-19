//go:build sql_integration

package imagecve

import (
	"testing"

	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/sac/testconsts"
	"github.com/stackrox/rox/pkg/sac/testutils"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/require"
)

func (s *ImageCVEViewTestSuite) TestDistroOccurrences() {
	const cve = "CVE-2005-2541"
	contexts := testutils.GetNamespaceScopedTestContexts(s.T().Context(), s.T(), resources.Image)
	for name, tc := range map[string]struct {
		access, namespace string
		images            []testImage
	}{
		"unrestricted":        {testutils.UnrestrictedReadCtx, "", s.testImages},
		"namespace predicate": {testutils.UnrestrictedReadCtx, testconsts.NamespaceA, s.testImages[1:2]},
		"restricted access":   {testutils.Cluster1NamespaceAReadWriteCtx, "", s.testImages[1:2]},
		"excluded namespace":  {testutils.Cluster1NamespaceAReadWriteCtx, testconsts.NamespaceB, nil},
		"empty access scope":  {testutils.Cluster1NamespaceBReadWriteCtx, "", nil},
	} {
		s.T().Run(name, func(t *testing.T) {
			q := search.NewQueryBuilder().AddExactMatches(search.CVE, cve)
			if tc.namespace != "" {
				q.AddExactMatches(search.Namespace, tc.namespace)
			}
			rows, err := s.cveView.GetDistroOccurrences(contexts[tc.access], q.ProtoQuery())
			require.NoError(t, err)
			var expected, actual []string
			for _, img := range tc.images {
				for _, comp := range img.GetScan().GetComponents() {
					for _, v := range comp.GetVulns() {
						if v.GetCve() == cve {
							expected = append(expected, img.GetId()+" "+img.GetScan().GetOperatingSystem())
						}
					}
				}
			}
			if len(tc.images) > 0 {
				require.NotEmpty(t, expected)
			}
			seen := make(map[string]bool)
			for _, row := range rows {
				require.Equal(t, cve, row.Vuln.GetCveBaseInfo().GetCve())
				require.False(t, seen[row.Vuln.GetId()])
				seen[row.Vuln.GetId()] = true
				id := row.Vuln.GetImageId()
				if features.FlattenImageData.Enabled() {
					id = row.Vuln.GetImageIdV2()
				}
				actual = append(actual, id+" "+row.OperatingSystem)
			}
			require.ElementsMatch(t, expected, actual)
		})
	}
}
