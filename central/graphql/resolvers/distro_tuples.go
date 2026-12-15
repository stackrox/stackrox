package resolvers

import (
	"sort"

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

// distroTupleKey groups occurrences by distro, advisory text and scores. The selected
// occurrence also supplies its own EPSS and exploit metadata to the tuple resolver.
type distroTupleKey struct {
	operatingSystem string
	link            string
	summary         string
	cvss            float32
	scoreVersion    string
	nvdCvss         float32
	nvdScoreVersion string
}

// distinctDistroTuples reduces per-occurrence vulnerability rows to one representative row per
// distinct distro tuple. The result is ordered deterministically by key.
//
// The view supplies the component OS, including an empty string when it is unknown.
func distinctDistroTuples(occurrences []imagecve.DistroOccurrence) []imagecve.DistroOccurrence {
	byKey := make(map[distroTupleKey]imagecve.DistroOccurrence)
	for _, occurrence := range occurrences {
		vuln := occurrence.Vuln
		cveBaseInfo := vuln.GetCveBaseInfo()
		key := distroTupleKey{
			operatingSystem: occurrence.OperatingSystem,
			link:            cveBaseInfo.GetLink(),
			summary:         cveBaseInfo.GetSummary(),
			cvss:            vuln.GetCvss(),
			scoreVersion:    cveBaseInfo.GetScoreVersion().String(),
			nvdCvss:         vuln.GetNvdcvss(),
			nvdScoreVersion: vuln.GetNvdScoreVersion().String(),
		}
		if _, ok := byKey[key]; ok {
			continue
		}
		byKey[key] = occurrence
	}

	keys := make([]distroTupleKey, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.operatingSystem != b.operatingSystem {
			return a.operatingSystem < b.operatingSystem
		}
		if a.link != b.link {
			return a.link < b.link
		}
		if a.summary != b.summary {
			return a.summary < b.summary
		}
		if a.cvss != b.cvss {
			return a.cvss > b.cvss
		}
		if a.scoreVersion != b.scoreVersion {
			return a.scoreVersion < b.scoreVersion
		}
		if a.nvdCvss != b.nvdCvss {
			return a.nvdCvss > b.nvdCvss
		}
		return a.nvdScoreVersion < b.nvdScoreVersion
	})

	reps := make([]imagecve.DistroOccurrence, 0, len(keys))
	for _, k := range keys {
		reps = append(reps, byKey[k])
	}
	return reps
}
