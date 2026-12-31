package search

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQueryModifierString(t *testing.T) {
	cases := map[QueryModifier]string{
		AtLeastOne: "AtLeastOne",
		Equality:   "Equality",
		Negation:   "Negation",
		Regex:      "Regex",
		// Out-of-range values must fall back to the generic representation.
		-1:                                       "QueryModifier(-1)",
		QueryModifier(len(_QueryModifier_index)): fmt.Sprintf("QueryModifier(%d)", len(_QueryModifier_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
