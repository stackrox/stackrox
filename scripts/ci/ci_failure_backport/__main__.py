#!/usr/bin/env python3
"""Entry point: scripts/ci/ci-failure-backport.py {label,jira}.

Also runnable as ``python3 -m scripts.ci.ci_failure_backport``.
"""

import argparse
import sys
import traceback

from scripts.ci.ci_failure_backport.config import (
    ConfigError,
    JiraBackportConfig,
    LabelerConfig,
)
from scripts.ci.ci_failure_backport.jira_backport import run_jira_backport
from scripts.ci.ci_failure_backport.labeler import run_labeler


def main(argv: list[str] | None = None) -> int:
    """Parse the subcommand and dispatch to it."""
    parser = argparse.ArgumentParser(
        prog="ci_failure_backport",
        description="Automated backports of CI-failure fixes.",
    )
    subparsers = parser.add_subparsers(dest="command", required=True)
    subparsers.add_parser(
        "label",
        help="Label a merged CI-failure fix PR for backporting (runs on push to master)",
    )
    subparsers.add_parser(
        "jira",
        help="Handle the Jira side of a CI-failure backport (runs in backport-pr.yaml)",
    )
    args = parser.parse_args(argv)

    try:
        if args.command == "label":
            return run_labeler(LabelerConfig.from_env())
        return run_jira_backport(JiraBackportConfig.from_env())
    except ConfigError as e:
        print(f"ERROR: {e}", file=sys.stderr)
        return 1
    except Exception:  # noqa: BLE001 - unexpected errors must fail the step with exit code 2
        traceback.print_exc()
        return 2


if __name__ == "__main__":
    sys.exit(main())
