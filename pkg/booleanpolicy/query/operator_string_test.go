package query

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOperatorString(t *testing.T) {
	cases := map[Operator]string{
		And:   "And",
		Or:    "Or",
		Unset: "Unset",
		// Out-of-range values must fall back to the generic representation.
		-1:                             "Operator(-1)",
		Operator(len(_Operator_index)): fmt.Sprintf("Operator(%d)", len(_Operator_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
