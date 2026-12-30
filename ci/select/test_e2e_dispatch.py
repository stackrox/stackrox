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
        outputs = dict(line.split('=', 1) for line in gh_output if '=' in line)
        return json.loads(outputs['jobs'])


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
                jobs = run_main(env, labels)
                for job, expected in expected_jobs.items():
                    self.assertIs(jobs[job], expected, job)


if __name__ == '__main__':
    unittest.main()
