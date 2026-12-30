package vuln

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBundleName(t *testing.T) {
	cases := map[string]struct {
		filename string
		expected string
	}{
		"with directory prefix": {
			filename: "bundles/nvd.json.zst",
			expected: "nvd",
		},
		"without directory prefix": {
			filename: "nvd.json.zst",
			expected: "nvd",
		},
		"with nested directory prefix": {
			filename: "bundles/v2/rhel-vex.json.zst",
			expected: "rhel-vex",
		},
		"with hyphenated name": {
			filename: "bundles/stackrox-manual.json.zst",
			expected: "stackrox-manual",
		},
		"without extension": {
			filename: "nvd",
			expected: "nvd",
		},
		"with a different extension": {
			// Only the .json.zst extension is stripped.
			filename: "bundles/nvd.json",
			expected: "nvd.json",
		},
	}

	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, testCase.expected, BundleName(testCase.filename))
		})
	}
}
