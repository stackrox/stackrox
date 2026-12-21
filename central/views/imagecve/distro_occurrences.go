package imagecve

import (
	"context"

	imagev2common "github.com/stackrox/rox/central/imagev2/common"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/contextutil"
	"github.com/stackrox/rox/pkg/postgres/schema"
	"github.com/stackrox/rox/pkg/search"
	pgSearch "github.com/stackrox/rox/pkg/search/postgres"
	"github.com/stackrox/rox/pkg/set"
)

// DistroOccurrence carries the CVE and the OS from its component.
type DistroOccurrence struct {
	Vuln            *storage.ImageCVEV2
	OperatingSystem string
}

// GetDistroOccurrences loads the scoped occurrences and their component operating systems for distroTuples.
func (v *imageCVECoreViewImpl) GetDistroOccurrences(ctx context.Context, filter *v1.Query) ([]DistroOccurrence, error) {
	ctx, cancel := contextutil.ContextWithTimeoutIfNotExists(ctx, queryTimeout)
	defer cancel()

	q := imagev2common.WithRowsFromImageV2Only(filter)
	var occurrences []DistroOccurrence
	componentIDs := set.NewStringSet()
	err := pgSearch.RunQueryForSchemaFn(ctx, v.schema, q, v.db, func(vuln *storage.ImageCVEV2) error {
		occurrences = append(occurrences, DistroOccurrence{Vuln: vuln})
		if id := vuln.GetComponentId(); id != "" {
			componentIDs.Add(id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	osByComponent, err := v.getComponentOperatingSystems(ctx, componentIDs)
	if err != nil {
		return nil, err
	}
	for i, row := range occurrences {
		occurrences[i].OperatingSystem = osByComponent[row.Vuln.GetComponentId()]
	}

	return occurrences, nil
}

func (v *imageCVECoreViewImpl) getComponentOperatingSystems(ctx context.Context, ids set.StringSet) (map[string]string, error) {
	if ids.Cardinality() == 0 {
		return nil, nil
	}

	osQuery := search.NewQueryBuilder().AddDocIDSet(ids).AddSelectFields(
		search.NewQuerySelect(search.ComponentID), search.NewQuerySelect(search.OperatingSystem),
	).ProtoQuery()
	type componentOS struct {
		ID string  `db:"component_id"`
		OS *string `db:"operating_system"`
	}
	osByComponent := make(map[string]string, ids.Cardinality())
	err := pgSearch.RunSelectRequestForSchemaFn(ctx, v.db, schema.ImageComponentV2Schema, osQuery, func(row *componentOS) error {
		if row.OS != nil {
			osByComponent[row.ID] = *row.OS
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return osByComponent, nil
}
