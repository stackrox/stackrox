package main

import (
	"fmt"
	"os"

	"github.com/stackrox/rox/pkg/version/productstreams"
)

// checkVersion returns an error if the given version string (as produced by
// `make tag`, e.g. "5.1.x-918-g2888ba97ea") contradicts the recorded major
// version bump history. Both errors it detects are signs that a major version
// bump happened without updating major_version_bumps.yaml:
//
//   - a major the bump history does not know about, e.g. 6.x while the
//     highest recorded bump ends at 5.0;
//   - a phantom Y-stream, e.g. 4.12 while the history says 5.0 follows 4.11.
//     Such a version should never be tagged: either the history is stale or
//     the new major was never released.
func main() {
	// Exit with a non-zero status and an actionable message if the version
	// is inconsistent, and with status 0 if it is covered by the bump
	// history.
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <version>\n  <version> is the version string as produced by `make tag`, e.g. 5.1.x-918-g2888ba97ea\n", os.Args[0])
		os.Exit(2)
	}
	if err := checkVersion(os.Args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}

func checkVersion(versionStr string) error {
	xy, err := productstreams.ParseXYFromVersionString(versionStr)
	if err != nil {
		return fmt.Errorf("parsing version %q: %w", versionStr, err)
	}

	// A version must not be in a major beyond the bump history: the highest
	// recorded bump tells us which majors exist.
	if xy.X > productstreams.HighestKnownMajor() {
		return fmt.Errorf("version %s (%q) is in a major the bump history does not know about; "+
			"add a bump entry ending at %d.0 to major_version_bumps.yaml", xy, versionStr, xy.X)
	}

	// Walk back one Y-stream and forward again. A phantom Y-stream (one past
	// a recorded bump point, e.g. 4.12 when 4.11 is followed by 5.0) gets
	// snapped back by the bump history, so the round trip returns a
	// different version.
	prev, err := productstreams.GetPreviousYStream(xy)
	if err != nil {
		// Only reachable if the bump history contains a gap (e.g. a bump
		// 4.11->6.0 with no entry ending at 5.0).
		return fmt.Errorf("computing the previous Y-stream of version %s (%q): %w", xy, versionStr, err)
	}
	if next := productstreams.GetNextYStream(prev); next != xy {
		return fmt.Errorf("version %s (%q) is a phantom Y-stream: %s should have been followed by %s, not %s; "+
			"the major version bump history in major_version_bumps.yaml is likely stale",
			xy, versionStr, prev, next, xy)
	}

	return nil
}
