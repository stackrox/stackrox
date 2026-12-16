"""CI-failure backport labeler.

Runs on every push to master. Finds the merged PR, checks its ROX Jira
issues for the CI_Failure label, works out the supported release branches,
and adds ``backport release-X.Y`` labels so the existing backport workflow
(``backport-pr.yaml``, tibdex/backport) cherry-picks the fix. Labels MUST
be added with the RHACS bot token: events caused by the default
GITHUB_TOKEN do not trigger other workflows.
"""

import re
import subprocess
from collections.abc import Callable
from typing import Any

from scripts.ci.backport_audit.models import JiraIssue
from scripts.ci.backport_audit.utils import extract_jira_keys, github_warning
from scripts.ci.ci_failure_backport import CI_FAILURE_LABEL, FORK_COMMENTED_LABEL
from scripts.ci.ci_failure_backport.config import LabelerConfig
from scripts.ci.ci_failure_backport.github_api import GitHubRestClient
from scripts.ci.ci_failure_backport.jira_backport import (
    JiraBackportClient,
    fetch_issues,
)
from scripts.ci.ci_failure_backport.lifecycle import (
    _version_key,
    fetch_supported_versions,
    version_to_branch,
)
from scripts.ci.ci_failure_backport.summary import Summary

FALLBACK_BRANCH_COUNT = 3
RELEASE_BRANCH_PATTERN = re.compile(r"release-(\d+)\.(\d+)")
FORK_COMMENT = (
    "This PR fixes a CI failure but was merged from a fork ({url}), so it "
    "cannot be backported automatically. Please backport it to the supported "
    "release branches manually."
)


def select_target_branches(
    supported_versions: list[str], existing_branches: list[str]
) -> list[str]:
    """Intersect Lifecycle-supported versions with existing branches.

    A pre-GA release branch (newer than the newest supported version, e.g. a
    just-cut release-5.1 that the Lifecycle API does not know yet) is
    included too: CI fixes matter most on the branch being stabilized.

    Args:
        supported_versions: Version names from the Product Lifecycle API
        existing_branches: Branch names present in the repository

    Returns:
        Target branch names, newest first

    """
    existing = set(existing_branches)
    targets = {version_to_branch(v) for v in supported_versions} & existing

    newest_supported = max((_version_key(v) for v in supported_versions), default=None)
    if newest_supported:
        for branch in existing:
            match = RELEASE_BRANCH_PATTERN.fullmatch(branch)
            if match and tuple(int(x) for x in match.groups()) > newest_supported:
                targets.add(branch)

    return sorted(targets, key=_branch_version_key, reverse=True)


def compute_labels_to_add(
    pr_labels: list[str],
    pr_number: int,
    target_branches: list[str],
    existing_branches: list[str],
) -> list[str]:
    """Compute the ``backport release-X.Y`` labels still to be added to a PR.

    A branch is skipped when its backport label is already on the PR (a
    person added it) or when the tibdex/backport branch
    ``backport-<PR>-to-<branch>`` already exists (re-run idempotency).

    Args:
        pr_labels: Label names currently on the PR
        pr_number: PR number
        target_branches: Target branch names
        existing_branches: Branch names present in the repository

    Returns:
        Label names to add, in target-branch order

    """
    existing = set(existing_branches)
    labels = []
    for branch in target_branches:
        label = f"backport {branch}"
        if label in pr_labels:
            continue
        if f"backport-{pr_number}-to-{branch}" in existing:
            continue
        labels.append(label)
    return labels


def is_fork_pr(pr: dict[str, Any], repo_full_name: str) -> bool:
    """Check whether a PR's head branch lives outside the target repository."""
    head_repo = (pr.get("head") or {}).get("repo")
    return not head_repo or head_repo.get("full_name") != repo_full_name


def list_remote_branches() -> list[str]:
    """List the branch names present on origin (works with a shallow checkout)."""
    result = subprocess.run(
        ["git", "ls-remote", "--heads", "origin"],
        capture_output=True,
        text=True,
        check=True,
        timeout=120,
    )
    branches = []
    for line in result.stdout.splitlines():
        parts = line.split("\t")
        if len(parts) == 2:
            branches.append(parts[1].removeprefix("refs/heads/"))
    return branches


def run_labeler(
    config: LabelerConfig,
    github: GitHubRestClient | None = None,
    jira: JiraBackportClient | None = None,
    lifecycle_fetch: Callable[[], list[str] | None] | None = None,
    remote_branches: Callable[[], list[str]] | None = None,
) -> int:
    """Label a merged CI-failure fix PR for backporting.

    Args:
        config: LabelerConfig
        github: GitHub client (injectable for tests)
        jira: Jira client (injectable for tests)
        lifecycle_fetch: Fetches supported versions (injectable for tests)
        remote_branches: Lists existing branches (injectable for tests)

    Returns:
        Process exit code

    """
    github = github or GitHubRestClient(config.github_token, config.repo)
    jira = jira or JiraBackportClient(config.jira_user, config.jira_token)
    lifecycle_fetch = lifecycle_fetch or fetch_supported_versions
    remote_branches = remote_branches or list_remote_branches
    summary = Summary(config.summary_path)

    # 1. Find the PR merged by this push (or the explicitly given one).
    if config.pr_number:
        pr = github.get_pr(config.pr_number)
        source = f"PR #{config.pr_number}"
    else:
        pr = github.find_pr_for_commit(config.sha)
        source = f"commit {config.sha}"
    # PRs from the commit→PRs endpoint carry `merged_at` instead of `merged`.
    if not pr or not (pr.get("merged") or pr.get("merged_at")):
        summary.add(f"No merged pull request found for {source}; nothing to do.")
        return 0
    summary.add(f"PR: #{pr['number']} {pr.get('title')}")

    # 2. The PR title carries the Jira keys (the PR title check enforces the
    #    "ROX-NNNN: text" format).
    keys = extract_jira_keys(pr.get("title") or "")
    if not keys:
        summary.add(
            f"No ROX Jira keys found in the title of PR #{pr['number']}; nothing to do."
        )
        return 0

    # 3. Only CI failures are backported. Check this before anything else:
    #    most PRs are not CI-failure fixes, and the fetched issues are reused
    #    below without another Jira call.
    issues = fetch_issues(jira, keys)
    ci_failure_issues = {
        key: issue
        for key, issue in issues.items()
        if CI_FAILURE_LABEL in (issue.labels or [])
    }
    if not ci_failure_issues:
        summary.add(
            f"None of {', '.join(keys)} carries the {CI_FAILURE_LABEL} label; nothing to do."
        )
        return 0
    summary.add(f"CI-failure issue(s): {', '.join(ci_failure_issues)}")

    # 4. Fork PRs cannot be backported by the workflow; ask for a manual one.
    if is_fork_pr(pr, config.repo):
        github_warning(
            f"PR #{pr['number']} was merged from a fork; automated backport is not possible"
        )
        if config.dry_run:
            summary.add(
                "DRY_RUN: PR was merged from a fork; would ask for a manual backport on the Jira issue."
            )
            return 0
        summary.add(
            "PR was merged from a fork; asking for a manual backport on the Jira issue."
        )
        _request_manual_backport(jira, ci_failure_issues, pr)
        return 0

    # 5. Pick target branches.
    existing_branches = remote_branches()
    supported = lifecycle_fetch()
    if supported:
        targets = select_target_branches(supported, existing_branches)
        source_desc = "Red Hat Product Lifecycle API"
    else:
        github_warning(
            "Product Lifecycle API unavailable; falling back to the "
            f"{FALLBACK_BRANCH_COUNT} newest release branches"
        )
        targets = _newest_release_branches(existing_branches, FALLBACK_BRANCH_COUNT)
        source_desc = f"fallback ({FALLBACK_BRANCH_COUNT} newest release branches)"
    summary.add(f"Backport targets ({source_desc}): {', '.join(targets) or 'none'}")

    # 6. Add the backport labels.
    labels = compute_labels_to_add(
        _pr_label_names(pr), pr["number"], targets, existing_branches
    )
    if config.dry_run:
        summary.add(f"DRY_RUN: would add labels {labels}")
        return 0

    if labels:
        github.add_labels(pr["number"], labels)
        summary.add(f"Added backport labels: {', '.join(labels)}")
    else:
        summary.add("All backport targets already handled; nothing to add.")
    return 0


def _request_manual_backport(
    jira: JiraBackportClient,
    ci_failure_issues: dict[str, JiraIssue],
    pr: dict[str, Any],
) -> None:
    """Comment on the CI-failure issues of a fork PR asking for a manual backport.

    The ``CI_Backport_Manual_Requested`` label makes re-runs a no-op.
    """
    for key, issue in ci_failure_issues.items():
        if FORK_COMMENTED_LABEL in (issue.labels or []):
            continue
        jira.add_comment(
            key,
            FORK_COMMENT.format(url=pr.get("html_url") or f"PR #{pr['number']}"),
        )
        jira.add_label(key, FORK_COMMENTED_LABEL)


def _pr_label_names(pr: dict[str, Any]) -> list[str]:
    """Extract label names from PR data."""
    return [label.get("name") for label in pr.get("labels") or []]


def _newest_release_branches(branches: list[str], count: int) -> list[str]:
    """Return the newest ``release-X.Y`` branches (fallback for a dead API)."""
    release_branches = [b for b in branches if RELEASE_BRANCH_PATTERN.fullmatch(b)]
    return sorted(release_branches, key=_branch_version_key, reverse=True)[:count]


def _branch_version_key(branch: str) -> tuple[int, ...]:
    """Sort key for release branch names."""
    return _version_key(branch.removeprefix("release-"))
