import json
import os
import subprocess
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


def apply_master_sampling(jobs, inputs):
    """Sample heavy e2e suites on non-PR (branch/tag) events.

    Master takes many pushes per day and every suite runs on every push, so
    near-identical coverage accrues repeatedly (all suites test the same tree
    state distribution). A suite with divisor N runs only on pushes for which
    int(commit_sha, 16) % N == 0 — deterministic per commit, with an expected
    gap of N pushes (a few hours at current push volume), which is acceptable
    canary latency for post-merge signals.

    Sampling never applies to PRs, to release-branch pushes or tag pushes
    (rare and individually significant, unlike master's firehose), or to
    unlisted suites, and is disabled unless the CI_E2E_MASTER_SAMPLING repo
    variable is 'true'.
    """
    sampling_divisors = {
        'e2e-qa-tests-gke': 4,
        'e2e-byodb-tests': 4,
        'e2e-gke-upgrade-tests': 3,
        'e2e-nongroovy-tests-gke': 2,
        'e2e-ui-tests-gke': 2,
    }
    if (inputs.event_name == 'pull_request'
            or getattr(inputs, 'sampling_enabled', '') != 'true'
            or getattr(inputs, 'ref_name', '') != 'master'):
        return

    commit_sha = getattr(inputs, 'commit_sha', '')
    print('master e2e sampling enabled.')
    for job_name, divisor in sampling_divisors.items():
        if job_name not in jobs or divisor <= 1:
            continue
        selected = int(commit_sha, 16) % divisor == 0 if commit_sha else True
        if not selected:
            print(f'sampling: {job_name} skipped for this push '
                  f'(runs deterministically 1-in-{divisor} pushes)')
            jobs[job_name] = False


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
