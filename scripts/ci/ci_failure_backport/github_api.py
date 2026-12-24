"""GitHub REST API client using urllib.

Only what the CI-failure backporter needs: finding the PR for a merge
commit, reading PR details, and adding labels. Labels MUST be added with
the RHACS bot token (``GH_TOKEN``), because events caused by the default
``GITHUB_TOKEN`` do not trigger other workflows - the backport workflow
would never run.
"""

import json
from collections.abc import Callable
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

from scripts.ci.backport_audit.models import GitHubError

HTTP_NOT_FOUND = 404


class GitHubRestClient:
    """Minimal GitHub REST client."""

    def __init__(
        self, token: str, repo: str, opener: Callable[..., Any] = urlopen
    ) -> None:
        self.token = token
        self.repo = repo
        self._opener = opener

    def find_pr_for_commit(self, sha: str) -> dict[str, Any] | None:
        """Find the merged PR whose merge commit is the given SHA.

        Args:
            sha: Commit SHA pushed to the default branch

        Returns:
            PR data, or None for direct pushes (or a SHA with no merged PR)

        """
        prs = self._request("GET", f"commits/{sha}/pulls", accept_not_found=True)
        if not prs or not isinstance(prs, list):
            return None
        for pr in prs:
            # The commit→PRs endpoint returns "Pull Request Simple" objects
            # without a `merged` key; both endpoint shapes are accepted.
            if (pr.get("merged") or pr.get("merged_at")) and pr.get(
                "merge_commit_sha"
            ) == sha:
                return pr
        return None

    def get_pr(self, number: int) -> dict[str, Any] | None:
        """Fetch PR details, or None if the PR does not exist."""
        return self._request("GET", f"pulls/{number}", accept_not_found=True)

    def add_labels(self, number: int, labels: list[str]) -> None:
        """Add labels to a PR (creates missing labels; idempotent)."""
        self._request("POST", f"issues/{number}/labels", body={"labels": labels})

    def _request(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
        accept_not_found: bool = False,
    ) -> Any | None:
        url = f"https://api.github.com/repos/{self.repo}/{path}"
        data = json.dumps(body).encode() if body is not None else None
        req = Request(url, data=data, method=method)
        req.add_header("Authorization", f"Bearer {self.token}")
        req.add_header("Accept", "application/vnd.github+json")
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with self._opener(req, timeout=30) as response:
                return json.loads(response.read())
        except HTTPError as e:
            if e.code == HTTP_NOT_FOUND and accept_not_found:
                return None
            msg = f"GitHub API request failed: {method} {path}: HTTP {e.code} - {e.reason}"
            raise GitHubError(msg) from e
        except (URLError, json.JSONDecodeError, OSError) as e:
            msg = f"GitHub API request failed: {method} {path}: {e}"
            raise GitHubError(msg) from e
