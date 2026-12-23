package glob

import (
	"testing"

	"github.com/gobwas/glob"
	"github.com/stretchr/testify/assert"
)

func TestPattern(t *testing.T) {
	p := Pattern("*value*")

	_, cached := globCache.Load(p)
	assert.False(t, cached)

	assert.True(t, p.Match("value"))

	_, cached = globCache.Load(p)
	assert.True(t, cached)

	assert.True(t, p.Match("some value"))
}

func TestPatternMatchesExactly(t *testing.T) {
	for name, tc := range map[string]struct {
		pattern string
		subject string
		want    bool
	}{
		"plain text matches itself exactly":           {pattern: "system:serviceaccount:ci:bot", subject: "system:serviceaccount:ci:bot", want: true},
		"escaped star matches its text exactly":       {pattern: `client-\*`, subject: "client-*", want: true},
		"escaped braces match their text exactly":     {pattern: `client-\{alice,bob\}`, subject: "client-{alice,bob}", want: true},
		"escaped brackets match their text exactly":   {pattern: `client-\[a\]`, subject: "client-[a]", want: true},
		"escaped backslash matches its text exactly":  {pattern: `a\\b`, subject: `a\b`, want: true},
		"escaped plain character matches itself":      {pattern: `\-`, subject: "-", want: true},
		"stray closers stay literal":                  {pattern: "client-]}", subject: "client-]}", want: true},
		"comma outside alternation stays text":        {pattern: "a,b", subject: "a,b", want: true},
		"empty pattern matches empty text exactly":    {pattern: "", subject: "", want: true},
		"plain text rejects a different subject":      {pattern: "alice", subject: "bob"},
		"unescaped star matches beyond its text":      {pattern: "client-*", subject: "client-x"},
		"unescaped question matches beyond its text":  {pattern: "client-?", subject: "client-x"},
		"unescaped set matches beyond its text":       {pattern: "client-[abc]", subject: "client-a"},
		"unescaped alternation matches a branch":      {pattern: "client-{alice,bob}", subject: "client-alice"},
		"trailing backslash matches nothing exactly":  {pattern: `client-\`, subject: "client-"},
		"valid multibyte text matches itself exactly": {pattern: "clüent", subject: "clüent", want: true},
		"invalid utf-8 never matches exactly":         {pattern: "\xff\xfe", subject: "\xff\xfe"},
		"escaped bytes never splice a valid sequence": {pattern: "\xc3\\xbc", subject: "ü"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Pattern(tc.pattern).MatchesExactly(tc.subject))
			// An exact match admits its subject and nothing else.
			if tc.want {
				p := Pattern(tc.pattern)
				assert.True(t, p.Match(tc.subject))
				assert.False(t, p.Match(tc.subject+"x"),
					"an exact match must not admit anything beyond its subject")
			}
		})
	}
}

// TestPatternMatchesExactlyDistinguishesTextEqualGlobs pins the separation
// the predicate exists for: a glob that happens to match its own text still
// matches much more, so it is not an exact match even for that text.
func TestPatternMatchesExactlyDistinguishesTextEqualGlobs(t *testing.T) {
	p := Pattern("client-*")
	assert.True(t, p.Match("client-*"))
	assert.False(t, p.MatchesExactly("client-*"))
}

func TestPatternMatchesExactlyInvertsQuoteMeta(t *testing.T) {
	for _, text := range []string{"", "plain", `client-*`, "a]b}c,d", `[\{?*`, `tape\sideways`} {
		t.Run(text, func(t *testing.T) {
			p := Pattern(glob.QuoteMeta(text))
			assert.True(t, p.MatchesExactly(text))
			assert.False(t, p.MatchesExactly(text+"x"))
		})
	}
}
