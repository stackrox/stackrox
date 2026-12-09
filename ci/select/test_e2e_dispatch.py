import json
import os
import subprocess
import tempfile
import unittest
from unittest import mock

import e2e_dispatch

# Inputs main() reads from input__* environment variables.
BASE_ENV = {
    'event_name': 'pull_request',
    'is_fork': 'false',
    'is_draft': 'false',
    'ui_only_change': 'false',
    'pr_number': '123',
    'repo': 'stackrox/stackrox',
    'ref_name': 'some-branch',
}


def run_main(env_overrides, pr_labels=()):
    """Run e2e_dispatch.main() with the given inputs and PR labels.

    Returns the jobs dict the selector emitted.
    """
    env = {f'input__{k}': v for k, v in {**BASE_ENV, **env_overrides}.items()}
    gh_output = tempfile.NamedTemporaryFile(delete=False)
    try:
        env['GITHUB_OUTPUT'] = gh_output.name
        gh = mock.create_autospec(
            subprocess.run,
            return_value=mock.Mock(stdout='\n'.join(pr_labels) + '\n'))
        with mock.patch.dict(os.environ, env), \
                mock.patch.object(e2e_dispatch.subprocess, 'run', gh):
            e2e_dispatch.main()
        with open(env['GITHUB_OUTPUT'], encoding='utf-8') as file:
            outputs = dict(
                line.split('=', 1)
                for line in file.read().splitlines() if '=' in line)
        return json.loads(outputs['jobs'])
    finally:
        os.unlink(gh_output.name)


class E2EDispatchTest(unittest.TestCase):

    def test_master_push_skips_pr_only_pilot(self):
        jobs = run_main({'event_name': 'push', 'ref_name': 'master'})
        self.assertIs(jobs['e2e-multicluster-compliance-kind'], False)
        # Jobs without pr_only keep their push behavior.
        self.assertIs(jobs['e2e-byodb-tests'], True)

    def test_nightly_push_skips_pr_only_pilot(self):
        jobs = run_main({'event_name': 'push', 'ref_name': '3.74.0-x-nightly-1'})
        self.assertIs(jobs['e2e-multicluster-compliance-kind'], False)

    def test_unlabeled_pr_skips_pilot(self):
        jobs = run_main({})
        self.assertIs(jobs['e2e-multicluster-compliance-kind'], False)

    def test_labeled_pr_runs_pilot(self):
        jobs = run_main({}, pr_labels=['e2e-multicluster-compliance-kind'])
        self.assertIs(jobs['e2e-multicluster-compliance-kind'], True)

    def test_labeled_fork_pr_skips_pilot(self):
        jobs = run_main(
            {'is_fork': 'true'}, pr_labels=['e2e-multicluster-compliance-kind'])
        self.assertIs(jobs['e2e-multicluster-compliance-kind'], False)


if __name__ == '__main__':
    unittest.main()
