//go:build version_bump_check

package versioncompatibility

import (
	"testing"

	"github.com/stackrox/rox/pkg/version"
	"github.com/stretchr/testify/assert"
)

// TestBumpHistoryCoversInjectedVersion verifies that the committed bump
// history covers the version builds are stamped with. The version is
// injected via ldflags by scripts/go-test.sh (from `make tag`); a major
// version bump that was not recorded in major_version_bumps.yaml makes this
// fail, because the history cannot compute the previous Y-stream for a
// major.0 version (e.g. 6.0 with no "5.y -> 6.0" entry).
//
// Phantom versions (past a bump point, e.g. 4.12 when 5.0 follows 4.11) are
// deliberately tolerated: the bump history snaps them back by design, so
// this test is insensitive to them.
//
// The test only runs in the check-major-version-bumps workflow, which
// selects this file via the version_bump_check build tag and leaves
// BUILD_TAG unset so the real version is injected. The unit-tests workflow
// pins BUILD_TAG=0.0.0 (for Go test caching) and does not compile this file
// at all; the skip only guards bare `go test -tags version_bump_check`
// runs without ldflags.
func TestBumpHistoryCoversInjectedVersion(t *testing.T) {
	v := version.GetMainVersion()
	if v == "" {
		t.Skipf("no real version injected (got %q)", v)
	}

	// computeCompatibleRange is used instead of the exported
	// CompatibleVersions because the latter panics (utils.Should) on
	// non-release builds when the range cannot be computed; a clean error
	// makes the failure actionable.
	_, _, err := computeCompatibleRange()
	assert.NoError(t, err,
		"version %q (injected from `make tag`) is not covered by major_version_bumps.yaml; "+
			"record the missing major version bump", v)
}
