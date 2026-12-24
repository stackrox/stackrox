package version

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKindString(t *testing.T) {
	cases := map[Kind]string{
		DevelopmentKind: "DevelopmentKind",
		InvalidKind:     "InvalidKind",
		NightlyKind:     "NightlyKind",
		RCKind:          "RCKind",
		ReleaseKind:     "ReleaseKind",
		// Out-of-range values must fall back to the generic representation.
		-1:                     "Kind(-1)",
		Kind(len(_Kind_index)): fmt.Sprintf("Kind(%d)", len(_Kind_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
