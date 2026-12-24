"""Tests for the GitHub REST client used by the CI-failure backporter."""

import json
from urllib.error import HTTPError

import pytest

from scripts.ci.ci_failure_backport.github_api import GitHubRestClient

REPO = "stackrox/stackrox"


class FakeOpener:
    """Records requests and returns canned responses."""

    def __init__(self, responses=None, error=None):
        self.requests = []
        self._responses = responses or []
        self._error = error

    def __call__(self, req, timeout=None):
        self.requests.append(req)
        if self._error:
            raise self._error
        response = self._responses.pop(0)
        if isinstance(response, Exception):
            raise response
        return FakeResponse(response)

    @property
    def last_request(self):
        return self.requests[-1]


class FakeResponse:
    def __init__(self, data, status=200):
        self._data = data
        self.status = status

    def read(self):
        return json.dumps(self._data).encode()

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False


def make_pr(number=24588, merge_commit_sha="abc123", merged=True):
    # Shape returned by GET /repos/{repo}/pulls/{n} (has both `merged` and
    # `merged_at`).
    return {
        "number": number,
        "title": "ROX-40244: Fix flaky CI test",
        "body": None,
        "merged": merged,
        "merged_at": "2026-12-01T00:00:00Z" if merged else None,
        "merge_commit_sha": merge_commit_sha,
        "labels": [{"name": "approved"}],
        "head": {
            "ref": "fix-flaky-test",
            "repo": {"full_name": REPO},
        },
        "html_url": f"https://github.com/{REPO}/pull/{number}",
    }


def make_commit_pr(
    number=24588, merge_commit_sha="abc123", merged_at="2026-12-01T00:00:00Z"
):
    # Shape returned by GET /repos/{repo}/commits/{sha}/pulls: a
    # "Pull Request Simple" object WITHOUT a `merged` key.
    return {
        "number": number,
        "title": "ROX-40244: Fix flaky CI test",
        "body": None,
        "state": "closed",
        "merged_at": merged_at,
        "merge_commit_sha": merge_commit_sha,
        "labels": [{"name": "approved"}],
        "head": {
            "ref": "fix-flaky-test",
            "repo": {"full_name": REPO},
        },
        "html_url": f"https://github.com/{REPO}/pull/{number}",
    }


class TestFindPrForCommit:
    def test_returns_pr_matching_merge_commit(self):
        matching = make_commit_pr(merge_commit_sha="abc123")
        other = make_commit_pr(number=24589, merge_commit_sha="def456", merged_at=None)
        opener = FakeOpener(responses=[[other, matching]])
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.find_pr_for_commit("abc123") == matching
        assert opener.last_request.full_url.endswith(
            f"/repos/{REPO}/commits/abc123/pulls"
        )

    def test_ignores_prs_without_merge_timestamp(self):
        pr = make_commit_pr(merge_commit_sha="abc123", merged_at=None)
        opener = FakeOpener(responses=[[pr]])
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.find_pr_for_commit("abc123") is None

    def test_returns_none_when_no_prs(self):
        opener = FakeOpener(responses=[[]])
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.find_pr_for_commit("abc123") is None

    def test_returns_none_on_404(self):
        error = HTTPError("url", 404, "Not Found", {}, None)
        opener = FakeOpener(error=error)
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.find_pr_for_commit("missing") is None


class TestGetPr:
    def test_returns_pr_data(self):
        pr = make_pr()
        opener = FakeOpener(responses=[pr])
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.get_pr(24588) == pr
        assert opener.last_request.full_url.endswith(f"/repos/{REPO}/pulls/24588")

    def test_sends_bearer_token(self):
        opener = FakeOpener(responses=[make_pr()])
        client = GitHubRestClient(token="secret-token", repo=REPO, opener=opener)

        client.get_pr(24588)

        assert opener.last_request.headers["Authorization"] == "Bearer secret-token"

    def test_returns_none_on_404(self):
        error = HTTPError("url", 404, "Not Found", {}, None)
        opener = FakeOpener(error=error)
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        assert client.get_pr(999999) is None

    def test_raises_on_server_error(self):
        error = HTTPError("url", 500, "Server Error", {}, None)
        opener = FakeOpener(error=error)
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        from scripts.ci.backport_audit.models import GitHubError

        with pytest.raises(GitHubError):
            client.get_pr(24588)


class TestAddLabels:
    def test_posts_labels(self):
        opener = FakeOpener(responses=[{"labels": [{"name": "ci-failure-backport"}]}])
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        client.add_labels(24588, ["ci-failure-backport"])

        request = opener.last_request
        assert request.get_method() == "POST"
        assert request.full_url.endswith(f"/repos/{REPO}/issues/24588/labels")
        body = json.loads(request.data.decode())
        assert body == {"labels": ["ci-failure-backport"]}

    def test_raises_on_error(self):
        error = HTTPError("url", 403, "Forbidden", {}, None)
        opener = FakeOpener(error=error)
        client = GitHubRestClient(token="t", repo=REPO, opener=opener)

        from scripts.ci.backport_audit.models import GitHubError

        with pytest.raises(GitHubError):
            client.add_labels(24588, ["ci-failure-backport"])
