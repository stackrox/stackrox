"""Select E2E jobs to run based on event context, labels and changed paths."""
import json
import os
import subprocess
from datetime import datetime, timezone
from types import SimpleNamespace
from dataclasses import dataclass

@dataclass
class Job:
    name: str
    require_pr_label: bool = False
    require_konflux_build: bool = False
    is_ui_test: bool = False
    require_nightly: bool = False

    def should_run(self, inputs):
        """Return whether the job is eligible for the workflow inputs.

        An explicit job label bypasses draft, UI-only, and build-label checks,
        but forked pull requests always skip the job.
        """
        if inputs.is_fork == 'true':
            return False

        if inputs.event_name != 'pull_request':
            if self.require_nightly:
                return '-nightly-' in getattr(inputs, 'ref_name', '')
            return True
        elif self.name in inputs.pr_labels:
            return True

        # We are in a PR context, job is not explicitly listed among the PR labels.

        # TODO(ROX-21073): re-enable Konflux for all PR branches
        if self.require_konflux_build and 'konflux-build' not in inputs.pr_labels:
            return False

        if inputs.ui_only_change == 'true':
            # UI test jobs should run on UI-only changes; all other jobs should skip.
            return self.is_ui_test
        if self.require_pr_label:
            return False
        if inputs.is_draft != 'true':
            return True

        return False


# Minimum wall-clock gap between runs of heavy e2e suites on master. The value
# of a suite PASS is proportional to the code change accumulated since its last
# pass, not to the number of pushes: master pushes arrive in bursts, so a
# "1 in N pushes" rule cannot bound detection delay. A wall-clock floor does:
# worst-case added delay for a novel failure is ~T plus the push gap.
#
# Interval choice: a 26-day triage of all 70 master suite failures showed
# ~0 clearly code-caused novel detections (novel tickets surfaced on dependabot
# bumps / test-infra changes; failures are dominated by 5 chronic Jira issues
# and infra conditions). These intervals are therefore a conservative starting
# point that bounds novel-first-sighting delay at ~T, NOT a fitted risk model;
# diff-weighted calibration needs labeled novel-failure data that does not
# exist yet (see the measurement notes; re-triage quarterly and revisit).
SAMPLING_INTERVAL_HOURS = {
    'e2e-qa-tests-gke': 12,
    'e2e-byodb-tests': 12,
    'e2e-gke-upgrade-tests': 6,
    'e2e-nongroovy-tests-gke': 6,
    'e2e-ui-tests-gke': 24,
}


def _gh_api(inputs, endpoint):
    out = subprocess.run(
        ['gh', 'api', endpoint],
        check=True, encoding='utf-8', stdout=subprocess.PIPE, stdin=subprocess.DEVNULL)
    return json.loads(out.stdout)


def _last_master_suite_runs(inputs):
    """Suite -> push time of the most recent master push whose dispatch-run job
    for that suite actually ran (not skipped; in-progress counts as ran).

    Stateless: reconstructed from recent runs of this workflow, so sampling
    needs no writable state (no variables, no artifact fetches)."""
    runs_data = _gh_api(
        inputs,
        f'repos/{inputs.repo}/actions/workflows/e2e-dispatch.yaml/runs?branch=master&per_page=40')
    unresolved = set(SAMPLING_INTERVAL_HOURS)
    last = {}
    for run in runs_data.get('workflow_runs', []):
        if str(run['id']) == str(getattr(inputs, 'run_id', '')):
            continue  # this push's own run is not history yet
        jobs = _gh_api(
            inputs, f'repos/{inputs.repo}/actions/runs/{run["id"]}/jobs?per_page=50').get('jobs', [])
        for suite in list(unresolved):
            ran = any((j['name'] == suite or j['name'].startswith(suite + ' /'))
                      and j['conclusion'] != 'skipped'
                      for j in jobs)
            if ran:
                last[suite] = run['created_at']
                unresolved.discard(suite)
        if not unresolved:
            break
    return last


def apply_master_sampling(jobs, inputs):
    """Skip heavy e2e suites on master pushes when they ran recently.

    Never applies to PRs, release-branch pushes, tag pushes, or unlisted
    suites, and is disabled unless the CI_E2E_MASTER_SAMPLING repo variable is
    'true'. Detection delay for persistent defects is bounded by the suite's
    interval (instead of divisor sampling's measured worst case of 53h).
    Fail-open: if the last-run lookup fails or finds nothing, the suite runs.
    """
    if (inputs.event_name == 'pull_request'
            or getattr(inputs, 'sampling_enabled', '') != 'true'
            or getattr(inputs, 'ref_name', '') != 'master'):
        return

    print('master e2e sampling enabled (time-based intervals).')
    try:
        last_runs = _last_master_suite_runs(inputs)
    except Exception as exc:
        print(f'sampling: could not determine last suite runs ({exc}); running everything.')
        return

    now = datetime.now(timezone.utc)
    for suite, interval_h in SAMPLING_INTERVAL_HOURS.items():
        if suite not in jobs or not jobs[suite]:
            continue
        last = last_runs.get(suite)
        if last is None:
            print(f'sampling: {suite}: no recent run found; running (fail open).')
            continue
        elapsed_h = (now - datetime.fromisoformat(last.replace('Z', '+00:00'))).total_seconds() / 3600
        if elapsed_h < interval_h:
            print(f'sampling: {suite} skipped (last ran {elapsed_h:.1f}h ago, interval {interval_h}h).')
            jobs[suite] = False
        else:
            print(f'sampling: {suite} runs (last ran {elapsed_h:.1f}h ago, interval {interval_h}h).')


def main():
    """Select E2E jobs and append their workflow outputs."""
    inputs = SimpleNamespace(**{
        key.removeprefix('input__'): val
        for (key, val) in os.environ.items()
        if key.startswith('input__')})

    if inputs.event_name != 'pull_request':
        inputs.pr_labels = []
    else:
        p = subprocess.run(
            ['gh', 'pr', 'view', inputs.pr_number, '--repo', inputs.repo, '--json', 'labels', '--jq', '.labels[].name'],
            check=True, encoding='utf-8', stdout=subprocess.PIPE, stdin=subprocess.DEVNULL)
        inputs.pr_labels = p.stdout.strip().splitlines()

    for k, v in vars(inputs).items():
        print(f'{k} = {v}')

    jobs_registry = [
        Job(name='e2e-byodb-tests', require_pr_label=True),
        Job(name='e2e-db-backup-restore-tests-gke'),
        Job(name='e2e-db-backup-restore-tests-gke-konflux', require_konflux_build=True),
        Job(name='e2e-gke-upgrade-tests'),
        Job(name='e2e-nongroovy-tests-gke'),
        Job(name='e2e-nongroovy-tests-gke-konflux', require_konflux_build=True),
        Job(name='e2e-qa-tests-gke', require_pr_label=True),
        Job(name='e2e-qa-tests-gke-konflux', require_konflux_build=True),
        Job(name='e2e-qa-tests-ocp-fips-konflux', require_konflux_build=True),
        Job(name='e2e-tls-compliance-ocp', require_pr_label=True, require_nightly=True),
        Job(name='e2e-tls-compliance-ocp-konflux', require_pr_label=True, require_konflux_build=True, require_nightly=True),
        Job(name='e2e-ui-tests-gke', require_pr_label=True, is_ui_test=True),
        Job(name='e2e-ui-tests-gke-konflux', require_konflux_build=True, is_ui_test=True),
    ]

    with open(os.environ['GITHUB_OUTPUT'], mode='at', encoding='utf-8') as file:
        def write(job, val):
            line = f'{job}={val}'
            print(line)
            file.write(line + '\n')

        jobs = {job.name: job.should_run(inputs) for job in jobs_registry}
        apply_master_sampling(jobs, inputs)

        write('jobs', json.dumps(jobs))

        # Waiting for konflux-built images in PR request context requires the 'konflux-build' PR label.
        wait_for_konflux_images = inputs.event_name != 'pull_request' or ('konflux-build' in inputs.pr_labels and any(jobs.values()))
        write('wait-for-konflux-images', str(wait_for_konflux_images).lower())

if __name__ == '__main__':
    main()
