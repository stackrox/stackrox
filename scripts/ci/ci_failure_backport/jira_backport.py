"""Jira handling for CI-failure backports.

Runs as a step in ``backport-pr.yaml`` after tibdex/backport. No new Jira
issues are created: the branch's Fix Version is added to the ORIGINAL ROX
issue referenced in the PR title, so the backport audit
(``audit-backport-prs.yml``) passes as-is. The backport PR title keeps the
original ROX key.

Only PRs whose title issue carries the ``CI_Failure`` label are handled;
regular (manual) backports are skipped. On cherry-pick conflicts,
tibdex/backport comments the manual steps on the GitHub PR; this module
mirrors that on the original Jira issue.

Idempotency is comment-based: every comment starts with the stable marker
``[ci-failure-backport] <branch>``. A branch whose marker comment already
exists on an issue is considered handled and is skipped entirely (including
its Fix Version, so a deliberately removed version is not re-added).
Deleting the marker comment re-triggers the handling.
"""

import json
import os
import re
from collections.abc import Callable
from typing import Any
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from scripts.ci.backport_audit.jira_client import JiraClient
from scripts.ci.backport_audit.models import JiraError, JiraIssue
from scripts.ci.backport_audit.utils import extract_jira_keys, github_warning
from scripts.ci.ci_failure_backport import CI_FAILURE_LABEL, MARKER_LABEL
from scripts.ci.ci_failure_backport.config import (
    BACKPORT_LABEL_PATTERN,
    ConfigError,
    JiraBackportConfig,
)
from scripts.ci.ci_failure_backport.github_api import GitHubRestClient
from scripts.ci.ci_failure_backport.summary import Summary

JIRA_PROJECT_ENV = "JIRA_PROJECT"
DEFAULT_JIRA_PROJECT = "ROX"
COMMENT_MARKER_PREFIX = "[ci-failure-backport]"
# Marker for the manual-backport request posted on fork-merged fixes
# (see scripts.ci.ci_failure_backport.labeler).
FORK_MARKER = f"{COMMENT_MARKER_PREFIX} manual-request"

COMMENT_PAGE_SIZE = 100


def comment_marker(base: str) -> str:
    """Stable machine-readable marker for the backport to ``base``.

    The marker is the idempotency API: comments are matched by this exact
    string, so the human-readable text below it can change freely. Never
    change this format.
    """
    return f"{COMMENT_MARKER_PREFIX} {base}"


class JiraBackportClient(JiraClient):
    """JiraClient with the additional read/write operations the backporter needs."""

    def __init__(
        self,
        user: str,
        token: str,
        base_url: str = "redhat.atlassian.net",
        opener: Callable[..., Any] = urlopen,
    ) -> None:
        super().__init__(user, token, base_url)
        self._opener = opener

    def get_project_versions(self, project: str) -> list[dict[str, Any]]:
        """List the versions of a Jira project.

        Returns an empty list on errors so the caller can fall back.
        """
        try:
            data = self._request("GET", f"project/{project}/versions")
        except JiraError as e:
            github_warning(f"Failed to list Jira versions of {project}: {e}")
            return []
        return data if isinstance(data, list) else []

    def add_fix_version(self, issue_key: str, fix_version: str) -> None:
        """Append a Fix Version to an issue.

        Uses the ``update`` verb so the add happens server-side: concurrent
        backport runs appending different versions to the same issue cannot
        lose each other's updates.
        """
        body = {"update": {"fixVersions": [{"add": {"name": fix_version}}]}}
        self._request("PUT", f"issue/{issue_key}", body=body)

    def add_comment(self, issue_key: str, body: str) -> None:
        """Add a comment to an issue (plain text is wrapped into ADF)."""
        self._request("POST", f"issue/{issue_key}/comment", body={"body": to_adf(body)})

    def get_comments(self, issue_key: str) -> list[dict[str, Any]]:
        """List ALL comments of an issue (paginated; empty list on errors)."""
        comments: list[dict[str, Any]] = []
        start_at = 0
        try:
            while True:
                data = self._request(
                    "GET",
                    f"issue/{issue_key}/comment?startAt={start_at}&maxResults={COMMENT_PAGE_SIZE}",
                )
                if not isinstance(data, dict):
                    break
                page = data.get("comments") or []
                if not page:
                    break
                comments.extend(page)
                start_at += int(data.get("maxResults") or COMMENT_PAGE_SIZE)
                if start_at >= int(data.get("total") or 0):
                    break
        except JiraError as e:
            github_warning(f"Failed to fetch comments of {issue_key}: {e}")
            return []
        return comments

    def _request(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
    ) -> Any:
        url = f"https://{self.base_url}/rest/api/3/{path}"
        data = json.dumps(body).encode() if body is not None else None
        req = Request(url, data=data, method=method)
        req.add_header("Authorization", self._auth_header)
        req.add_header("Content-Type", "application/json")
        try:
            with self._opener(req, timeout=30) as response:
                return json.loads(response.read())
        except HTTPError as e:
            msg = (
                f"Jira API request failed: {method} {path}: HTTP {e.code} - {e.reason}"
            )
            raise JiraError(msg) from e
        except Exception as e:  # surface every failure as JiraError
            msg = f"Jira API request failed: {method} {path}: {e}"
            raise JiraError(msg) from e


def to_adf(text: str) -> dict[str, Any]:
    """Wrap a plain-text string in a minimal Atlassian Document Format doc.

    Jira Cloud REST API v3 only accepts ADF bodies; API v2 accepted plain
    strings. Each line becomes its own paragraph so the text survives the
    round trip through Jira unchanged.
    """
    paragraphs = [
        {"type": "paragraph", "content": [{"type": "text", "text": line}]}
        for line in text.split("\n")
    ]
    return {"type": "doc", "version": 1, "content": paragraphs}


def adf_to_text(body: Any) -> str:
    """Extract the plain text of an ADF document.

    Plain strings are passed through (comments created via API v2 come back
    as strings); anything unparsable degrades to an empty string.
    """
    if body is None:
        return ""
    if isinstance(body, str):
        return body
    paragraphs = []
    for node in body.get("content") or []:
        if not isinstance(node, dict):
            continue
        texts = [
            child.get("text", "")
            for child in node.get("content") or []
            if isinstance(child, dict) and child.get("type") == "text"
        ]
        paragraphs.append("".join(texts))
    return "\n".join(paragraphs)


def has_marker(jira: JiraBackportClient, issue_key: str, marker: str) -> bool:
    """Check whether an issue has a comment containing the exact marker."""
    for comment in jira.get_comments(issue_key):
        if marker in adf_to_text(comment.get("body")):
            return True
    return False


def fetch_issues(jira: JiraBackportClient, keys: list[str]) -> dict[str, JiraIssue]:
    """Fetch the given Jira issues; missing ones are silently skipped."""
    issues: dict[str, JiraIssue] = {}
    for key in keys:
        issue = jira.get_issue(key)
        if issue is not None:
            issues[key] = issue
    return issues


def select_fix_version(
    project_versions: list[dict[str, Any]], branch: str
) -> str | None:
    """Pick the Fix Version for a backport to ``branch``.

    The lowest unreleased, non-archived ``X.Y.z`` version of the branch's
    stream (the highest existing version may already be released).
    Already-released versions are never stamped; when Jira has no fitting
    version, None is returned and the caller warns.

    Args:
        project_versions: Jira project versions (``name``, ``released``, ``archived``)
        branch: Release branch name (e.g. release-4.11)

    Returns:
        Fix Version name, or None

    """
    match = re.fullmatch(r"release-(\d+)\.(\d+)", branch)
    if not match:
        return None
    stream = f"{match.group(1)}.{match.group(2)}"
    pattern = re.compile(rf"^{re.escape(stream)}\.\d+$")

    candidates = []
    for version in project_versions or []:
        if not isinstance(version, dict):
            continue
        name = version.get("name")
        if not name or not pattern.match(name):
            continue
        if version.get("released") or version.get("archived"):
            continue
        candidates.append(name)

    if candidates:
        return min(
            candidates, key=lambda name: tuple(int(part) for part in name.split("."))
        )
    return None


def run_jira_backport(
    config: JiraBackportConfig,
    github: GitHubRestClient | None = None,
    jira: JiraBackportClient | None = None,
) -> int:
    """Handle the Jira side of one CI-failure backport run.

    Args:
        config: JiraBackportConfig
        github: GitHub client (injectable for tests)
        jira: Jira client (injectable for tests)

    Returns:
        Process exit code
    """
    github = github or GitHubRestClient(config.github_token, config.repo)
    jira = jira or JiraBackportClient(config.jira_user, config.jira_token)
    summary = Summary(config.summary_path)
    project = os.environ.get(JIRA_PROJECT_ENV, DEFAULT_JIRA_PROJECT)

    match = re.fullmatch(BACKPORT_LABEL_PATTERN, config.label)
    if not match:
        msg = f"LABEL does not match a backport label: {config.label!r}"
        raise ConfigError(msg)
    base = match.group(1)
    marker = comment_marker(base)

    pr = github.get_pr(config.original_pr)
    if pr is None:
        summary.add(f"Original PR #{config.original_pr} not found; nothing to do.")
        return 0

    # The PR title carries the Jira keys; the backport PR keeps the original
    # title, so these are the keys the backport audit will see.
    keys = extract_jira_keys(pr.get("title") or "")
    if not keys:
        github_warning(
            f"No ROX Jira keys in the title of PR #{config.original_pr}; cannot update Jira"
        )
        summary.add("No ROX Jira keys in the PR title; nothing to do.")
        return 0

    issues = fetch_issues(jira, keys)
    if not any(CI_FAILURE_LABEL in (issue.labels or []) for issue in issues.values()):
        # A regular (manual) backport, not a CI-failure one.
        summary.add(f"None of {', '.join(keys)} is a CI failure; nothing to do.")
        return 0

    backport_number = config.created_prs.get(base)

    if backport_number is None:
        # Conflict: tibdex/backport posted the manual cherry-pick steps on the
        # GitHub PR; mirror that on the original Jira issues.
        if config.dry_run:
            summary.add(
                f"DRY_RUN: would comment on {', '.join(issues)} about the {base} "
                f"cherry-pick conflict (marker {marker!r})."
            )
            return 0
        for key in issues:
            if has_marker(jira, key, marker):
                summary.add(f"{key} already handled for {base}; skipping.")
                continue
            jira.add_comment(
                key,
                f"{marker}\nAutomated cherry-pick to {base} failed due to conflicts. "
                f"See {pr.get('html_url')} for the manual steps.",
            )
        summary.add(
            f"Cherry-pick to {base} conflicted; commented on {', '.join(issues)}."
        )
        return 0

    fix_version = select_fix_version(jira.get_project_versions(project), base)
    if fix_version is None:
        github_warning(
            f"No unreleased Fix Version could be determined for {base}; fixVersions not updated"
        )

    if config.dry_run:
        summary.add(
            f"DRY_RUN: would label backport PR #{backport_number} {MARKER_LABEL!r}, "
            f"set Fix Version {fix_version or 'none'} and comment on {', '.join(issues)} "
            f"(marker {marker!r})."
        )
        return 0

    backport_url = f"https://github.com/{config.repo}/pull/{backport_number}"
    github.add_labels(backport_number, [MARKER_LABEL])

    for key in issues:
        if has_marker(jira, key, marker):
            summary.add(f"{key} already handled for {base}; skipping.")
            continue
        issue = issues[key]
        if fix_version and fix_version not in issue.fix_versions:
            jira.add_fix_version(key, fix_version)
        jira.add_comment(key, f"{marker}\nBackport to {base}: {backport_url}.")

    summary.add(
        f"Backport PR {backport_url} (Fix Version: {fix_version or 'not set'}) "
        f"tracked on {', '.join(issues)}."
    )
    return 0
