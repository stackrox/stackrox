## Why

<!--
The problem or goal, in one to three sentences, in your own words.
Who is affected and what is wrong or missing today. Link the issue or Jira if there is one.
Write it so it stays true even if a different fix were chosen. No raw prompts or chat excerpts.
More guidance: https://github.com/stackrox/stackrox/blob/master/.github/contributing.md
-->

## What changed

<!--
The net change against the base branch, at a high level. Summarize the net change; the diff and commit list are already on the PR.
Say what behaves differently for users or callers. Mark mechanical parts (renames, generated code) as such.
-->

## Tradeoffs

<!--
Alternatives you considered and why this one won, plus known downsides or follow-ups.
Nothing worth noting? Write "None." and move on.
-->

## User-facing documentation

- [ ] [CHANGELOG.md](https://github.com/stackrox/stackrox/blob/master/CHANGELOG.md) is updated **OR** update is not needed
- [ ] [documentation PR](https://spaces.redhat.com/display/StackRox/Submitting+a+User+Documentation+Pull+Request) is created and is linked above **OR** is not needed

## Testing and quality

- [ ] the change is production ready: the change is [GA](https://github.com/stackrox/stackrox/blob/master/PR_GA.md), or otherwise the functionality is gated by a [feature flag](https://github.com/stackrox/stackrox/blob/master/pkg/features/README.md)
- [ ] CI results are [inspected](https://docs.google.com/document/d/1d5ga073jkv4CO1kAJqp8MPGpC6E1bwyrCGZ7S5wKg3w/edit?tab=t.0#heading=h.w4ercgtcg0xp)

### Automated testing

<!--
If no tests have been contributed, please explain why unless it's obvious,
e.g., the PR is a one-line comment change.
-->

- [ ] added unit tests
- [ ] added e2e tests
- [ ] added regression tests
- [ ] added compatibility tests
- [ ] modified existing tests

## Proof

<!--
What would convince a reviewer who never opens your branch? Keep it short.
Do not list unit test or lint runs CI already reports; link the run if you need to.
No behavior change (refactor, docs, comments)? One line here is enough; leave the subsections below empty.
-->

### Before and after

<!--
Same input and environment, base vs this PR.
UI: screenshots or a short recording. Backend: command output, API request and response, a log line, or a metric.
-->

### Rerun it

<!-- Commands or steps a reviewer can paste, with the directory to run them from. Long output goes in a <details> block. -->

### Not checked

<!-- What you did not verify, or "None." -->
