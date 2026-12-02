// Command gha-template-injection is a ratchet check against GitHub Actions
// expressions spliced into the body of `run:` steps.
//
// `${{ ... }}` inside a `run:` body is textual substitution performed by GitHub
// before bash/python parses the script, so a value containing quotes, `$(...)`,
// `;` or newlines becomes code. Values must be passed through `env:` and read
// back as "$VAR" / os.environ['VAR'] instead.
//
// Existing splices that were judged low-risk are recorded in a baseline file.
// The check fails when a splice is added that is not in the baseline, or when a
// baseline entry no longer exists, so the baseline only ever shrinks. Entries
// are keyed by file and expression text rather than line number, so unrelated
// edits that shift lines do not break the check.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pkg/errors"
	"gopkg.in/yaml.v3"
)

const updateCommand = "make github-actions-template-injection-baseline"

var (
	exprRe = regexp.MustCompile(`(?s)\$\{\{\s*(.*?)\s*\}\}`)

	scanGlobs = []string{
		".github/workflows/*.yaml",
		".github/workflows/*.yml",
		".github/actions/*/action.yaml",
		".github/actions/*/action.yml",
	}
)

// key identifies a spliced expression independently of its line number.
type key struct {
	path string
	expr string
}

// findings maps each spliced expression to the lines it occurs on.
type findings map[key][]int

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the check and returns the process exit code: 0 on success, 1
// when findings differ from the baseline, 2 on usage or I/O errors.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("gha-template-injection", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", ".", "repository root")
	baselineFile := flags.String("baseline", ".github/template-injection-baseline.json", "baseline file, relative to -root")
	update := flags.Bool("update-baseline", false, "rewrite the baseline from the current findings")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	found, err := scan(os.DirFS(*root))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	baselinePath := filepath.Join(*root, *baselineFile)

	if *update {
		if err := writeBaseline(baselinePath, found); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		fmt.Fprintf(stdout, "Wrote %d findings to %s\n", found.total(), baselinePath)
		return 0
	}

	baseline, err := readBaseline(baselinePath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	added, stale := compare(found, baseline)
	for _, msg := range added {
		fmt.Fprintln(stderr, msg)
	}
	if len(added) > 0 {
		fmt.Fprintln(stderr, "\nPass the value through `env:` and reference it as \"$VAR\" (shell) or "+
			"os.environ['VAR'] (python) instead of splicing the expression into the script.")
	}
	for _, msg := range stale {
		fmt.Fprintln(stderr, msg)
	}
	if len(stale) > 0 {
		fmt.Fprintf(stderr, "\nRun `%s` and commit the result to shrink the baseline.\n", updateCommand)
	}
	if len(added) > 0 || len(stale) > 0 {
		return 1
	}
	return 0
}

// scan returns all expressions spliced into `run:` bodies of the workflow and
// composite action files in fsys.
func scan(fsys fs.FS) (findings, error) {
	found := findings{}
	for _, glob := range scanGlobs {
		paths, err := fs.Glob(fsys, glob)
		if err != nil {
			return nil, errors.Wrapf(err, "globbing %s", glob)
		}
		for _, path := range paths {
			data, err := fs.ReadFile(fsys, path)
			if err != nil {
				return nil, errors.Wrapf(err, "reading %s", path)
			}
			var doc yaml.Node
			if err := yaml.Unmarshal(data, &doc); err != nil {
				return nil, errors.Wrapf(err, "parsing %s", path)
			}
			found.collect(path, &doc)
		}
	}
	return found, nil
}

func (f findings) collect(path string, n *yaml.Node) {
	switch n.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			f.collect(path, c)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			// `defaults.run` is a mapping, so only scalar values are scripts.
			if k.Value == "run" && v.Kind == yaml.ScalarNode {
				f.addScript(path, v)
				continue
			}
			f.collect(path, v)
		}
	}
}

func (f findings) addScript(path string, v *yaml.Node) {
	firstLine := v.Line
	if v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		// Block scalar content starts on the line after the `|` / `>` indicator.
		firstLine++
	}
	for _, m := range exprRe.FindAllStringSubmatchIndex(v.Value, -1) {
		k := key{path: path, expr: strings.Join(strings.Fields(v.Value[m[2]:m[3]]), " ")}
		f[k] = append(f[k], firstLine+strings.Count(v.Value[:m[0]], "\n"))
	}
}

func (f findings) total() int {
	var n int
	for _, lines := range f {
		n += len(lines)
	}
	return n
}

// compare returns one message per expression that occurs more often than the
// baseline allows (added) or less often than recorded (stale).
func compare(found findings, baseline map[key]int) (added, stale []string) {
	keys := make([]key, 0, len(found)+len(baseline))
	for k := range found {
		keys = append(keys, k)
	}
	for k := range baseline {
		if _, ok := found[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b key) int {
		return strings.Compare(a.path+"\x00"+a.expr, b.path+"\x00"+b.expr)
	})

	for _, k := range keys {
		lines := found[k]
		switch have, allowed := len(lines), baseline[k]; {
		case have > allowed:
			lineStrs := make([]string, 0, len(lines))
			for _, l := range lines {
				lineStrs = append(lineStrs, fmt.Sprint(l))
			}
			added = append(added, fmt.Sprintf("%s:%s: '${{ %s }}' is spliced into a run step",
				k.path, strings.Join(lineStrs, ","), k.expr))
		case have < allowed:
			stale = append(stale, fmt.Sprintf("%s: '${{ %s }}' was removed %d time(s) but is still in the baseline",
				k.path, k.expr, allowed-have))
		}
	}
	return added, stale
}

func readBaseline(path string) (map[key]int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.Wrapf(err, "reading baseline (create it with `%s`)", updateCommand)
	}
	var raw map[string]map[string]int
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.Wrapf(err, "parsing baseline %s", path)
	}
	baseline := make(map[key]int)
	for path, exprs := range raw {
		for expr, count := range exprs {
			baseline[key{path: path, expr: expr}] = count
		}
	}
	return baseline, nil
}

func writeBaseline(path string, found findings) error {
	raw := make(map[string]map[string]int)
	for k, lines := range found {
		if raw[k.path] == nil {
			raw[k.path] = make(map[string]int)
		}
		raw[k.path][k.expr] = len(lines)
	}
	// encoding/json sorts map keys, keeping the file diff-friendly. HTML escaping
	// is disabled so expressions like `a && b` stay readable.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(raw); err != nil {
		return errors.Wrap(err, "encoding baseline")
	}
	return errors.Wrapf(os.WriteFile(path, buf.Bytes(), 0o644), "writing baseline %s", path)
}
