package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackrox/rox/pkg/version/productstreams"
)

// testBumps is a fixed bump history in the shape of the real
// major_version_bumps.yaml, used so that the tests do not depend on the
// contents of the committed file.
const testBumps = `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "5.0"
`

func TestCheckVersion(t *testing.T) {
	// Every case overrides the bump history via
	// productstreams.OverrideBumpsForTesting, which swaps a package-level
	// variable. Running the cases in parallel would let one case's override
	// clobber another's mid-run, so they run sequentially.
	tests := map[string]struct {
		version       string
		wantErr       string
		overrideBumps string
	}{
		"normal version within a major passes": {
			version: "4.5.2-10-gabcdef1234",
		},
		"recorded bump point passes": {
			version: "4.11.0-123-gabcdef1234",
		},
		"recorded major.0 passes": {
			version: "5.0.0-rc.1",
		},
		"x version placeholder passes": {
			version: "5.1.x-918-g2888ba97ea",
		},
		"pre-history version passes": {
			version: "3.10.5-2-gabcdef1234",
		},
		"pre-history boundary passes": {
			version: "3.74.0-2-gabcdef1234",
		},
		"phantom version fails": {
			version: "4.12.0-5-gabcdef1234",
			wantErr: "phantom Y-stream",
		},
		"phantom version fails when a bump skips majors": {
			version: "4.12.0-5-gabcdef1234",
			wantErr: "phantom Y-stream",
			overrideBumps: `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "6.0"
`,
		},
		"bump point passes when a bump skips majors": {
			version: "4.11.0-5-gabcdef1234",
			overrideBumps: `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "6.0"
`,
		},
		"phantom version in the first bumped major fails": {
			version: "3.75.0-5-gabcdef1234",
			wantErr: "major the bump history does not know about",
		},
		"major.0 without bump entry fails": {
			version: "6.0.0-5-gabcdef1234",
			wantErr: "major the bump history does not know about",
		},
		"major above the highest known fails regardless of minor": {
			version: "6.8.0-5-gabcdef1234",
			wantErr: "major the bump history does not know about",
		},
		"gap major fails": {
			version: "5.1.0-5-gabcdef1234",
			wantErr: "major the bump history does not know about",
			overrideBumps: `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "6.0"
`,
		},
		"bump to major passes in gap history": {
			version: "6.0.0-5-gabcdef1234",
			overrideBumps: `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "6.0"
`,
		},
		"empty bump history fails": {
			version:       "5.0.0-5-gabcdef1234",
			wantErr:       "major the bump history does not know about",
			overrideBumps: "bumps: []\n",
		},
		"invalid version string fails": {
			version: "not-a-version",
			wantErr: "parsing version",
		},
		"empty version string fails": {
			version: "",
			wantErr: "parsing version",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.overrideBumps == "" {
				tt.overrideBumps = testBumps
			}
			productstreams.OverrideBumpsForTesting(t, tt.overrideBumps)

			err := checkVersion(tt.version)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
