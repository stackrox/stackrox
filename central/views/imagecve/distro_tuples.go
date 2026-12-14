package imagecve

import (
	"context"
	"sort"

	"github.com/stackrox/rox/generated/storage"

	"github.com/stackrox/rox/central/globaldb"
	imagev2common "github.com/stackrox/rox/central/imagev2/common"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/postgres"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
	"github.com/stackrox/rox/pkg/search/postgres/aggregatefunc"

	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/search"
)

// DistroTuple is a single representative vulnerability occurrence for a CVE, one per distinct
// operating system in the flattened fleet. All occurrences of a given (CVE, distro, fix level)
// share the same base info and advisory; they differ only by image and component, so the UI
// only ever renders one row per distro bucket.
type DistroTuple struct {
	OperatingSystem string
	Vuln            *storage.ImageCVEV2
}

// distroTupleResponse is the scanned shape of the grouped bucket query.
type distroTupleResponse struct {
	OperatingSystem string `db:"operating_system"`
	CVEIDMin        string `db:"cve_id_min"`
}

// DistroTuplesForCVE returns one representative occurrence per distinct operating system for
// the given CVE. Used by the distroTuples resolver on the CVE detail and list pages.
//
// Implemented as a grouped SELECT (no protobuf rows are unmarshalled to compute the buckets)
// followed by a single fetch of the representative rows.
func DistroTuplesForCVE(ctx context.Context, db postgres.DB, cve string) ([]DistroTuple, error) {
	cveSchema := schema.ImageCvesV2Schema

	q := search.NewQueryBuilder().
		AddExactMatches(search.CVE, cve).
		AddSelectFields(
			search.NewQuerySelect(search.OperatingSystem),
			search.NewQuerySelect(search.CVEID).AggrFunc(aggregatefunc.Min),
		).
		AddGroupBy(search.OperatingSystem).
		ProtoQuery()
	q = imagev2common.WithRowsFromImageV2Only(q)

	queryCtx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, queryTimeout)
	defer cancel()

	var buckets []distroTupleResponse
	if err := pgSearch.RunSelectRequestForSchemaFn[distroTupleResponse](queryCtx, db, cveSchema, q, func(r *distroTupleResponse) error {
		buckets = append(buckets, *r)
		return nil
	}); err != nil {
		return nil, err
	}
	if len(buckets) == 0 {
		return nil, nil
	}

	repIDs := make([]string, 0, len(buckets))
	for _, b := range buckets {
		repIDs = append(repIDs, b.CVEIDMin)
	}

	// Fetch only the representative rows.
	repQuery := search.NewQueryBuilder().AddDocIDs(repIDs...).ProtoQuery()
	repQuery = imagev2common.WithRowsFromImageV2Only(repQuery)
	reps := make(map[string]*storage.ImageCVEV2, len(repIDs))
	if err := pgSearch.RunQueryForSchemaFn[storage.ImageCVEV2, *storage.ImageCVEV2](queryCtx, cveSchema, repQuery, db, func(v *storage.ImageCVEV2) error {
		reps[v.GetId()] = v
		return nil
	}); err != nil {
		return nil, err
	}

	tuples := make([]DistroTuple, 0, len(buckets))
	for _, b := range buckets {
		rep := reps[b.CVEIDMin]
		if rep == nil {
			// The bucket row vanished between the two queries; skip it rather than fail the page.
			continue
		}
		tuples = append(tuples, DistroTuple{OperatingSystem: b.OperatingSystem, Vuln: rep})
	}

	sort.Slice(tuples, func(i, j int) bool { return tuples[i].OperatingSystem < tuples[j].OperatingSystem })
	return tuples, nil
}

// DistroTuples returns one representative occurrence per distinct operating system for the
// given CVE, using the global database. Used by the distroTuples GraphQL resolver.
func DistroTuples(ctx context.Context, cve string) ([]DistroTuple, error) {
	return DistroTuplesForCVE(ctx, globaldb.GetPostgres(), cve)
}
