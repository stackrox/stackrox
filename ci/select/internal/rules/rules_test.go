package rules

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	data := []byte(`
jobs: [go, postgres, lint]
rules:
  - name: go-unit
    jobs: [go]
    skip_if_only_changed: ['^ui/']
  - name: db
    jobs: [postgres]
    run_if_changed: ['^central/']
  - name: lint
    jobs: [lint]
    always_run: true
`)
	m, err := Parse(data)
	require.NoError(t, err)
	assert.Equal(t, []string{"go", "postgres", "lint"}, m.Jobs)
	require.Len(t, m.Rules, 3)
	assert.Equal(t, []string{"^ui/"}, m.Rules[0].SkipIfOnlyChanged)
	assert.Equal(t, []string{"^central/"}, m.Rules[1].RunIfChanged)
	assert.True(t, m.Rules[2].AlwaysRun)
}

func TestParseRunAll(t *testing.T) {
	data := []byte(`
run_all:
  triggers:
    - name: force-all
      labels: [ci-run-all-tests]
    - name: critical-paths
      if_changed: ['^go\.mod$']
jobs: [go]
rules:
  - name: go-unit
    jobs: [go]
    always_run: true
`)
	m, err := Parse(data)
	require.NoError(t, err)
	require.NotNil(t, m.RunAll)
	require.Len(t, m.RunAll.Triggers, 2)
	assert.Equal(t, []string{"ci-run-all-tests"}, m.RunAll.Triggers[0].Labels)
	assert.Equal(t, []string{`^go\.mod$`}, m.RunAll.Triggers[1].IfChanged)
}

func TestParseRunAllAbsent(t *testing.T) {
	m, err := Parse([]byte("jobs: [go]\nrules:\n  - name: r\n    jobs: [go]\n    always_run: true\n"))
	require.NoError(t, err)
	assert.Nil(t, m.RunAll)
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field": "jobs: [go]\nbogus: 1\n",
		"null value":    "jobs:\n",
		"two documents": "jobs: [go]\n---\njobs: [x]\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(doc))
			require.Error(t, err)
		})
	}
}

func TestCompileRejectsBadPattern(t *testing.T) {
	r := &Rule{Name: "bad", RunIfChanged: []string{"("}}
	require.Error(t, r.Compile())
}

func TestMatchHelpers(t *testing.T) {
	r := &Rule{
		Name:              "r",
		RunIfChanged:      []string{`^central/`},
		SkipIfOnlyChanged: []string{`^ui/`, `!^ui/keep\.txt$`},
	}
	require.NoError(t, r.Compile())

	assert.True(t, r.HasRun())
	assert.True(t, r.HasSkip())

	assert.True(t, r.RunMatchesAny([]string{"pkg/x.go", "central/y.go"}))
	assert.False(t, r.RunMatchesAny([]string{"pkg/x.go"}))

	assert.True(t, r.SkipCoversAll([]string{"ui/a.ts", "ui/b.ts"}))
	assert.False(t, r.SkipCoversAll([]string{"ui/a.ts", "pkg/x.go"}))
	// Empty diff is never covered.
	assert.False(t, r.SkipCoversAll(nil))
	// Exclusion removes the file from the skip set, so coverage breaks.
	assert.False(t, r.SkipCoversAll([]string{"ui/keep.txt"}))
}

func TestClausePresence(t *testing.T) {
	assert.False(t, (&Rule{}).HasRun())
	assert.False(t, (&Rule{}).HasSkip())
}

func TestTriggerMatch(t *testing.T) {
	tr := &Trigger{
		Name:      "t",
		Labels:    []string{"ci-run-all-tests"},
		IfChanged: []string{`^go\.(mod|sum)$`, `!^go\.sum\.bak$`},
	}
	require.NoError(t, tr.Compile())

	fired, reason := tr.Match([]string{"other", "ci-run-all-tests"}, nil)
	assert.True(t, fired)
	assert.Contains(t, reason, `label "ci-run-all-tests"`)

	fired, reason = tr.Match(nil, []string{"pkg/x.go", "go.mod"})
	assert.True(t, fired)
	assert.Contains(t, reason, `file "go.mod"`)

	// An excluded file does not fire the trigger.
	fired, _ = tr.Match(nil, []string{"go.sum.bak"})
	assert.False(t, fired)

	fired, _ = tr.Match([]string{"other"}, []string{"pkg/x.go"})
	assert.False(t, fired)
}

func TestTriggerCompileRejectsBadPattern(t *testing.T) {
	require.Error(t, (&Trigger{Name: "bad", IfChanged: []string{"("}}).Compile())
}
