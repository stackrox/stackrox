//go:build version_bump_check

package versioncompatibility

import (
	"testing"

	"github.com/stackrox/rox/pkg/version"
	"github.com/stackrox/rox/pkg/version/productstreams"
	"github.com/stretchr/testify/assert"
)

// These tests only run in the check-major-version-bumps workflow, which
// selects this file via the version_bump_check build tag and leaves
// BUILD_TAG unset so the real version is injected. The unit-tests workflow
// pins BUILD_TAG=0.0.0 (for Go test caching) and does not compile this file
// at all (compatibility_test.go is also excluded under this tag, so no
// other test in this package runs); the skip only guards bare
// `go test -tags version_bump_check` runs without ldflags.

// injectedMainVersion returns the version the binary was stamped with.
func injectedMainVersion(t *testing.T) string {
	t.Helper()
	v := version.GetMainVersion()
	if v == "" {
		t.Skipf("no real version injected (got %q)", v)
	}
	return v
}

// isPhantomXYVersion reports whether v is a Y-stream that should not exist:
// one past a recorded bump point within the same major (e.g. 4.12 when the
// history says 5.0 follows 4.11). A single stream-function call cannot
// detect this (GetPreviousYStream snaps phantoms back to the bump point, so
// next(4.12) looks like a normal Y-stream), but the round trip through the
// previous Y-stream exposes it: for a real Y-stream it returns the same
// version, for a phantom it returns the bump target instead
// (next(prev(4.12)) == 5.0 != 4.12).
//
// An error is returned when the bump history cannot cross back at all
// (a missing bump entry); that case is reported by
// TestBumpHistoryCoversInjectedVersion, not as a phantom.
func isPhantomXYVersion(v productstreams.XYVersion) (bool, error) {
	prev, err := productstreams.GetPreviousYStream(v)
	if err != nil {
		return false, err
	}
	return productstreams.GetNextYStream(prev).Compare(v) != 0, nil
}

func xy(x, y int) productstreams.XYVersion {
	return productstreams.XYVersion{X: x, Y: y}
}

func TestIsPhantomXYVersion(t *testing.T) {
	const testBumpsYAML = `bumps:
  - from: "3.74"
    to: "4.0"
  - from: "4.11"
    to: "5.0"
`
	productstreams.OverrideBumpsForTesting(t, testBumpsYAML)

	tests := map[string]struct {
		input   productstreams.XYVersion
		want    bool
		wantErr bool
	}{
		"normal mid-major": {
			input: xy(4, 5),
			want:  false,
		},
		"at bump point is not phantom": {
			input: xy(4, 11),
			want:  false,
		},
		"one past bump point is phantom": {
			input: xy(4, 12),
			want:  true,
		},
		"far past bump point is phantom": {
			input: xy(4, 14),
			want:  true,
		},
		"major.0 with recorded bump is not phantom": {
			input: xy(5, 0),
			want:  false,
		},
		"current major has no ceiling": {
			input: xy(5, 99),
			want:  false,
		},
		"missing bump entry errors": {
			input:   xy(6, 0),
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := isPhantomXYVersion(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestBumpHistoryCoversInjectedVersion verifies that the committed bump
// history covers the version builds are stamped with: a major version bump
// that was not recorded in major_version_bumps.yaml makes this fail, because
// the history cannot compute the previous Y-stream for a major.0 version
// (e.g. 6.0 with no "5.y -> 6.0" entry).
func TestBumpHistoryCoversInjectedVersion(t *testing.T) {
	v := injectedMainVersion(t)

	// computeCompatibleRange is used instead of the exported
	// CompatibleVersions because the latter panics (utils.Should) on
	// non-release builds when the range cannot be computed; a clean error
	// makes the failure actionable.
	_, _, err := computeCompatibleRange()
	assert.NoError(t, err,
		"version %q (injected from `make tag`) is not covered by major_version_bumps.yaml; "+
			"record the missing major version bump", v)
}

// TestInjectedVersionIsNotPhantom verifies that the version builds are
// stamped with is not a phantom version: a Y-stream past a recorded bump
// point within the same major (e.g. 4.12 when the history says 5.0 follows
// 4.11). Phantom versions are handled gracefully at runtime, so nothing
// breaks, but they should not exist: either the bump history is stale (the
// last Y-stream of the old major is actually later than recorded, e.g. 4.12
// rather than 4.11) or the new major (e.g. 5.0) was never tagged and builds
// keep drifting past the bump point.
func TestInjectedVersionIsNotPhantom(t *testing.T) {
	v := injectedMainVersion(t)

	xy, err := productstreams.ParseXYFromVersionString(v)
	assert.NoError(t, err)
	phantom, err := isPhantomXYVersion(xy)
	assert.NoError(t, err)
	assert.False(t, phantom,
		"version %q (injected from `make tag`) is a phantom version: Y-stream %s is past the bump point "+
			"recorded in major_version_bumps.yaml. Either update the bump history (the last Y-stream of the "+
			"previous major is later than recorded) or tag the missing new major version", v, xy)
}
