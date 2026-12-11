package glob

import (
	"strings"
	"unicode/utf8"

	"github.com/gobwas/glob"
	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/sync"
)

// Pattern is expected to be a string with a glob pattern.
type Pattern string

var globCache = sync.Map{}

func (p *Pattern) Compile() error {
	if p == nil {
		return nil
	}
	_, err := p.compile()
	return err
}

func (p *Pattern) compile() (*glob.Pattern, error) {
	g, err := glob.Compile(string(*p))
	if err != nil {
		return nil, errors.WithMessagef(err, "failed to compile %q", string(*p))
	}
	globCache.Store(*p, g)
	return g, nil
}

func (p *Pattern) Match(s string) bool {
	v, ok := globCache.Load(*p)
	if !ok {
		var err error
		if v, err = p.compile(); err != nil {
			return false
		}
	}
	return v.(*glob.Pattern).Match(s)
}

func (p Pattern) Ptr() *Pattern {
	return &p
}

// MatchesExactly reports whether s is the only string the pattern matches:
// the pattern carries no unescaped special, and its decoded text equals s.
//
// For example, Pattern(`client-\*`).MatchesExactly("client-*") is true — the
// escaped star makes the pattern a synonym for that text — while
// Pattern("client-*").MatchesExactly("client-*") is false: the unescaped
// star matches any suffix, so the subject equaling the pattern's text does
// not make it an identity. A MatchesExactly report of true implies Match(s);
// the converse does not hold. Invalid UTF-8 never satisfies the predicate:
// gobwas/glob rejects it at compile time, so even a pattern whose decoded
// text compares equal cannot be an identity. The pattern's own bytes are
// validated before decoding, because unescaping can splice bytes into a
// sequence that itself validates although the pattern never compiles.
func (p Pattern) MatchesExactly(s string) bool {
	if !utf8.ValidString(string(p)) {
		return false
	}
	text, isLiteral := p.literalText()
	return isLiteral && text == s
}

// literalText decodes a pattern whose specials are all escaped into the
// literal text it names, and reports false when the pattern contains an
// unescaped special or a trailing backslash. The decoding mirrors
// gobwas/glob, which compiles the patterns: a backslash escapes the next
// character, and `*`, `?`, `[` and `{` end literal text, while `]`, `}` and
// `,` are plain text outside their constructs. QuoteMeta produces exactly
// the escapes it decodes.
func (p Pattern) literalText() (text string, isLiteral bool) {
	var decoded strings.Builder
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			// gobwas/glob rejects a trailing backslash at compile time, so a
			// pattern ending in one is not an identity either.
			if i+1 >= len(p) {
				return "", false
			}
			i++
			decoded.WriteByte(p[i])
		case '*', '?', '[', '{':
			return "", false
		default:
			decoded.WriteByte(p[i])
		}
	}
	return decoded.String(), true
}
