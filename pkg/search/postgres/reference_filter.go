package postgres

import (
	"fmt"
	"strings"
	"time"

	v1 "github.com/stackrox/rox/generated/api/v1"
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

func (field searchFieldMetadata) match(q *v1.MatchFieldQuery, now time.Time) (*pgsearch.QueryEntry, error) {
	if field.unreferenced == nil {
		return pgsearch.MatchFieldQuery(field.baseField, field.derivedMetadata, q.GetValue(), q.GetHighlight(), now)
	}
	return field.unreferenced.match(q.GetValue())
}

// Test the relationship of the outer row under its existing access scope.
// Searching the referencing category separately would classify a referenced
// image as inactive when the caller cannot read the deployment.
func (f *referenceFilter) match(value string) (*pgsearch.QueryEntry, error) {
	unreferenced, err := parse.FriendlyParseBool(value)
	if err != nil {
		return nil, errox.InvalidArgs.CausedBy(err)
	}
	predicates := make([]string, 0, len(f.relationship.MappedColumnNames))
	for _, pair := range f.relationship.MappedColumnNames {
		predicates = append(predicates, fmt.Sprintf("ref.%s = %s.%s", pair.ColumnNameInOtherSchema, f.ownerTable, pair.ColumnNameInThisSchema))
	}
	exists := fmt.Sprintf("EXISTS (SELECT 1 FROM %s AS ref WHERE %s)", f.relationship.OtherSchema.Table, strings.Join(predicates, " AND "))
	if unreferenced {
		exists = "NOT " + exists
		if f.nullableOwner {
			// tableoid is non-NULL for every stored row, even if the
			// relationship's columns are nullable.
			exists = fmt.Sprintf("(%s.tableoid IS NOT NULL AND %s)", f.ownerTable, exists)
		}
	}
	return &pgsearch.QueryEntry{Where: pgsearch.WhereClause{Query: exists}}, nil
}
