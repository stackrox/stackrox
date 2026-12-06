// Package ruleengine defines the interface used to match the changed paths
// against rules that defines what jobs to run or skip
package ruleengine

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Decision is one selection run's plan: an action ("run" or "skip") per
// CI target, plus a human-readable trace.
type Decision struct {
	// Actions maps a target to "run" or "skip". Undecided targets are
	// absent; Action reports "run" for them, so callers fail safe.
	Actions map[string]string
	// RunAll reports that a run_all trigger fired, overriding every rule.
	RunAll bool
	// RunAllReason names the trigger that fired and what matched.
	RunAllReason string
	// Log explains the plan for humans.
	Log string
}

// Action reports the action for one target; anything undecided runs.
func (d Decision) Action(target string) string {
	if action := d.Actions[target]; action != "" {
		return action
	}
	return "run"
}

// String renders the plan as sorted "<target> <action>" lines.
func (d Decision) String() string {
	if len(d.Actions) == 0 {
		return "all targets run\n"
	}
	var text strings.Builder
	for _, job := range slices.Sorted(maps.Keys(d.Actions)) {
		fmt.Fprintf(&text, "%s %s\n", job, d.Actions[job])
	}
	return text.String()
}

// PlanInput is one plan request: the changed paths plus PR context the rules
// can condition on (currently labels, for run_all triggers).
type PlanInput struct {
	// Changed is the pull request's changed files, detected upstream
	// (e.g. detect-changes).
	Changed []string
	// Labels are the pull request's GitHub labels.
	Labels []string
}

// Engine selects jobs for one rules format; replacing it replaces the language.
type Engine interface {
	// Plan matches the plan input against rules to decide run/skip per job.
	Plan(rules []byte, in PlanInput) (Decision, error)
}
