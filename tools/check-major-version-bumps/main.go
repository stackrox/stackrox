package main

import (
	"fmt"
	"os"

	"github.com/stackrox/rox/pkg/version/productstreams"
)

// preHistory is the 'from' value of the first recorded bump (3.74 -> 4.0).
// Versions at or below it predate the bump history and are accepted as-is.
var preHistory = productstreams.XYVersion{X: 3, Y: 74}

// It exits with a non-zero status and an actionable message if the version
// is inconsistent, and with status 0 if it is covered by the bump history.
func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "usage: %s <version>\n  <version> is the version string as produced by `make tag`, e.g. 5.1.x-918-g2888ba97ea\n", os.Args[0])
		os.Exit(2)
	}
	if err := checkVersion(os.Args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}

// checkVersion returns an error if the given version string (as produced by
// `make tag`, e.g. "5.1.x-918-g2888ba97ea") contradicts the recorded major
// version bump history. Both errors it detects are signs that a major version
// bump happened without updating major_version_bumps.yaml:
//
//   - a major the bump history does not know about: no bump entry ends at
//     it, e.g. 6.x while the highest recorded bump ends at 5.0;
//   - a phantom Y-stream, e.g. 4.12 while the history says 5.0 follows 4.11.
//     Such a version should never be tagged: either the history is stale or
//     the new major was never released.
func checkVersion(versionStr string) error {
	xy, err := productstreams.ParseXYFromVersionString(versionStr)
	if err != nil {
		return fmt.Errorf("parsing version %q: %w", versionStr, err)
	}

	if xy.Compare(preHistory) <= 0 {
		return nil
	}

	// A version's major must have a bump entry ending at it.
	if _, err := productstreams.GetPreviousYStream(productstreams.XYVersion{X: xy.X, Y: 0}); err != nil {
		return fmt.Errorf("version %s (%q) is in a major the bump history does not know about: %w; "+
			"add a bump entry ending at %d.0 to major_version_bumps.yaml", xy, versionStr, err, xy.X)
	}

	// xy is a phantom if it lies past a bump point, e.g. 4.12 when 4.11 is
	// followed by 5.0. That bump ends at xy.X+1, so ask the bump history
	// for it: if it exists and its 'from' is below xy, xy is a phantom.
	// If no bump ends at xy.X+1, no bump point can precede xy.
	from, err := productstreams.GetPreviousYStream(productstreams.XYVersion{X: xy.X + 1, Y: 0})
	if err == nil && from.Compare(xy) < 0 {
		return fmt.Errorf("version %s (%q) is a phantom Y-stream: %s should have been followed by %d.0, not %s; "+
			"the major version bump history in major_version_bumps.yaml is likely stale",
			xy, versionStr, from, xy.X+1, xy)
	}

	return nil
}
