package resolvers

import (
	"sort"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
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

// distroTupleKey identifies the per-occurrence fields the UI consumes from ImageVulnerability
// distro tuples. Everything else on the row (image/component IDs, fixability, state, ...) is
// per-occurrence data that the CVE detail and CVE list pages render tables for, not distro
// tuples, so it is dropped here.
//
// EPSS and exploit facts are carried on the cve_base_info shared by every row of a CVE, so any
// representative row is equivalent for those callers; they are therefore intentionally not part
// of the key.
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
// distinct distro tuple, keyed on the fields the UI consumes. The result is ordered
// deterministically by key; callers may reorder freely.
//
// The operating system is not stored on the vulnerability row; it is resolved per component via
// osByComponent. Rows whose component (and therefore its operating system) is unknown are keyed
// with an empty operating system.
func distinctDistroTuples(vulns []*storage.ImageCVEV2, osByComponent map[string]string) []*storage.ImageCVEV2 {
	byKey := make(map[distroTupleKey]*storage.ImageCVEV2)
	for _, vuln := range vulns {
		cveBaseInfo := vuln.GetCveBaseInfo()
		key := distroTupleKey{
			operatingSystem: osByComponent[vuln.GetComponentId()],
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
		byKey[key] = vuln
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

	reps := make([]*storage.ImageCVEV2, 0, len(keys))
	for _, k := range keys {
		reps = append(reps, byKey[k])
	}
	return reps
}
