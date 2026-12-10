---
name: babysit-ci
description: "Babysit CI on a StackRox PR: reactively watch both GitHub Actions and Prow checks, react to each result as it lands, triage failures, and summarize. Use when asked to watch/babysit CI or PR checks."
disable-model-invocation: true
---

# Babysit CI

Reactively monitor CI on a GitHub PR (default repo: `stackrox/stackrox`) until every check
is terminal, triaging failures as they land instead of waiting for the full run to finish.

## Check types

`gh pr checks <PR-number> -R stackrox/stackrox` lists both kinds:
- **GitHub Actions** — plain names (e.g. `go (GOTAGS="")`, `style-check`,
  `local-roxctl-tests`). They start automatically, but **SKIP on draft PRs**.
- **Prow jobs** — names prefixed `ci/prow/` (e.g. `ci/prow/gke-qa-e2e-tests`). They run
  only when explicitly triggered with a `/test` comment, and they **DO work on draft PRs**.

## Workflow

1. **Trigger tests (only if the user asks, or if no tests are running yet).** Post ALL
   Prow `/test <job>` commands as a SINGLE PR comment — never one comment per job.
   Typical relevant jobs: `gke-qa-e2e-tests`, `ocp-4-12-qa-e2e-tests`,
   `gke-version-compatibility-tests`, `gke-nongroovy-compatibility-tests`.

2. **Arm a background watcher.** Run the bundled `watch-checks.sh` (in this skill's
   directory) via Bash with `run_in_background: true`:

   ```bash
   .claude/skills/babysit-ci/watch-checks.sh <PR-number> [--interval 90] [--timeout 360] --state-file <session-state-file>
   ```

   Allocate ONE state file PATH per monitoring session that does NOT exist yet (e.g.
   `STATE_FILE="$(mktemp -d)/state"`; the watcher creates the file itself — an
   already-existing empty file would be treated as a resumed empty snapshot), pass it
   via `--state-file` on EVERY watcher invocation of that session, and remove it when
   the session ends. A fresh session must NOT resume an old snapshot: a stale one
   would suppress the first-poll failure report and could make the watcher treat a
   pre-existing failure as already-known.

   If tests were triggered recently — by you in step 1, or by the user just before this
   skill was invoked — add `--completion-grace 120` and `--expect <comma-separated
   entries>` for every (re)triggered job, yours or the user's (e.g.
   `--expect ci/prow/gke-qa-e2e-tests`); if you do not know which jobs were triggered,
   ask the user. For jobs YOU triggered, also pass `--expect-since <timestamp>`:
   capture the UTC time right before posting the `/test` comment
   (`date -u +%Y-%m-%dT%H:%M:%SZ`), so completion waits for the NEW execution rather
   than accepting a pre-existing terminal result for a rerun job. Prow checks report
   no start time, so `--expect-since` cannot filter them; for ANY re-triggered job
   that already has a result on the board (yours or the user's), append `@<its
   current link>` to that `--expect` entry instead — the watcher then waits for a
   check with a DIFFERENT link, which is evidence of the new execution.
   Newly triggered jobs take a moment to register; completion is only accepted
   once every expected execution has appeared and the board has stayed complete for
   the grace period.

   Run the watcher UNFILTERED. Do not pass `--only` for this workflow: a filtered
   watcher would hide failures outside the filter until every filtered check finishes,
   delaying their triage.

   Its first poll establishes the baseline (possibly empty when no checks run yet) and
   immediately reports any checks that have already FAILED, so they are triaged right
   away instead of silently becoming part of the baseline. It exits as soon as a check
   newly reaches a terminal state, printing only the new result(s). The snapshot is
   persisted to the state file, so re-arming the watcher after a notification does not
   miss results that land in between; a resumed watcher reports only results that are
   new since its saved snapshot. If the harness offers a `Monitor` tool with until-loop
   support, prefer that; the script is the portable fallback and reference
   implementation.

3. **React to each watcher notification immediately.** Read the background task's output
   file; it prints only the newly terminal check(s) with their state and run URL (a
   `cancel` state, e.g. a run aborted by a newer push, is reported like a failure —
   usually it just means a newer run superseded it; a `skipping` result is
   informational). Then re-arm
   the watcher (run the script again in the background) so later results keep arriving —
   re-using the session's `--state-file`, and keeping `--completion-grace`,
   `--expect` and `--expect-since` if the session used them (dropping any of
   these on a re-arm could let the old board signal completion before newly
   triggered jobs register).
   UNLESS it also printed `=== ALL CHECKS TERMINAL ===`, which means the run is complete:
   skip re-arming. Triage any failure it reported first, then go to the final summary.
   - **Pass** — report briefly and re-arm.
   - **Watcher exit 1 (timeout) or 3 (repeated poll failures)** — tell the user that
     monitoring stopped, including the watcher's last diagnostic (exit 3 usually means
     expired authentication or a network problem; the warnings name it). Re-arm only if
     the cause looks transient; do not blindly re-arm on repeated exit 3.
   - **Watcher exit 2 (missing jq or a usage error) or 4 (state file problem)** — tell
     the user that monitoring stopped and show the watcher's error message. Re-arm only
     after the underlying problem is fixed (jq installed, arguments corrected, or the
     state-file directory restored).
   - **Fail** — do NOT wait for the remaining checks; start triage right away and re-arm
     the watcher in parallel:
     - `ci/prow/` failure: launch the `stackrox-ci-failure-investigator` agent with the PR
       number and the failing job name; it downloads artifacts and does root-cause analysis.
     - GitHub Actions failure: fetch the log with `gh run view <run-id> -R stackrox/stackrox
       --log-failed`. That requires the whole RUN to have finished; if a sibling job is
       still running, fetch the failed job's log directly instead:
       `gh api repos/stackrox/stackrox/actions/jobs/<job-id>/logs` (the `<job-id>` is the
       trailing number of the job URL in the watcher report). Analyze the log yourself.

4. **Finish.** When every check is terminal (or the user calls it off), give a summary
   table of all checks and their outcomes, and flag anything that failed.

## Cautions

- Never use `gh pr view --json ...` in scripts — it can fail on tokens missing the
  `read:org` scope. Use `gh pr checks` or the REST API (`gh api repos/.../pulls/N`).
- `gh pr checks` exits non-zero when any check has failed; scripts must not treat that
  exit code as a fatal error.

## Development

After changing `watch-checks.sh`, run the co-located regression suite
`test-watch-checks.sh` (self-contained: it fakes `gh` and needs no cluster or
network) and make it pass before committing. `QUICK=1` skips the slow timing
tests.
