package resolvers

import (
	"github.com/stackrox/rox/central/views/imagecve"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/search"
)

const maxOccurrencesPerCVE = 10_000_000

// occurrenceQueryWithScope keeps the parent's inventory filters. Each CVE has its own
// occurrence limit so even a partial result can supply distro tuples for its header.
func occurrenceQueryWithScope(cve string, scope *v1.Query) *v1.Query {
	query := search.NewQueryBuilder().AddExactMatches(search.CVE, cve).ProtoQuery()
	if scope != nil {
		sub := scope.CloneVT()
		sub.Pagination = nil
		sub.Selects = nil
		sub.GroupBy = nil
		query = search.ConjunctionQuery(query, sub)
	}
	// Callers pick the first tuple on ties. Order by occurrence ID before applying the cap
	// so both the retained occurrences and the tie winner are stable for the same data.
	query.Pagination = search.NewPagination().
		AddSortOption(search.NewSortOption(search.CVEID)).
		Limit(maxOccurrencesPerCVE).
		Proto()
	return query
}

// Keep occurrences distinguishable when their advisory, scores or risk indicators differ.
type distroTupleKey struct {
	operatingSystem string
	link            string
	summary         string
	cvss            float32
	scoreVersion    string
	nvdCvss         float32
	nvdScoreVersion string
	epssProbability float32 // -1 for a missing score
	hasExploit      bool
	ransomwareUse   string
}

// distinctDistroTuples reduces per-occurrence vulnerability rows to one representative row per
// distinct distro tuple. Retain the first occurrence of each tuple in encounter order.
//
// The view supplies the component OS, including an empty string when it is unknown.
func distinctDistroTuples(occurrences []imagecve.DistroOccurrence) []imagecve.DistroOccurrence {
	seen := make(map[distroTupleKey]struct{})
	reps := make([]imagecve.DistroOccurrence, 0)
	for _, occurrence := range occurrences {
		vuln := occurrence.Vuln
		cveBaseInfo := vuln.GetCveBaseInfo()
		epss := float32(-1)
		if score := cveBaseInfo.GetEpss(); score != nil {
			epss = score.GetEpssProbability()
		}
		key := distroTupleKey{
			operatingSystem: occurrence.OperatingSystem,
			link:            cveBaseInfo.GetLink(),
			summary:         cveBaseInfo.GetSummary(),
			cvss:            vuln.GetCvss(),
			scoreVersion:    cveBaseInfo.GetScoreVersion().String(),
			nvdCvss:         vuln.GetNvdcvss(),
			nvdScoreVersion: vuln.GetNvdScoreVersion().String(),
			epssProbability: epss,
			hasExploit:      cveBaseInfo.GetExploit() != nil,
			ransomwareUse:   cveBaseInfo.GetExploit().GetKnownRansomwareCampaignUse(),
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		reps = append(reps, occurrence)
	}
	return reps
}
