package imagecve

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	imagev2common "github.com/stackrox/rox/central/imagev2/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/postgres"
	"github.com/stackrox/rox/pkg/postgres/pgutils"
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
	return pgutils.Retry2(ctx, func() ([]DistroOccurrence, error) {
		start := time.Now()
		rows, err := v.db.Query(ctx, statement, args...)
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
}
