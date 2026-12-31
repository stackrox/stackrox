"""Tests for the Jira handling of CI-failure backports."""

import json

import pytest

from scripts.ci.backport_audit.jira_client import JiraClient
from scripts.ci.backport_audit.models import JiraIssue
from scripts.ci.ci_failure_backport.config import JiraBackportConfig, parse_created_prs
from scripts.ci.ci_failure_backport.jira_backport import (
    JiraBackportClient,
    adf_to_text,
    comment_marker,
    fetch_issues,
    has_marker,
    run_jira_backport,
    select_fix_version,
    to_adf,
)

REPO = "stackrox/stackrox"

MARKER_411 = "[ci-failure-backport] release-4.11"
MARKER_410 = "[ci-failure-backport] release-4.10"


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
    def __init__(self, issues=None, project_versions=None, existing_comments=None):
        self.issues = issues or {}
        self.project_versions = project_versions or []
        self.comments = {k: list(v) for k, v in (existing_comments or {}).items()}
        self.comment_log = []
        self.updates = []

    def get_issue(self, key):
        return self.issues.get(key)

    def get_project_versions(self, project):
        return self.project_versions

    def get_comments(self, key):
        return [{"body": c} for c in self.comments.get(key, [])]

    def add_comment(self, key, body):
        self.comments.setdefault(key, []).append(body)
        self.comment_log.append((key, body))

    def add_fix_version(self, key, fix_version):
        self.updates.append((key, fix_version))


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


class TestCommentMarker:
    def test_marker_includes_branch(self):
        assert comment_marker("release-4.11") == MARKER_411

    def test_markers_of_different_branches_differ(self):
        assert comment_marker("release-4.11") != comment_marker("release-4.10")


class TestHasMarker:
    def test_finds_marker_in_plain_string_comment(self):
        jira = FakeJira(
            existing_comments={
                "ROX-40244": [f"{MARKER_411}\nBackport to release-4.11: url."]
            }
        )
        assert has_marker(jira, "ROX-40244", MARKER_411) is True

    def test_finds_marker_in_adf_comment(self):
        # Jira REST v3 returns comment bodies as ADF documents.
        jira = FakeJira(
            existing_comments={
                "ROX-40244": [to_adf(f"{MARKER_411}\nBackport to release-4.11: url.")]
            }
        )
        assert has_marker(jira, "ROX-40244", MARKER_411) is True

    def test_other_branch_marker_does_not_match(self):
        jira = FakeJira(existing_comments={"ROX-40244": [MARKER_411]})
        assert has_marker(jira, "ROX-40244", MARKER_410) is False

    def test_no_comments(self):
        assert has_marker(FakeJira(), "ROX-40244", MARKER_411) is False


class TestToAdf:
    """Jira Cloud REST API v3 comment bodies must be Atlassian Document Format."""

    def test_single_line(self):
        assert to_adf("hello") == {
            "type": "doc",
            "version": 1,
            "content": [
                {"type": "paragraph", "content": [{"type": "text", "text": "hello"}]}
            ],
        }

    def test_multi_line_becomes_paragraphs(self):
        doc = to_adf("first\nsecond")
        assert doc["content"] == [
            {"type": "paragraph", "content": [{"type": "text", "text": "first"}]},
            {"type": "paragraph", "content": [{"type": "text", "text": "second"}]},
        ]


class TestAdfToText:
    def test_round_trips_to_adf(self):
        assert adf_to_text(to_adf(f"{MARKER_411}\nBackport to release-4.11: url.")) == (
            f"{MARKER_411}\nBackport to release-4.11: url."
        )

    def test_joins_paragraphs(self):
        doc = {
            "type": "doc",
            "version": 1,
            "content": [
                {"type": "paragraph", "content": [{"type": "text", "text": "a"}]},
                {"type": "paragraph", "content": [{"type": "text", "text": "b"}]},
            ],
        }
        assert adf_to_text(doc) == "a\nb"

    def test_passes_plain_strings_through(self):
        # Legacy comments created via API v2 come back as plain strings.
        assert adf_to_text("hello") == "hello"

    def test_handles_empty_bodies(self):
        assert adf_to_text(None) == ""
        assert adf_to_text({}) == ""
        assert adf_to_text({"content": []}) == ""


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
        assert jira.comment_log == []

    def test_exits_when_pr_has_no_jira_keys(self, tmp_path):
        github = FakeGitHub(pr=make_pr(title="fix(ci): stabilize test"))
        jira = FakeJira()
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comment_log == []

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
        assert jira.comment_log == []

    def test_conflict_path_comments_on_original_issue(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, created_prs={})  # base branch has no created PR

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.updates == []
        key, body = jira.comment_log[0]
        assert key == "ROX-40244"
        assert body.startswith(MARKER_411)
        assert "conflict" in body.lower()
        assert "https://github.com/stackrox/stackrox/pull/24588" in body

    def test_conflict_comment_not_repeated_on_rerun(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={"ROX-40244": make_issue(labels=["CI_Failure"])},
            existing_comments={"ROX-40244": [MARKER_411]},
        )
        config = make_config(tmp_path, created_prs={})

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.comment_log == []

    def test_success_path_sets_fix_version_and_comments(self, tmp_path):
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
        key, body = jira.comment_log[0]
        assert key == "ROX-40244"
        assert body.startswith(MARKER_411)
        assert "Backport to release-4.11" in body
        assert "24600" in body

    def test_rerun_is_skipped_via_comment_marker(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={
                "ROX-40244": make_issue(fix_versions=["4.11.8"], labels=["CI_Failure"])
            },
            project_versions=versions(("4.11.8", False, False)),
            existing_comments={
                "ROX-40244": [
                    f"{MARKER_411}\nBackport to release-4.11: https://github.com/stackrox/stackrox/pull/24600."
                ]
            },
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comment_log == []

    def test_removed_fix_version_is_not_re_added_when_marker_exists(self, tmp_path):
        # A human deliberately removed the fix version; the marker comment
        # says the branch was handled, so the run must not fight the human.
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={"ROX-40244": make_issue(labels=["CI_Failure"])},
            project_versions=versions(("4.11.8", False, False)),
            existing_comments={"ROX-40244": [MARKER_411]},
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert jira.comment_log == []

    def test_other_branch_run_still_gets_its_fix_version(self, tmp_path):
        # release-4.11 was already handled (marker + fix version); this run
        # is for release-4.10 and must not be suppressed by it.
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(
            issues={
                "ROX-40244": make_issue(fix_versions=["4.11.8"], labels=["CI_Failure"])
            },
            project_versions=versions(
                ("4.10.5", False, False), ("4.11.8", False, False)
            ),
            existing_comments={"ROX-40244": [MARKER_411]},
        )
        config = make_config(
            tmp_path,
            label="backport release-4.10",
            created_prs={"release-4.10": 24601},
        )

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == [("ROX-40244", "4.10.5")]
        key, body = jira.comment_log[0]
        assert key == "ROX-40244"
        assert body.startswith(MARKER_410)
        assert "24601" in body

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
        assert len(jira.comment_log) == 1

    def test_missing_issue_is_skipped(self, tmp_path):
        github = FakeGitHub(pr=make_pr(title="ROX-40244, ROX-40245: Fix flaky test"))
        jira = FakeJira(
            issues={"ROX-40245": make_issue(key="ROX-40245", labels=["CI_Failure"])}
        )
        config = make_config(tmp_path)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.updates == []
        assert [key for key, _ in jira.comment_log] == ["ROX-40245"]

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
        assert [key for key, _ in jira.comment_log] == ["ROX-40244", "ROX-40245"]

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
        assert jira.comment_log == []
        summary = (tmp_path / "summary.md").read_text()
        assert "dry_run" in summary.lower()

    def test_dry_run_conflict_path_writes_nothing(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, created_prs={}, dry_run=True)

        exit_code = run_jira_backport(config, github=github, jira=jira)

        assert exit_code == 0
        assert jira.comment_log == []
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

    def test_add_comment_posts_adf_body(self):
        opener = FakeOpener(responses=[{}])
        client = self._client(opener)

        client.add_comment("ROX-40244", f"{MARKER_411}\nBackport to release-4.11: url.")

        request = opener.last_request
        assert request.get_method() == "POST"
        assert "rest/api/3/issue/ROX-40244/comment" in request.full_url
        body = json.loads(request.data.decode())
        assert body == {"body": to_adf(f"{MARKER_411}\nBackport to release-4.11: url.")}

    def test_get_comments_single_page(self):
        opener = FakeOpener(
            responses=[
                {
                    "comments": [{"body": "hi"}],
                    "startAt": 0,
                    "maxResults": 100,
                    "total": 1,
                }
            ]
        )
        client = self._client(opener)

        comments = client.get_comments("ROX-40244")

        assert comments == [{"body": "hi"}]
        assert len(opener.requests) == 1

    def test_get_comments_paginates(self):
        page1 = {"comments": [{"body": "a"}], "startAt": 0, "maxResults": 1, "total": 2}
        page2 = {"comments": [{"body": "b"}], "startAt": 1, "maxResults": 1, "total": 2}
        opener = FakeOpener(responses=[page1, page2])
        client = self._client(opener)

        comments = client.get_comments("ROX-40244")

        assert comments == [{"body": "a"}, {"body": "b"}]
        assert len(opener.requests) == 2
        assert "startAt=1" in opener.requests[1].full_url

    def test_get_comments_returns_empty_on_error(self):
        opener = FakeOpener(error=Exception("boom"))
        client = self._client(opener)

        assert client.get_comments("ROX-40244") == []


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
