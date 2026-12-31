import json
import os
import subprocess
import tempfile
import unittest
from unittest import mock

import e2e_dispatch

BASE_ENV = {
    'event_name': 'pull_request',
    'is_fork': 'false',
    'is_draft': 'false',
    'ui_only_change': 'false',
    'pr_number': '123',
    'repo': 'stackrox/stackrox',
    'ref_name': 'some-branch',
}


def run_main(env_overrides, pr_labels):
    env = {f'input__{k}': v for k, v in {**BASE_ENV, **env_overrides}.items()}
    with tempfile.NamedTemporaryFile(mode='r', encoding='utf-8') as gh_output:
        env['GITHUB_OUTPUT'] = gh_output.name
        gh = mock.create_autospec(
            subprocess.run,
            return_value=mock.Mock(stdout='\n'.join(pr_labels) + '\n'))
        with mock.patch.dict(os.environ, env), \
                mock.patch.object(e2e_dispatch.subprocess, 'run', gh):
            e2e_dispatch.main()
        outputs = dict(line.strip().split('=', 1) for line in gh_output if '=' in line)
        return json.loads(outputs['jobs']), outputs


class E2EDispatchTest(unittest.TestCase):

    def test_job_selection(self):
        pilot = 'e2e-multicluster-compliance-kind'
        sensor_recovery = 'e2e-multicluster-sensor-recovery-kind'
        cases = {
            'master push': (
                {'event_name': 'push', 'ref_name': 'master'}, (),
                {pilot: False, sensor_recovery: False, 'e2e-byodb-tests': True},
            ),
            'nightly push': (
                {'event_name': 'push', 'ref_name': '3.74.0-x-nightly-1'}, (),
                {pilot: False, sensor_recovery: False},
            ),
            'unlabeled PR': ({}, (), {pilot: False, sensor_recovery: False}),
            'labeled PR': ({}, (pilot,), {pilot: True, sensor_recovery: False}),
            'labeled PR with sensor recovery': (
                {}, (sensor_recovery,), {pilot: False, sensor_recovery: True},
            ),
            'labeled fork PR': ({'is_fork': 'true'}, (pilot,), {pilot: False}),
        }
        for name, (env, labels, expected_jobs) in cases.items():
            with self.subTest(name=name):
                jobs, _ = run_main(env, labels)
                for job, expected in expected_jobs.items():
                    self.assertIs(jobs[job], expected, job)

    def test_wait_for_images_gating(self):
        pilot = 'e2e-multicluster-compliance-kind'
        sensor_recovery = 'e2e-multicluster-sensor-recovery-kind'
        cases = {
            # Both kind-ocp jobs preflight their own image sets inside their
            # reusable workflow, so a selection of only those jobs must not
            # gate the shared wait-for-images job on images they never pull.
            'draft PR with only the recovery label': (
                {'is_draft': 'true'}, (sensor_recovery,),
                {sensor_recovery: True}, False,
            ),
            # Same deliberate exemption for the compliance case: it waits for
            # its own scanner images inside its workflow.
            'draft PR with only the compliance label': (
                {'is_draft': 'true'}, (pilot,),
                {pilot: True}, False,
            ),
            # A job that consumes the shared wait restores it.
            'draft PR with recovery and a shared-wait job': (
                {'is_draft': 'true'}, (sensor_recovery, 'e2e-byodb-tests'),
                {sensor_recovery: True, 'e2e-byodb-tests': True}, True,
            ),
            # Existing semantics: the shared wait follows the default and UI
            # selections on non-draft PRs and always runs off PR events.
            'non-draft PR without labels': ({}, (), {}, True),
            'non-draft UI-only PR': (
                {'ui_only_change': 'true'}, (), {'e2e-ui-tests-gke': True}, True,
            ),
            'master push': ({'event_name': 'push', 'ref_name': 'master'}, (), {}, True),
            'draft PR without labels': ({'is_draft': 'true'}, (), {}, False),
        }
        for name, (env, labels, expected_jobs, expected_wait) in cases.items():
            with self.subTest(name=name):
                jobs, outputs = run_main(env, labels)
                for job, expected in expected_jobs.items():
                    self.assertIs(jobs[job], expected, job)
                self.assertIs(outputs['wait-for-gha-images'] == 'true', expected_wait)

    def test_wait_for_konflux_images_gating(self):
        sensor_recovery = 'e2e-multicluster-sensor-recovery-kind'
        cases = {
            # Neither multicluster case consumes the Konflux preflight output,
            # so the explicit build label alone must not start the parent
            # Konflux wait when only such a case is selected.
            'draft PR with recovery and konflux-build labels': (
                {'is_draft': 'true'}, (sensor_recovery, 'konflux-build'),
                {sensor_recovery: True}, False,
            ),
            # A selected Konflux consumer restores the wait.
            'draft PR with recovery, konflux-build and a Konflux consumer': (
                {'is_draft': 'true'},
                (sensor_recovery, 'konflux-build', 'e2e-qa-tests-gke-konflux'),
                {sensor_recovery: True, 'e2e-qa-tests-gke-konflux': True}, True,
            ),
            # Existing semantics: off PR events the wait always runs; on PRs
            # without a selected Konflux consumer it never does.
            'master push': ({'event_name': 'push', 'ref_name': 'master'}, (), {}, True),
            'draft PR with only the recovery label': (
                {'is_draft': 'true'}, (sensor_recovery,),
                {sensor_recovery: True}, False,
            ),
            'draft PR with only the konflux-build label': (
                {'is_draft': 'true'}, ('konflux-build',), {}, False,
            ),
        }
        for name, (env, labels, expected_jobs, expected_wait) in cases.items():
            with self.subTest(name=name):
                jobs, outputs = run_main(env, labels)
                for job, expected in expected_jobs.items():
                    self.assertIs(jobs[job], expected, job)
                self.assertIs(outputs['wait-for-konflux-images'] == 'true', expected_wait)


if __name__ == '__main__':
    unittest.main()
