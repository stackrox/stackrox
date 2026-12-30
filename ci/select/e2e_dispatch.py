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
    pr_only: bool = False
    # True for jobs that preflight their own image set inside their workflow
    # and therefore must not gate the shared wait-for-images job.
    own_image_preflight: bool = False

    def should_run(self, inputs):
        """Return whether the job is eligible for the workflow inputs.

        An explicit job label bypasses draft, UI-only, and build-label checks,
        but forked pull requests always skip the job.
        """
        if inputs.is_fork == 'true':
            return False

        if inputs.event_name != 'pull_request':
            if self.pr_only:
                return False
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
        Job(name='e2e-multicluster-compliance-kind', require_pr_label=True, pr_only=True, own_image_preflight=True),
        Job(name='e2e-multicluster-sensor-recovery-kind', require_pr_label=True, pr_only=True, own_image_preflight=True),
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

        write('jobs', json.dumps(jobs))

        # The kind-ocp multicluster jobs preflight their own image sets inside
        # their reusable workflow; a selection of only those jobs must not
        # gate the shared wait on images they never pull.
        wait_for_gha_images = (
            inputs.event_name != 'pull_request'
            or inputs.is_draft != 'true'
            or any(job.should_run(inputs) for job in jobs_registry if not job.own_image_preflight)
        )
        write('wait-for-gha-images', str(wait_for_gha_images).lower())

        # Waiting for konflux-built images in PR request context requires the
        # 'konflux-build' PR label plus a selected job that actually consumes
        # the Konflux preflight output.
        wait_for_konflux_images = (
            inputs.event_name != 'pull_request'
            or ('konflux-build' in inputs.pr_labels
                and any(job.should_run(inputs) for job in jobs_registry if job.require_konflux_build))
        )
        write('wait-for-konflux-images', str(wait_for_konflux_images).lower())


if __name__ == '__main__':
    main()
