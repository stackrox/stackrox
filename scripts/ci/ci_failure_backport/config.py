"""Configuration from environment for the CI-failure backporter."""

import json
import os
import re
from dataclasses import dataclass

BACKPORT_LABEL_PATTERN = r"backport (release-[0-9]+\.[0-9]+)"


class ConfigError(Exception):
    """Invalid or missing configuration."""


def _require_env(name: str) -> str:
    value = os.environ.get(name)
    if not value:
        msg = f"{name} environment variable is required"
        raise ConfigError(msg)
    return value


@dataclass
class LabelerConfig:
    """Configuration for the `label` command (runs on push to master)."""

    repo: str
    github_token: str
    jira_user: str
    jira_token: str
    sha: str | None
    pr_number: int | None
    dry_run: bool
    summary_path: str | None

    @classmethod
    def from_env(cls) -> "LabelerConfig":
        """Build the configuration from environment variables."""
        github_token = _require_env("GH_TOKEN")
        jira_user = _require_env("JIRA_USER")
        jira_token = _require_env("JIRA_TOKEN")

        sha = os.environ.get("SHA") or None
        pr_number_raw = os.environ.get("PR_NUMBER") or None
        pr_number = int(pr_number_raw) if pr_number_raw else None
        if not sha and not pr_number:
            msg = "Either SHA or PR_NUMBER must be set"
            raise ConfigError(msg)

        return cls(
            repo=os.environ.get("GITHUB_REPOSITORY", "stackrox/stackrox"),
            github_token=github_token,
            jira_user=jira_user,
            jira_token=jira_token,
            sha=sha if pr_number is None else None,
            pr_number=pr_number,
            dry_run=os.environ.get("DRY_RUN", "").lower() == "true",
            summary_path=os.environ.get("GITHUB_STEP_SUMMARY"),
        )


@dataclass
class JiraBackportConfig:
    """Configuration for the `jira` command (runs inside backport-pr.yaml)."""

    repo: str
    github_token: str
    jira_user: str
    jira_token: str
    label: str
    original_pr: int
    created_prs: dict[str, int]
    summary_path: str | None
    dry_run: bool = False

    @classmethod
    def from_env(cls) -> "JiraBackportConfig":
        """Build the configuration from environment variables."""
        github_token = _require_env("GH_TOKEN")
        jira_user = _require_env("JIRA_USER")
        jira_token = _require_env("JIRA_TOKEN")
        label = _require_env("LABEL")
        original_pr_raw = _require_env("ORIGINAL_PR")
        created_prs_raw = _require_env("CREATED_PRS")

        if not re.fullmatch(BACKPORT_LABEL_PATTERN, label):
            msg = f"LABEL does not match a backport label: {label!r}"
            raise ConfigError(msg)

        return cls(
            repo=os.environ.get("GITHUB_REPOSITORY", "stackrox/stackrox"),
            github_token=github_token,
            jira_user=jira_user,
            jira_token=jira_token,
            label=label,
            original_pr=int(original_pr_raw),
            created_prs=parse_created_prs(created_prs_raw),
            summary_path=os.environ.get("GITHUB_STEP_SUMMARY"),
            dry_run=os.environ.get("DRY_RUN", "").lower() == "true",
        )


def parse_created_prs(raw: str) -> dict[str, int]:
    """Parse the tibdex/backport `created_pull_requests` output.

    Args:
        raw: JSON object mapping base branch names to created PR numbers

    Returns:
        Mapping of base branch name to PR number

    Raises:
        ConfigError: If the value is not valid JSON

    """
    try:
        created = json.loads(raw)
    except json.JSONDecodeError as e:
        msg = f"CREATED_PRS is not valid JSON: {e}"
        raise ConfigError(msg) from e
    if not isinstance(created, dict):
        msg = f"CREATED_PRS is not a JSON object: {raw!r}"
        raise ConfigError(msg)
    return {str(base): int(number) for base, number in created.items()}
