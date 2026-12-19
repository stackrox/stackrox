package imagecve

import (
	"context"
	"slices"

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

	if !needsOccurrenceOrder(occurrences) {
		return occurrences, nil
	}
	return v.orderDistroOccurrences(ctx, occurrences)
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

func (v *imageCVECoreViewImpl) orderDistroOccurrences(ctx context.Context, occurrences []DistroOccurrence) ([]DistroOccurrence, error) {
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

	// Supply the same sorted IDs to the search that breaks ties between advisories.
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
	// Keep occurrences already fetched if an image was deleted before the ordering query.
	if len(byID) > 0 {
		for _, row := range occurrences {
			if _, ok := byID[row.Vuln.GetId()]; ok {
				ordered = append(ordered, row)
			}
		}
	}
	return ordered, nil
}

// needsOccurrenceOrder reports whether changing which occurrence comes first could change a displayed advisory or exploit badge.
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
