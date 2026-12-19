// Package secrets redacts credentials that appear in process command-line arguments.
//
// Redaction runs before process indicators are stored or shown, so passwords, tokens,
// and connection-string credentials are replaced with a fixed mask. Built-in patterns
// can be turned off and extra patterns can be added with environment variables; see
// pkg/env/process_indicators.go.
package secrets

import (
	"regexp"
	"strings"
	"sync"

	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/logging"
)

const (
	// RedactedValue replaces a detected secret. The marker is stable so the
	// default "Secret in Process Argument" policy still matches after masking.
	RedactedValue = "*****"

	// PolicyPattern is the process-argument criterion on the default
	// "Secret in Process Argument" policy. It must match arguments after
	// Mask has replaced secret values with RedactedValue.
	PolicyPattern = `(?i)(?:` +
		`--(?:password|passwd|pwd|access-token|access_token|api-key|apikey|api_key|secret-key|secret_key|client-secret|client_secret|auth-token|auth_token|access-key|access_key|private-key|private_key|token|secret)(?:=|\s+)\S+` +
		`|` +
		`[a-z][a-z0-9+.-]*://[^:\s"'/@]+:[^@\s"'/@]+@` +
		`|` +
		`authorization\s*:\s*(?:bearer|basic|token)\s+\S+` +
		`|` +
		`(?:x-api-key|x-auth-token|x-access-token|api-key)\s*:\s*\S+` +
		`|` +
		`[?&](?:access_token|access-token|client_secret|client-secret|api_key|apikey|api-key|password|passwd|pwd|token|secret)=[^&\s"']+` +
		`|` +
		`(?:^|\s)(?:-u|--user)(?:=|\s+)[^:\s"']+:\S+` +
		`)`

	patternFlags         = "flags"
	patternConnectionURI = "connection-uri"
	patternAuthorization = "authorization-header"
	patternAPIKeyHeader  = "api-key-header"
	patternQuery         = "query"
	patternUserFlag      = "user-flag"
	extraRegexSeparator  = ";;"
)

var (
	log = logging.LoggerForModule()

	// Longer flag names are listed before shorter ones so --secret-key is not
	// treated as --secret.
	flagNames = `password|passwd|pwd|access-token|access_token|api-key|apikey|api_key|secret-key|secret_key|client-secret|client_secret|auth-token|auth_token|access-key|access_key|private-key|private_key|token|secret`

	builtins = []pattern{
		{id: patternFlags, group: 2, re: regexp.MustCompile(`(?i)((?:^|[\s"'])--(?:` + flagNames + `)(?:=|\s+))("[^"]*"|'[^']*'|[^\s"']+)`)},
		{id: patternUserFlag, group: 3, re: regexp.MustCompile(`(?i)((?:^|\s)(?:-u|--user)(?:=|\s+))([^:\s"']+):(\S+)`)},
		{id: patternConnectionURI, group: 2, re: regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^:\s"'/@]+):([^@\s"'/@]+)@`)},
		{id: patternAuthorization, group: 2, re: regexp.MustCompile(`(?i)(authorization\s*:\s*(?:bearer|basic|token)\s+)("[^"]*"|'[^']*'|[^\s"']+)`)},
		{id: patternAPIKeyHeader, group: 2, re: regexp.MustCompile(`(?i)((?:x-api-key|x-auth-token|x-access-token|api-key)\s*:\s*)("[^"]*"|'[^']*'|[^\s"']+)`)},
		{id: patternQuery, group: 2, re: regexp.MustCompile(`(?i)([?&](?:access_token|access-token|client_secret|client-secret|api_key|apikey|api-key|password|passwd|pwd|token|secret)=)([^&\s"']+)`)},
	}

	patternMu     sync.Mutex
	patternKey    string
	activePattern []pattern
)

type pattern struct {
	id    string
	re    *regexp.Regexp
	group int
}

// Mask returns args with detected secret values replaced by RedactedValue.
// The result is stable when Mask is applied more than once.
func Mask(args string) string {
	if args == "" {
		return args
	}
	patterns := activePatterns()
	if len(patterns) == 0 {
		return args
	}
	if !mayContainSecret(args) && !hasExtra(patterns) {
		return args
	}
	masked := args
	for _, p := range patterns {
		masked = redactGroup(masked, p.re, p.group)
	}
	return masked
}

func mayContainSecret(args string) bool {
	return strings.Contains(args, "--") ||
		strings.Contains(args, "://") ||
		strings.Contains(args, ":") ||
		strings.Contains(args, "?") ||
		strings.Contains(args, "&") ||
		strings.Contains(args, "-u")
}

func hasExtra(patterns []pattern) bool {
	for _, p := range patterns {
		if p.id == "" {
			return true
		}
	}
	return false
}

func activePatterns() []pattern {
	disabled := env.ProcessArgumentSecretDisabledPatterns.Setting()
	extra := env.ProcessArgumentSecretExtraRegexes.Setting()
	key := disabled + "\n" + extra

	patternMu.Lock()
	defer patternMu.Unlock()
	if key == patternKey {
		return activePattern
	}

	disabledIDs := parseDisabled(disabled)
	compiled := make([]pattern, 0, len(builtins)+1)
	for _, builtin := range builtins {
		if _, skip := disabledIDs[builtin.id]; skip {
			continue
		}
		compiled = append(compiled, builtin)
	}
	compiled = append(compiled, compileExtra(extra)...)
	patternKey = key
	activePattern = compiled
	return activePattern
}

func parseDisabled(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	known := make(map[string]struct{}, len(builtins))
	for _, builtin := range builtins {
		known[builtin.id] = struct{}{}
	}
	disabled := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" {
			continue
		}
		if _, ok := known[id]; !ok {
			log.Warnf("ignoring unknown process-argument secret pattern id %q", id)
			continue
		}
		disabled[id] = struct{}{}
	}
	return disabled
}

func compileExtra(raw string) []pattern {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var compiled []pattern
	for _, part := range strings.Split(raw, extraRegexSeparator) {
		expr := strings.TrimSpace(part)
		if expr == "" {
			continue
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			log.Warnf("ignoring invalid %s entry %q: %v", env.ProcessArgumentSecretExtraRegexes.EnvVar(), expr, err)
			continue
		}
		group := 0
		if re.NumSubexp() > 0 {
			group = 1
		}
		compiled = append(compiled, pattern{re: re, group: group})
	}
	return compiled
}

func redactGroup(s string, re *regexp.Regexp, group int) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range matches {
		if group*2+1 >= len(loc) {
			continue
		}
		start, end := loc[group*2], loc[group*2+1]
		if start < 0 || end <= start || start < last {
			continue
		}
		b.WriteString(s[last:start])
		b.WriteString(RedactedValue)
		last = end
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}
