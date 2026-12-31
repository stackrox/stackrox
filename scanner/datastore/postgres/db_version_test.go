package postgres

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

var dockerfiles = map[string]string{
	"Dockerfile":         "../../image/db/Dockerfile",
	"konflux.Dockerfile": "../../image/db/konflux.Dockerfile",
}

// servedImageRegex matches the final base image, which supplies the server binaries.
var servedImageRegex = regexp.MustCompile(`(?m)^FROM \S*postgresql-(\d+)[-:]\S*[ \t]*$`)

// TestExpectedPostgresMajor keeps expectedPostgresMajor in step with the images. Bumping
// a base image without it would make every deployment report a fallback; bumping it
// without the images would hide a real one.
func TestExpectedPostgresMajor(t *testing.T) {
	for name, path := range dockerfiles {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, expectedPostgresMajor, majorFromDockerfile(t, path),
				"expectedPostgresMajor does not match the base image in %s", path)
		})
	}
}

func majorFromDockerfile(t *testing.T, path string) int {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	matches := servedImageRegex.FindAllSubmatch(content, -1)
	require.Len(t, matches, 1, "expected exactly one base image matching %s in %s", servedImageRegex, path)

	major, err := strconv.Atoi(string(matches[0][1]))
	require.NoError(t, err)
	return major
}
