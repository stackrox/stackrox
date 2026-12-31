package search

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDerivationTypeString(t *testing.T) {
	cases := map[DerivationType]string{
		CountDerivationType:             "CountDerivationType",
		CustomFieldType:                 "CustomFieldType",
		MaxDerivationType:               "MaxDerivationType",
		MaxReverseSortDerivationType:    "MaxReverseSortDerivationType",
		MinDerivationType:               "MinDerivationType",
		SimpleReverseSortDerivationType: "SimpleReverseSortDerivationType",
		// Out-of-range values must fall back to the generic representation.
		-1: "DerivationType(-1)",
		DerivationType(len(_DerivationType_index)): fmt.Sprintf("DerivationType(%d)", len(_DerivationType_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
