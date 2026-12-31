package enricher

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestScanResultString(t *testing.T) {
	cases := map[ScanResult]string{
		ScanNotDone:   "ScanNotDone",
		ScanReused:    "ScanReused",
		ScanSucceeded: "ScanSucceeded",
		ScanTriggered: "ScanTriggered",
		// Out-of-range values must fall back to the generic representation.
		-1:                                 "ScanResult(-1)",
		ScanResult(len(_ScanResult_index)): fmt.Sprintf("ScanResult(%d)", len(_ScanResult_index)),
	}

	for typ, expected := range cases {
		assert.Equal(t, expected, typ.String())
	}
}
