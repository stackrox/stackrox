package renderer

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGeneratedPasswordIsAlphanumeric(t *testing.T) {
	const tries = 20
	re := regexp.MustCompile(`^[a-zA-Z0-9]{25}$`)
	for range tries {
		pw := CreatePassword()
		match := re.Match([]byte(pw))
		assert.Truef(t, match, "Password '%s' didn't match expected format", pw)
	}
}
