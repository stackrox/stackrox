package postgres

import (
	"fmt"
	"strings"

	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/parse"
	"github.com/stackrox/rox/pkg/postgres/walker"
	pgsearch "github.com/stackrox/rox/pkg/search/postgres/query"
)

type referenceFilter struct {
	ownerTable    string
	nullableOwner bool
	relationship  walker.SchemaRelationship
}

// Test the relationship of the outer row under its existing access scope.
// Searching the referencing category separately would classify a referenced
// image as inactive when the caller cannot read the deployment.
func compileReferenceFilter(ref *referenceFilter, value string) (*pgsearch.QueryEntry, error) {
	unreferenced, err := parse.FriendlyParseBool(value)
	if err != nil {
		return nil, errox.InvalidArgs.CausedBy(err)
	}
	predicates := make([]string, 0, len(ref.relationship.MappedColumnNames))
	for _, pair := range ref.relationship.MappedColumnNames {
		predicates = append(predicates, fmt.Sprintf("ref.%s = %s.%s", pair.ColumnNameInOtherSchema, ref.ownerTable, pair.ColumnNameInThisSchema))
	}
	exists := fmt.Sprintf("EXISTS (SELECT 1 FROM %s AS ref WHERE %s)", ref.relationship.OtherSchema.Table, strings.Join(predicates, " AND "))
	if unreferenced {
		exists = "NOT " + exists
		if ref.nullableOwner {
			// A LEFT JOIN can leave the owner missing, which would also satisfy NOT EXISTS.
			// tableoid identifies a stored row even when its relationship columns are NULL.
			exists = fmt.Sprintf("(%s.tableoid IS NOT NULL AND %s)", ref.ownerTable, exists)
		}
	}
	return &pgsearch.QueryEntry{Where: pgsearch.WhereClause{Query: exists}}, nil
}
