package postgres

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQueryTypeString(t *testing.T) {
	cases := map[QueryType]string{
		COUNT:              "COUNT",
		DELETE:             "DELETE",
		DELETERETURNINGIDS: "DELETERETURNINGIDS",
		EXISTS:             "EXISTS",
		GET:                "GET",
		SEARCH:             "SEARCH",
		SELECT:             "SELECT",
		// Out-of-range values must fall back to the generic representation.
		-1:                               "QueryType(-1)",
		QueryType(len(_QueryType_index)): fmt.Sprintf("QueryType(%d)", len(_QueryType_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
