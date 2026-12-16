package imagecve

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	imagev2common "github.com/stackrox/rox/central/imagev2/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgutils"
	"github.com/stackrox/rox/pkg/search"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
)

// DistroOccurrence carries the CVE and the OS from its component in the same snapshot.
type DistroOccurrence struct {
	Vuln            *storage.ImageCVEV2
	OperatingSystem string
}

func (v *imageCVECoreViewImpl) GetDistroOccurrences(ctx context.Context, filter *v1.Query) ([]DistroOccurrence, error) {
	ctx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, queryTimeout)
	defer cancel()
	q := imagev2common.WithRowsFromImageV2Only(filter)
	scopedRows, args, err := pgSearch.CompileScopedRows(ctx, v.schema, q)
	if err != nil || scopedRows == "" {
		return nil, err
	}
	// The scoped GET supplies one CVE per occurrence even when multiple deployments
	// match. Its parameters stay bound when used as the join's input.
	statement := `SELECT v.serialized, COALESCE(c.operatingsystem, '')
        FROM (` + scopedRows + `) v
        LEFT JOIN image_component_v2 c ON c.id = v.componentid`
	var db postgres.Queryable = v.db
	if tx, ok := postgres.TxFromContext(ctx); ok {
		db = tx
	}
	occurrences, err := pgutils.Retry2(ctx, func() ([]DistroOccurrence, error) {
		start := time.Now()
		rows, err := db.Query(ctx, statement, args...)
		if err != nil {
			return nil, err
		}
		event := postgres.AddTracedQuery(ctx, start, statement, args...)
		defer rows.Close()
		var result []DistroOccurrence
		var serialized []byte
		var os string
		_, err = pgx.ForEachRow(rows, []any{&serialized, &os}, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			vuln := new(storage.ImageCVEV2)
			// As in RunQueryForSchemaFn, pgx Scan into []byte gives this row its own buffer.
			if err := vuln.UnmarshalVTUnsafe(serialized); err != nil {
				return err
			}
			result = append(result, DistroOccurrence{Vuln: vuln, OperatingSystem: os})
			return nil
		})
		event.SetRowsAccessed(len(result))
		return result, err
	})
	if err != nil || !needsOccurrenceOrder(occurrences) {
		return occurrences, err
	}
	// The UI picks the first advisory at the preferred distro and the first occurrence
	// at maximum EPSS. Reuse the ID search order used by the occurrence loader when
	// different summaries, vendor links or exploit flags can make that choice visible.
	ids := make([]string, 0, len(occurrences))
	byID := make(map[string]DistroOccurrence, len(occurrences))
	for _, row := range occurrences {
		id := row.Vuln.GetId()
		ids = append(ids, id)
		byID[id] = row
	}
	// The original parent supplied jsonb_agg(DISTINCT id) in ascending ID order.
	slices.Sort(ids)
	query := imagev2common.WithRowsFromImageV2Only(search.NewQueryBuilder().AddExactMatches(search.CVEID, ids...).ProtoQuery())
	matches, err := pgSearch.RunSearchRequestForSchema(ctx, v.schema, query, v.db)
	if err != nil {
		return nil, err
	}
	ordered := make([]DistroOccurrence, 0, len(occurrences))
	for _, match := range matches {
		if row, ok := byID[match.ID]; ok {
			ordered = append(ordered, row)
			delete(byID, match.ID)
		}
	}
	// Preserve the original snapshot if a row disappeared after the joined read.
	if len(byID) > 0 {
		for _, row := range occurrences {
			if _, ok := byID[row.Vuln.GetId()]; ok {
				ordered = append(ordered, row)
			}
		}
	}
	return ordered, nil
}

func needsOccurrenceOrder(rows []DistroOccurrence) bool {
	if len(rows) < 2 {
		return false
	}
	first := rows[0].Vuln.GetCveBaseInfo()
	for _, row := range rows[1:] {
		info := row.Vuln.GetCveBaseInfo()
		if first.GetSummary() != info.GetSummary() || first.GetLink() != info.GetLink() ||
			(first.GetExploit() == nil) != (info.GetExploit() == nil) ||
			first.GetExploit().GetKnownRansomwareCampaignUse() != info.GetExploit().GetKnownRansomwareCampaignUse() {
			return true
		}
	}
	return false
}
