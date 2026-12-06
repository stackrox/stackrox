package resolver

import (
	"errors"
	"testing"

	"github.com/stackrox/rox/ci/select/internal/ruleengine"
	"github.com/stackrox/rox/ci/select/internal/rules"
	"github.com/stretchr/testify/require"
)

// mapping builds a compiled mapping for the decision tests. It fails the
// test if any pattern does not compile, since the resolver trusts validated
// input.
func mapping(t *testing.T, m rules.Mapping) rules.Mapping {
	t.Helper()
	if m.RunAll != nil {
		for _, tr := range m.RunAll.Triggers {
			require.NoError(t, tr.Compile())
		}
	}
	for _, r := range m.Rules {
		require.NoError(t, r.Compile())
	}
	return m
}

func TestResolve(t *testing.T) {
	m := func(t *testing.T) rules.Mapping {
		return mapping(t, rules.Mapping{
			Jobs: []string{"go", "postgres", "sensor", "ui-e2e", "always"},
			Rules: []*rules.Rule{
				{Name: "go-unit", Jobs: []string{"go"}, SkipIfOnlyChanged: []string{`^ui/`, `^.*\.md$`}},
				{Name: "db", Jobs: []string{"postgres"}, RunIfChanged: []string{`^central/`, `^pkg/`}},
				{Name: "sensor", Jobs: []string{"sensor"}, RunIfChanged: []string{`^sensor/`}},
				{Name: "ui-e2e", Jobs: []string{"ui-e2e"}, SkipIfOnlyChanged: []string{`^.*\.md$`}},
				{Name: "lint", Jobs: []string{"always"}, AlwaysRun: true},
			},
		})
	}

	cases := map[string]struct {
		files []string
		want  map[string]string
	}{
		"empty diff runs everything": {
			files: nil,
			want:  map[string]string{"go": "run", "postgres": "run", "sensor": "run", "ui-e2e": "run", "always": "run"},
		},
		"docs only": {
			files: []string{"README.md"},
			want:  map[string]string{"go": "skip", "postgres": "skip", "sensor": "skip", "ui-e2e": "skip", "always": "run"},
		},
		"ui only": {
			files: []string{"ui/App.tsx"},
			want:  map[string]string{"go": "skip", "postgres": "skip", "sensor": "skip", "ui-e2e": "run", "always": "run"},
		},
		"central change": {
			files: []string{"central/sac/client.go"},
			want:  map[string]string{"go": "run", "postgres": "run", "sensor": "skip", "ui-e2e": "run", "always": "run"},
		},
		"run_if_changed with no match skips": {
			files: []string{"scanner/x.go"},
			want:  map[string]string{"go": "run", "postgres": "skip", "sensor": "skip", "ui-e2e": "run", "always": "run"},
		},
		"run_if_changed with a match runs": {
			files: []string{"sensor/kubernetes/fake.go"},
			want:  map[string]string{"go": "run", "postgres": "skip", "sensor": "run", "ui-e2e": "run", "always": "run"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d := Resolve(ruleengine.PlanInput{Changed: tc.files}, m(t))
			require.Equal(t, tc.want, d.Actions)
		})
	}
}

func TestExclusionPattern(t *testing.T) {
	m := mapping(t, rules.Mapping{
		Jobs: []string{"go"},
		Rules: []*rules.Rule{
			// Skip go when only docs change, but a prefetch list is not a doc.
			{Name: "go", Jobs: []string{"go"}, SkipIfOnlyChanged: []string{
				`^.*\.txt$`, `!^tests/images-to-prefetch\.txt$`,
			}},
		},
	})

	require.Equal(t, "skip", Resolve(ruleengine.PlanInput{Changed: []string{"notes.txt"}}, m).Action("go"))
	require.Equal(t, "run", Resolve(ruleengine.PlanInput{Changed: []string{"tests/images-to-prefetch.txt"}}, m).Action("go"))
	require.Equal(t, "run", Resolve(ruleengine.PlanInput{Changed: []string{"notes.txt", "tests/images-to-prefetch.txt"}}, m).Action("go"))
}

// A '!' hole inside a skip set punches a run-exception out of a broader skip,
// which is how a subset rescue is expressed without a second clause.
func TestExclusionPunchesRunHole(t *testing.T) {
	m := mapping(t, rules.Mapping{
		Jobs: []string{"sensor"},
		Rules: []*rules.Rule{
			{Name: "sensor", Jobs: []string{"sensor"}, SkipIfOnlyChanged: []string{
				`^operator/`, `!^operator/tests/chart/`,
			}},
		},
	})

	require.Equal(t, "skip", Resolve(ruleengine.PlanInput{Changed: []string{"operator/internal/foo.go"}}, m).Action("sensor"))
	require.Equal(t, "run", Resolve(ruleengine.PlanInput{Changed: []string{"operator/internal/foo.go", "operator/tests/chart/v.yaml"}}, m).Action("sensor"))
}

// runAllMapping has a docs-only skip rule that would otherwise skip go, plus
// label- and path-triggered run-all overrides.
func runAllMapping(t *testing.T) rules.Mapping {
	return mapping(t, rules.Mapping{
		Jobs: []string{"go"},
		RunAll: &rules.RunAll{Triggers: []*rules.Trigger{
			{Name: "force-all", Labels: []string{"ci-run-all-tests"}},
			{Name: "critical-paths", IfChanged: []string{`^go\.(mod|sum)$`}},
		}},
		Rules: []*rules.Rule{
			{Name: "go-unit", Jobs: []string{"go"}, SkipIfOnlyChanged: []string{`^.*\.md$`}},
		},
	})
}

func TestRunAllTrigger(t *testing.T) {
	m := runAllMapping(t)

	cases := map[string]struct {
		input ruleengine.PlanInput
	}{
		"label fires":        {input: ruleengine.PlanInput{Labels: []string{"other", "ci-run-all-tests"}, Changed: []string{"README.md"}}},
		"changed file fires": {input: ruleengine.PlanInput{Changed: []string{"README.md", "go.mod"}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			d := Resolve(tc.input, m)
			require.Equal(t, "run", d.Action("go"))
			require.True(t, d.RunAll)
			require.NotEmpty(t, d.RunAllReason)
			require.Contains(t, d.Log, "every job runs")
		})
	}
}

func TestRunAllNotTriggered(t *testing.T) {
	m := runAllMapping(t)
	// Docs-only diff without the label: the skip rule applies, no override.
	d := Resolve(ruleengine.PlanInput{Changed: []string{"README.md"}}, m)
	require.Equal(t, "skip", d.Action("go"))
	require.False(t, d.RunAll)
	require.Empty(t, d.RunAllReason)
}

func TestFallbackRunsEverything(t *testing.T) {
	d := Fallback(errors.New("boom"))
	require.Nil(t, d.Actions)
	require.Equal(t, "run", d.Action("anything"))
	require.Contains(t, d.Log, "selection unavailable")
}
