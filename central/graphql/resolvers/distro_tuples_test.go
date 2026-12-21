package resolvers

import (
	"testing"

	"github.com/stackrox/rox/central/views/imagecve"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/require"
)

func makeVuln(componentID, link, summary string, cvss float32, scoreVersion storage.CVEInfo_ScoreVersion, nvdCvss float32, nvdScoreVersion storage.CvssScoreVersion) *storage.ImageCVEV2 {
	return &storage.ImageCVEV2{
		Id:              componentID + "#0",
		ComponentId:     componentID,
		Cvss:            cvss,
		Nvdcvss:         nvdCvss,
		NvdScoreVersion: nvdScoreVersion,
		CveBaseInfo: &storage.CVEInfo{
			Cve:          "CVE-2023-0001",
			Link:         link,
			Summary:      summary,
			ScoreVersion: scoreVersion,
			Epss:         &storage.EPSS{EpssProbability: 0.5},
		},
	}
}

func TestDistinctDistroTuples(t *testing.T) {
	tests := map[string]struct {
		vulns         []*storage.ImageCVEV2
		osByComponent map[string]string
		expectedKeys  []distroTupleKey
	}{
		"reduces occurrences of same distro to one tuple": {
			vulns: []*storage.ImageCVEV2{
				makeVuln("comp1", "https://example.com/cve", "summary", 7.8, storage.CVEInfo_V3, 7.8, storage.CvssScoreVersion_V3),
				makeVuln("comp2", "https://example.com/cve", "summary", 7.8, storage.CVEInfo_V3, 7.8, storage.CvssScoreVersion_V3),
				makeVuln("comp3", "https://example.com/cve", "summary", 7.8, storage.CVEInfo_V3, 7.8, storage.CvssScoreVersion_V3),
			},
			osByComponent: map[string]string{
				"comp1": "rhel:8",
				"comp2": "rhel:8",
				"comp3": "rhel:9",
			},
			expectedKeys: []distroTupleKey{
				{operatingSystem: "rhel:8", link: "https://example.com/cve", summary: "summary", cvss: 7.8, scoreVersion: "V3", nvdCvss: 7.8, nvdScoreVersion: "V3"},
				{operatingSystem: "rhel:9", link: "https://example.com/cve", summary: "summary", cvss: 7.8, scoreVersion: "V3", nvdCvss: 7.8, nvdScoreVersion: "V3"},
			},
		},
		"keeps distinct links even in the same distro": {
			vulns: []*storage.ImageCVEV2{
				makeVuln("comp1", "https://access.redhat.com/security/cve/CVE-1", "summary", 7.8, storage.CVEInfo_V3, 0, storage.CvssScoreVersion_UNKNOWN_VERSION),
				makeVuln("comp2", "https://security-tracker.debian.org/tracker/CVE-1", "summary", 7.8, storage.CVEInfo_V3, 0, storage.CvssScoreVersion_UNKNOWN_VERSION),
			},
			osByComponent: map[string]string{
				"comp1": "rhel:9",
				"comp2": "debian:12",
			},
			expectedKeys: []distroTupleKey{
				{operatingSystem: "rhel:9", link: "https://access.redhat.com/security/cve/CVE-1", summary: "summary", cvss: 7.8, scoreVersion: "V3", nvdCvss: 0, nvdScoreVersion: "UNKNOWN_VERSION"},
				{operatingSystem: "debian:12", link: "https://security-tracker.debian.org/tracker/CVE-1", summary: "summary", cvss: 7.8, scoreVersion: "V3", nvdCvss: 0, nvdScoreVersion: "UNKNOWN_VERSION"},
			},
		},
		"keeps distinct score versions for the same score": {
			vulns: []*storage.ImageCVEV2{
				makeVuln("comp1", "https://example.com/cve", "summary", 7.8, storage.CVEInfo_V3, 7.8, storage.CvssScoreVersion_V3),
				makeVuln("comp2", "https://example.com/cve", "summary", 7.8, storage.CVEInfo_V2, 7.8, storage.CvssScoreVersion_V2),
			},
			osByComponent: map[string]string{
				"comp1": "rhel:8",
				"comp2": "rhel:8",
			},
			expectedKeys: []distroTupleKey{
				{operatingSystem: "rhel:8", link: "https://example.com/cve", summary: "summary", cvss: 7.8, scoreVersion: "V3", nvdCvss: 7.8, nvdScoreVersion: "V3"},
				{operatingSystem: "rhel:8", link: "https://example.com/cve", summary: "summary", cvss: 7.8, scoreVersion: "V2", nvdCvss: 7.8, nvdScoreVersion: "V2"},
			},
		},
		"missing component yields empty operating system": {
			vulns: []*storage.ImageCVEV2{
				makeVuln("comp1", "https://example.com/cve", "summary", 5.0, storage.CVEInfo_V3, 0, storage.CvssScoreVersion_UNKNOWN_VERSION),
			},
			osByComponent: map[string]string{},
			expectedKeys: []distroTupleKey{
				{operatingSystem: "", link: "https://example.com/cve", summary: "summary", cvss: 5.0, scoreVersion: "V3", nvdCvss: 0, nvdScoreVersion: "UNKNOWN_VERSION"},
			},
		},
		"empty input": {
			vulns:         []*storage.ImageCVEV2{},
			osByComponent: map[string]string{},
			expectedKeys:  []distroTupleKey{},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			occurrences := make([]imagecve.DistroOccurrence, 0, len(tc.vulns))
			for _, vuln := range tc.vulns {
				occurrences = append(occurrences, imagecve.DistroOccurrence{Vuln: vuln, OperatingSystem: tc.osByComponent[vuln.GetComponentId()]})
			}
			got := distinctDistroTuples(occurrences)
			gotKeys := make([]distroTupleKey, 0, len(got))
			for _, rep := range got {
				vuln := rep.Vuln
				cveBaseInfo := vuln.GetCveBaseInfo()
				gotKeys = append(gotKeys, distroTupleKey{
					operatingSystem: rep.OperatingSystem,
					link:            cveBaseInfo.GetLink(),
					summary:         cveBaseInfo.GetSummary(),
					cvss:            vuln.GetCvss(),
					scoreVersion:    cveBaseInfo.GetScoreVersion().String(),
					nvdCvss:         vuln.GetNvdcvss(),
					nvdScoreVersion: vuln.GetNvdScoreVersion().String(),
				})
			}
			require.Equal(t, tc.expectedKeys, gotKeys)
		})
	}
}

func TestOccurrenceQueryWithScope(t *testing.T) {
	cve := "CVE-2023-0001"

	t.Run("nil scope orders and limits occurrences of the requested CVE", func(t *testing.T) {
		q := occurrenceQueryWithScope(cve, nil)
		require.NotNil(t, q)
		require.Empty(t, q.GetSelects())
		require.EqualValues(t, 10_000_000, q.GetPagination().GetLimit())
		require.Zero(t, q.GetPagination().GetOffset())
		order := q.GetPagination().GetSortOptions()
		require.Len(t, order, 1)
		require.Equal(t, search.CVEID.String(), order[0].GetField())
		require.False(t, order[0].GetReversed())
	})

	t.Run("scope is conjuncted and parent pagination and selects are dropped", func(t *testing.T) {
		scope := search.NewQueryBuilder().
			AddExactMatches(search.Namespace, "ns1").
			AddSelectFields(search.NewQuerySelect(search.CVE)).
			AddGroupBy(search.Namespace).
			WithPagination(search.NewPagination().Limit(20).Offset(40)).
			ProtoQuery()
		q := occurrenceQueryWithScope(cve, scope)

		// The result is a conjunction and does not honor the parent's pagination/selects at the top level.
		require.NotNil(t, q.GetConjunction())
		require.Len(t, q.GetConjunction().GetQueries(), 2)
		require.Empty(t, q.GetSelects())
		require.EqualValues(t, 10_000_000, q.GetPagination().GetLimit())
		require.Zero(t, q.GetPagination().GetOffset())

		// The nested scope member lost its pagination/selects too.
		sub := q.GetConjunction().GetQueries()[1]
		require.Nil(t, sub.GetPagination())
		require.Empty(t, sub.GetSelects())
		require.Nil(t, sub.GetGroupBy())

		// The caller's original query must not be mutated.
		require.EqualValues(t, 20, scope.GetPagination().GetLimit())
		require.EqualValues(t, 40, scope.GetPagination().GetOffset())
		require.NotEmpty(t, scope.GetSelects())
	})
}
