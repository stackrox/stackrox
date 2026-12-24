package fixedby

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVersionTypeString(t *testing.T) {
	cases := map[versionType]string{
		goSemverVersionType:   "goSemverVersionType",
		normalVersionType:     "normalVersionType",
		semverVersionType:     "semverVersionType",
		unknownVersionType:    "unknownVersionType",
		urlEncodedVersionType: "urlEncodedVersionType",
		// Out-of-range values must fall back to the generic representation.
		-1:                                   "versionType(-1)",
		versionType(len(_versionType_index)): fmt.Sprintf("versionType(%d)", len(_versionType_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
