"""Static checks for the two multicluster fixture modes.

The reusable kind-ocp fixture job (e2e-multicluster-compliance-kind.yaml) runs
in two modes that must stay consistent with the deployments each mode makes:
the compliance default installs a Compliance Operator on both clusters and runs
Central Scanner V4, while the lean fixture (inputs.lean-fixture) installs
neither. The checks below tie each mode's image waits, setup overrides, and
dispatch wiring together so one mode cannot silently keep the other mode's
dependencies.
"""

import re
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
REUSABLE_WORKFLOW = REPO / '.github/workflows/e2e-multicluster-compliance-kind.yaml'
DISPATCH_WORKFLOW = REPO / '.github/workflows/e2e-dispatch.yaml'
SETUP_SCRIPT = REPO / 'tests/e2e/kind-compliance/setup-multicluster-compliance-ci.sh'
COMPLIANCE_BATS = REPO / 'tests/e2e/kind-compliance/verify.bats'

SCANNER_IMAGE_PREFIXES = (
    'stackrox-io/scanner-v4:',
    'stackrox-io/scanner-v4-db:',
)
SHARED_IMAGE_PREFIXES = (
    'stackrox-io/main:',
    'stackrox-io/central-db:',
    'stackrox-io/stackrox-operator:',
    'rhacs-eng/stackrox-operator-bundle:',
)


def workflow_steps(path):
    """Map step name to step block text for a workflow file."""
    steps = {}
    for block in path.read_text(encoding='utf-8').split('      - name: ')[1:]:
        steps[block.split('\n', 1)[0].strip()] = block
    return steps


def job_block(path, job_id):
    """Return one job's YAML block, from its key line to the next job key."""
    lines = path.read_text(encoding='utf-8').splitlines(keepends=True)
    start = next(i for i, line in enumerate(lines) if line.startswith(f'  {job_id}:'))
    end = next(
        (i for i in range(start + 1, len(lines)) if re.match(r'^  [A-Za-z0-9_-]+:$', lines[i])),
        len(lines),
    )
    return ''.join(lines[start:end])


def step_gate(block):
    """Return the step's `if:` expression."""
    match = re.search(r'^        if: (.+)$', block, re.M)
    if match is None:
        raise AssertionError('step has no if: gate')
    return match.group(1)


def step_images(block):
    """Return the literal lines of a step's `image: |` input."""
    match = re.search(r'^          image: \|\n((?:            \S.*\n)+)', block, re.M)
    if match is None:
        raise AssertionError('step has no image: | input')
    return [line.strip() for line in match.group(1).splitlines()]


class MulticlusterFixtureModesTest(unittest.TestCase):

    def test_default_mode_waits_for_scanner_images(self):
        block = workflow_steps(REUSABLE_WORKFLOW)['Wait for the kind deployment images']
        self.assertEqual('${{ !inputs.lean-fixture }}', step_gate(block))
        images = step_images(block)
        for prefix in SCANNER_IMAGE_PREFIXES + SHARED_IMAGE_PREFIXES:
            self.assertTrue(any(img.startswith(prefix) for img in images), prefix)

    def test_lean_mode_skips_scanner_images(self):
        block = workflow_steps(REUSABLE_WORKFLOW)['Wait for the lean fixture images']
        self.assertEqual('${{ inputs.lean-fixture }}', step_gate(block))
        images = step_images(block)
        self.assertFalse([img for img in images if 'scanner' in img])
        for prefix in SHARED_IMAGE_PREFIXES:
            self.assertTrue(any(img.startswith(prefix) for img in images), prefix)

    def test_lean_mode_setup_skips_the_operator_and_disables_scanner(self):
        text = SETUP_SCRIPT.read_text(encoding='utf-8')
        match = re.search(
            r'^if \[\[ "\$\{LEAN_FIXTURE:-\}" == "true" \]\]; then\n(.*?)^else\n(.*?)^fi\n',
            text, re.M | re.S)
        self.assertIsNotNone(match, 'setup script must branch on LEAN_FIXTURE')
        lean_branch, compliance_branch = match.groups()
        self.assertIn('--set "central.spec.scannerV4.scannerComponent=Disabled"', lean_branch)
        self.assertNotIn('install_co', lean_branch)
        self.assertIn('install_co', compliance_branch)
        # Both modes deploy Central from the same tuned roxie config, whose
        # Scanner V4 resources only the compliance mode uses.
        self.assertIn('yaml/roxie-central.yaml', text)

    def test_sensor_recovery_dispatch_selects_the_lean_fixture(self):
        lean_job = job_block(DISPATCH_WORKFLOW, 'e2e-multicluster-sensor-recovery-kind')
        self.assertIn('lean-fixture: true', lean_job)
        compliance_job = job_block(DISPATCH_WORKFLOW, 'e2e-multicluster-compliance-kind')
        self.assertNotIn('lean-fixture', compliance_job)

    def test_compliance_mode_still_verifies_scanning(self):
        self.assertIn('verify_scanning', COMPLIANCE_BATS.read_text(encoding='utf-8'))


if __name__ == '__main__':
    unittest.main()
