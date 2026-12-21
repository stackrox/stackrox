package handler

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUpdaterTypeString(t *testing.T) {
	cases := map[updaterType]string{
		mappingUpdaterType:       "mappingUpdaterType",
		v2UpdaterType:            "v2UpdaterType",
		vulnerabilityUpdaterType: "vulnerabilityUpdaterType",
		// Out-of-range values must fall back to the generic representation.
		-1:                                   "updaterType(-1)",
		updaterType(len(_updaterType_index)): fmt.Sprintf("updaterType(%d)", len(_updaterType_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
