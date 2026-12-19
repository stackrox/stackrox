#!/usr/bin/env python3
"""
CI-failure backporter for StackRox release management.

Labels merged CI-failure fixes for backporting (`label`, run on push to
master) and handles the Jira side of the backports (`jira`, run inside
backport-pr.yaml). Usually invoked by GitHub Actions; see
scripts/ci/ci_failure_backport/README.md for local development.

Usage:
    # Label a merged CI-failure fix PR for backporting
    ./scripts/ci/ci-failure-backport.py label

    # Handle the Jira side of a CI-failure backport
    ./scripts/ci/ci-failure-backport.py jira

Requirements:
- Python 3.10+ (stdlib only, no pip dependencies)
- Environment: GH_TOKEN, JIRA_USER, JIRA_TOKEN, plus command-specific
  variables (SHA or PR_NUMBER and DRY_RUN for `label`; LABEL, ORIGINAL_PR
  and CREATED_PRS for `jira`)
"""

import sys
from pathlib import Path

# Make the repository root importable so the package can use absolute imports.
sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from scripts.ci.ci_failure_backport.__main__ import main  # noqa: E402

if __name__ == "__main__":
    sys.exit(main())
