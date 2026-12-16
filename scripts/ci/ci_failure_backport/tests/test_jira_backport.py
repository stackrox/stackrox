"""Tests for the Jira handling of CI-failure backports."""

import json

import pytest

from scripts.ci.backport_audit.jira_client import JiraClient
from scripts.ci.backport_audit.models import JiraIssue
from scripts.ci.ci_failure_backport.config import JiraBackportConfig, parse_created_prs
from scripts.ci.ci_failure_backport.jira_backport import (
    JiraBackportClient,
    fetch_issues,
    run_jira_backport,
    select_fix_version,
    to_adf,
)

REPO = "stackrox/stackrox"

JIRA_MARKER = "CI_Backport_Commented_release-4.11"


def make_issue(key="ROX-40244", fix_versions=None, labels=None):
    return JiraIssue(
        key=key,
        summary="Fix flaky CI test",
        fix_versions=fix_versions or [],
        affected_versions=[],
        assignee=None,
        team=None,
        component=None,
        labels=labels or [],
    )


class FakeJira:
    def __init__(self, issues=None, project_versions=None):
        self.issues = issues or {}
        self.project_versions = project_versions or []
        self.comments = {}
        self.updates = []
        self.label_adds = []

    def get_issue(self, key):
        return self.issues.get(key)

    def get_project_versions(self, project):
        return self.project_versions

    def add_comment(self, key, body):
        self.comments.setdefault(key, []).append(body)

    def add_fix_version(self, key, fix_version):
        self.updates.append((key, fix_version))

    def add_label(self, key, label):
        self.label_adds.append((key, label))


class FakeGitHub:
    def __init__(self, pr=None):
        self.pr = pr
        self.label_calls = []

    def get_pr(self, number):
        return self.pr

    def add_labels(self, number, labels):
        self.label_calls.append((number, list(labels)))


def make_pr(**overrides):
    pr = {
        "number": 24588,
        "title": "ROX-40244: Fix flaky CI test",
        "body": None,
        "merged": True,
        "labels": [{"name": "ci-failure-backport"}],
        "head": {"ref": "fix", "repo": {"full_name": REPO}},
        "html_url": f"https://github.com/{REPO}/pull/24588",
    }
    pr.update(overrides)
    return pr


def make_config(
    tmp_path,
    label="backport release-4.11",
    original_pr=24588,
    created_prs=None,
    **overrides,
):
    config = JiraBackportConfig(
        repo=REPO,
        github_token="token",
        jira_user="user",
        jira_token="jira-token",
        label=label,
        original_pr=original_pr,
        created_prs=created_prs if created_prs is not None else {"release-4.11": 24600},
        summary_path=str(tmp_path / "summary.md"),
    )
    for key, value in overrides.items():
        setattr(config, key, value)
    return config


def versions(*names_and_flags):
    return [
        {"name": name, "released": released, "archived": archived}
        for name, released, archived in names_and_flags
    ]


class TestFetchIssues:
    def test_returns_found_issues(self):
        jira = FakeJira(issues={"ROX-40244": make_issue()})
        issues = fetch_issues(jira, ["ROX-40244", "ROX-99999"])
        assert list(issues) == ["ROX-40244"]

    def test_no_issues_found(self):
        assert fetch_issues(FakeJira(), ["ROX-40244"]) == {}


class TestSelectFixVersion:
    def test_picks_lowest_unreleased_non_archived(self):
        project_versions = versions(
            ("4.11.8", False, False),
            ("4.11.7", True, False),
            ("4.11.6", False, True),
        )
        assert select_fix_version(project_versions, "release-4.11") == "4.11.8"

    def test_prefers_lowest_when_multiple_unreleased(self):
        project_versions = versions(
            ("4.11.9", False, False),
            ("4.11.8", False, False),
        )
        assert select_fix_version(project_versions, "release-4.11") == "4.11.8"

    def test_ignores_other_streams(self):
        project_versions = versions(
            ("5.0.1", False, False),
            ("4.10.5", False, False),
            ("4.11.3", False, False),
        )
        assert select_fix_version(project_versions, "release-4.11") == "4.11.3"

    def test_ignores_non_patch_versions(self):
        project_versions = versions(
            ("4.11", False, False),
            ("ACs CVSS scores", False, False),
            ("4.11.4", False, False),
        )
        assert select_fix_version(project_versions, "release-4.11") == "4.11.4"

    def test_released_version_is_not_a_candidate(self):
        # The next version existing in Jira but already released must not be
        # stamped as a Fix Version; the caller warns instead.
        project_versions = versions(("4.11.9", True, False))
        assert select_fix_version(project_versions, "release-4.11") is None

    def test_no_versions_at_all(self):
        assert select_fix_version([], "release-4.11") is None


class TestParseCreatedPrs:
    def test_parses_json_object(self):
        assert parse_created_prs('{"release-4.11": 24600}') == {"release-4.11": 24600}

    def test_empty_object(self):
        assert parse_created_prs("{}") == {}

    def test_invalid_json_raises(self):
        from scripts.ci.ci_failure_backport.config import ConfigError

        with pytest.raises(ConfigError):
            parse_created_prs("not json")


class TestToAdf:
    """Jira Cloud REST API v3 comment bodies must be Atlassian Document Format."""

    def test_wraps_text_in_document(self):
        assert to_adf("hello") == {
            "type": "doc",
            "version": 1,
            "content": [
                {"type": "paragraph", "content": [{"type": "text", "text": "hello"}]}
            ],
        }


class TestRunJiraBackport:
    def test_exits_when_no_issue_has_ci_failure_label(self, tmp_path):
        # Regular (manual) backports are skipped; only CI failures are handled.
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=[])})
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.updates == []
        assert jira.comments == {}
        assert jira.label_adds == []

    def test_exits_when_pr_has_no_jira_keys(self, tmp_path):
        github = FakeGitHub(pr=make_pr(title="fix(ci): stabilize test"))
        jira = FakeJira()
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comments == {}

    def test_body_keys_are_not_used(self, tmp_path):
        # Only the PR title is scanned for Jira keys.
        github = FakeGitHub(
            pr=make_pr(title="fix(ci): stabilize test", body="Fixes ROX-40245.")
        )
        jira = FakeJira(
            issues={"ROX-40245": make_issue(key="ROX-40245", labels=["CI_Failure"])}
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comments == {}

    def test_conflict_path_comments_on_original_issue(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, created_prs={})  # base branch has no created PR

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.updates == []
        body = jira.comments["ROX-40244"][0]
        assert "conflict" in body.lower()
        assert "https://github.com/stackrox/stackrox/pull/24588" in body
        assert jira.label_adds == [("ROX-40244", JIRA_MARKER)]

    def test_success_path_sets_fix_version_labels_and_comments(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={"ROX-40244": make_issue(labels=["CI_Failure"])},
            project_versions=versions(
                ("4.11.7", True, False), ("4.11.8", False, False)
            ),
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        # Marker label added to the backport PR for filtering.
        assert github.label_calls == [(24600, ["ci-failure-backport"])]
        # Fix Version 4.11.8 (lowest unreleased) added to the original issue.
        assert jira.updates == [("ROX-40244", "4.11.8")]
        body = jira.comments["ROX-40244"][0]
        assert "Backport to release-4.11" in body
        assert "24600" in body
        # The Jira marker label makes re-runs a no-op.
        assert jira.label_adds == [("ROX-40244", JIRA_MARKER)]

    def test_rerun_is_skipped_via_jira_marker_label(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={
                "ROX-40244": make_issue(
                    fix_versions=["4.11.8"], labels=["CI_Failure", JIRA_MARKER]
                )
            },
            project_versions=versions(("4.11.8", False, False)),
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comments == {}
        assert jira.label_adds == []

    def test_released_version_is_never_stamped(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={"ROX-40244": make_issue(labels=["CI_Failure"])},
            project_versions=versions(("4.11.9", True, False)),
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        # The backport PR is still labeled and the comment still posted.
        assert github.label_calls == [(24600, ["ci-failure-backport"])]
        assert len(jira.comments.get("ROX-40244", [])) == 1

    def test_missing_issue_is_skipped(self, tmp_path):
        github = FakeGitHub(pr=make_pr(title="ROX-40244, ROX-40245: Fix flaky test"))
        jira = FakeJira(
            issues={"ROX-40245": make_issue(key="ROX-40245", labels=["CI_Failure"])}
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert list(jira.comments) == ["ROX-40245"]
        assert jira.label_adds == [("ROX-40245", JIRA_MARKER)]

    def test_all_title_keys_get_fix_versions(self, tmp_path):
        # Multi-key titles ("ROX-40244, ROX-40245: ...") are allowed by the
        # PR title check; every key must carry the Fix Version for the
        # backport audit to pass.
        github = FakeGitHub(pr=make_pr(title="ROX-40244, ROX-40245: Fix flaky test"))
        jira = FakeJira(
            issues={
                "ROX-40244": make_issue(labels=["CI_Failure"]),
                "ROX-40245": make_issue(key="ROX-40245", labels=["CI_Failure"]),
            },
            project_versions=versions(("4.11.8", False, False)),
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == [("ROX-40244", "4.11.8"), ("ROX-40245", "4.11.8")]
        assert sorted(jira.comments) == ["ROX-40244", "ROX-40245"]

    def test_dry_run_success_path_writes_nothing(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={"ROX-40244": make_issue(labels=["CI_Failure"])},
            project_versions=versions(("4.11.8", False, False)),
        )
        config = make_config(tmp_path, dry_run=True)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.updates == []
        assert jira.comments == {}
        assert jira.label_adds == []
        summary = (tmp_path / "summary.md").read_text()
        assert "dry_run" in summary.lower()

    def test_dry_run_conflict_path_writes_nothing(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, created_prs={}, dry_run=True)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.comments == {}
        assert jira.label_adds == []
        summary = (tmp_path / "summary.md").read_text()
        assert "dry_run" in summary.lower()


class TestJiraBackportClient:
    def _client(self, opener):
        return JiraBackportClient("user", "token", opener=opener)

    def test_get_project_versions(self):
        opener = FakeOpener(
            responses=[[{"name": "4.11.8", "released": False, "archived": False}]]
        )
        client = self._client(opener)

        versions_list = client.get_project_versions("ROX")

        assert versions_list == [
            {"name": "4.11.8", "released": False, "archived": False}
        ]
        assert "rest/api/3/project/ROX/versions" in opener.last_request.full_url

    def test_add_fix_version_uses_update_verb(self):
        # The `update` verb appends server-side, avoiding a lost-update race
        # when several backport runs touch the same issue concurrently.
        opener = FakeOpener(responses=[{}])
        client = self._client(opener)

        client.add_fix_version("ROX-40244", "4.11.8")

        request = opener.last_request
        assert request.get_method() == "PUT"
        assert "rest/api/3/issue/ROX-40244" in request.full_url
        body = json.loads(request.data.decode())
        assert body == {"update": {"fixVersions": [{"add": {"name": "4.11.8"}}]}}

    def test_add_label_uses_update_verb(self):
        opener = FakeOpener(responses=[{}])
        client = self._client(opener)

        client.add_label("ROX-40244", "CI_Backport_Commented_release-4.11")

        request = opener.last_request
        assert request.get_method() == "PUT"
        assert "rest/api/3/issue/ROX-40244" in request.full_url
        body = json.loads(request.data.decode())
        assert body == {
            "update": {"labels": [{"add": "CI_Backport_Commented_release-4.11"}]}
        }

    def test_add_comment_posts_adf_body(self):
        opener = FakeOpener(responses=[{}])
        client = self._client(opener)

        client.add_comment("ROX-40244", "hello")

        request = opener.last_request
        assert request.get_method() == "POST"
        assert "rest/api/3/issue/ROX-40244/comment" in request.full_url
        body = json.loads(request.data.decode())
        assert body == {"body": to_adf("hello")}


class FakeOpener:
    def __init__(self, responses=None, error=None):
        self.requests = []
        self._responses = responses or []
        self._error = error

    def __call__(self, req, timeout=None):
        self.requests.append(req)
        if self._error:
            raise self._error
        return _FakeResponse(self._responses.pop(0))

    @property
    def last_request(self):
        return self.requests[-1]


class _FakeResponse:
    def __init__(self, data):
        self._data = data

    def read(self):
        return json.dumps(self._data).encode()

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False


class TestSharedJiraClientLabels:
    """The labeler relies on backport_audit.JiraClient returning issue labels."""

    def test_get_issue_requests_and_parses_labels(self, monkeypatch):
        issue_json = {
            "key": "ROX-12345",
            "fields": {
                "summary": "Fix flaky test",
                "fixVersions": [{"name": "4.11.7"}],
                "versions": [],
                "assignee": None,
                "components": [],
                "customfield_10001": None,
                "priority": None,
                "duedate": None,
                "customfield_10840": None,
                "status": {"name": "In Progress"},
                "labels": ["CI_Failure"],
            },
        }
        captured = {}

        def fake_urlopen(req, timeout=None):
            captured["url"] = req.full_url
            return _FakeResponse(issue_json)

        monkeypatch.setattr(
            "scripts.ci.backport_audit.jira_client.urlopen", fake_urlopen
        )
        client = JiraClient("user", "token")

        issue = client.get_issue("ROX-12345")

        assert "labels" in captured["url"]
        assert issue.labels == ["CI_Failure"]

    def test_jira_issue_model_has_labels_default(self):
        issue = make_issue()
        assert issue.labels == []
