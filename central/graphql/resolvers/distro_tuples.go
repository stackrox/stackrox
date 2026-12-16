package resolvers

import (
	"github.com/stackrox/rox/central/views/imagecve"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/search"
)

// occurrenceQueryWithScope builds the occurrence query for a CVE, applying the parent
// resolver's scope query (if any) as a conjunction, mirroring how Deployments and Images
// apply subFieldQuery. The scope query's pagination, selects and group-by are dropped: the
// occurrence fetch must return every occurrence in scope, and the search framework only honors
// those clauses at the top level of a query.
func occurrenceQueryWithScope(cve string, scope *v1.Query) *v1.Query {
	query := search.NewQueryBuilder().AddExactMatches(search.CVE, cve).ProtoQuery()
	if scope == nil {
		return query
	}
	sub := scope.CloneVT()
	sub.Pagination = nil
	sub.Selects = nil
	sub.GroupBy = nil
	return search.ConjunctionQuery(query, sub)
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
