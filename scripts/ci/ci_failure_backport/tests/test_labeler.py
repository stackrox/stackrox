"""Tests for the CI-failure backport labeler logic."""

from types import SimpleNamespace

from scripts.ci.ci_failure_backport.config import LabelerConfig
from scripts.ci.ci_failure_backport.labeler import (
    compute_labels_to_add,
    is_fork_pr,
    run_labeler,
    select_target_branches,
)

REPO = "stackrox/stackrox"


def make_pr(**overrides):
    pr = {
        "number": 24588,
        "title": "ROX-40244: Fix flaky CI test",
        "body": None,
        "merged": True,
        "merge_commit_sha": "abc123",
        "labels": [{"name": "approved"}],
        "head": {
            "ref": "fix-flaky-test",
            "repo": {"full_name": REPO},
        },
        "html_url": f"https://github.com/{REPO}/pull/24588",
    }
    pr.update(overrides)
    return pr


def make_issue(labels):
    return SimpleNamespace(key="ROX-40244", summary="s", labels=list(labels))


class FakeGitHub:
    def __init__(self, pr=None):
        self.pr = pr
        self.label_calls = []

    def find_pr_for_commit(self, sha):
        return self.pr

    def get_pr(self, number):
        return self.pr

    def add_labels(self, number, labels):
        self.label_calls.append((number, list(labels)))


class FakeJira:
    def __init__(self, issues=None):
        self.issues = issues or {}
        self.comments = []
        self.label_adds = []

    def get_issue(self, key):
        return self.issues.get(key)

    def add_comment(self, key, body):
        self.comments.append((key, body))

    def add_label(self, key, label):
        self.label_adds.append((key, label))


def make_config(tmp_path, **overrides):
    config = LabelerConfig(
        repo=REPO,
        github_token="token",
        jira_user="user",
        jira_token="jira-token",
        sha="abc123",
        pr_number=None,
        dry_run=False,
        summary_path=str(tmp_path / "summary.md"),
    )
    for key, value in overrides.items():
        setattr(config, key, value)
    return config


ALL_BRANCHES = ["master", "release-5.0", "release-4.11", "release-4.10", "release-4.9"]


class TestSelectTargetBranches:
    def test_intersects_supported_with_existing(self):
        branches = select_target_branches(
            supported_versions=["5.0", "4.11", "4.10"],
            existing_branches=ALL_BRANCHES,
        )
        assert branches == ["release-5.0", "release-4.11", "release-4.10"]

    def test_supported_branch_missing_from_repo_is_dropped(self):
        branches = select_target_branches(
            supported_versions=["5.0", "4.11", "4.10", "3.74"],
            existing_branches=["master", "release-5.0", "release-4.11", "release-4.10"],
        )
        assert branches == ["release-5.0", "release-4.11", "release-4.10"]

    def test_includes_pre_ga_branch_newer_than_newest_supported(self):
        branches = select_target_branches(
            supported_versions=["5.0", "4.11", "4.10"],
            existing_branches=["master", "release-5.1", "release-5.0", "release-4.11"],
        )
        assert branches == ["release-5.1", "release-5.0", "release-4.11"]

    def test_empty_supported_versions(self):
        assert select_target_branches([], ALL_BRANCHES) == []

    def test_empty_existing_branches(self):
        assert select_target_branches(["5.0"], []) == []


class TestComputeLabelsToAdd:
    def test_returns_label_per_target_branch(self):
        labels = compute_labels_to_add(
            pr_labels=[],
            pr_number=24588,
            target_branches=["release-5.0", "release-4.11"],
            existing_branches=[],
        )
        assert labels == ["backport release-5.0", "backport release-4.11"]

    def test_skips_branch_with_existing_backport_label(self):
        labels = compute_labels_to_add(
            pr_labels=["backport release-4.11"],
            pr_number=24588,
            target_branches=["release-5.0", "release-4.11"],
            existing_branches=[],
        )
        assert labels == ["backport release-5.0"]

    def test_skips_branch_with_existing_backport_pr_branch(self):
        labels = compute_labels_to_add(
            pr_labels=[],
            pr_number=24588,
            target_branches=["release-5.0", "release-4.11"],
            existing_branches=["backport-24588-to-release-4.11"],
        )
        assert labels == ["backport release-5.0"]

    def test_no_targets(self):
        assert compute_labels_to_add([], 24588, [], []) == []


class TestIsForkPr:
    def test_same_repo_is_not_fork(self):
        assert not is_fork_pr(make_pr(), REPO)

    def test_other_repo_is_fork(self):
        pr = make_pr(head={"ref": "b", "repo": {"full_name": "someone/fork"}})
        assert is_fork_pr(pr, REPO)

    def test_missing_head_repo_is_fork(self):
        pr = make_pr(head={"ref": "b", "repo": None})
        assert is_fork_pr(pr, REPO)


class TestRunLabeler:
    def test_no_pr_for_commit_exits_cleanly(self, tmp_path):
        github = FakeGitHub(pr=None)
        jira = FakeJira()
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []
        assert (tmp_path / "summary.md").exists()

    def test_unmerged_pr_exits_cleanly(self, tmp_path):
        github = FakeGitHub(pr=make_pr(merged=False))
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=FakeJira(),
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []

    def test_commit_endpoint_pr_shape_is_accepted(self, tmp_path):
        # PRs from GET /commits/{sha}/pulls have no `merged` key, only `merged_at`.
        pr = make_pr()
        del pr["merged"]
        pr["merged_at"] = "2026-12-01T00:00:00Z"
        github = FakeGitHub(pr=pr)
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == [(24588, ["backport release-5.0"])]

    def test_no_jira_keys_exits_cleanly(self, tmp_path):
        github = FakeGitHub(pr=make_pr(title="fix(ci): stabilize flaky test"))
        jira = FakeJira()
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.comments == []
        assert jira.label_adds == []

    def test_body_keys_are_not_used(self, tmp_path):
        # Only the PR title is scanned for Jira keys.
        github = FakeGitHub(
            pr=make_pr(title="fix(ci): stabilize test", body="Fixes ROX-40245.")
        )
        jira = FakeJira(issues={"ROX-40245": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []
        assert jira.comments == []

    def test_jira_key_without_ci_failure_label_exits_cleanly(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=[])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []

    def test_ci_failure_issue_triggers_labels(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == [
            (
                24588,
                [
                    "backport release-5.0",
                    "backport release-4.11",
                    "backport release-4.10",
                ],
            )
        ]
        summary = (tmp_path / "summary.md").read_text()
        assert "ROX-40244" in summary
        assert "release-4.10" in summary

    def test_dry_run_adds_no_labels(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, dry_run=True)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []
        summary = (tmp_path / "summary.md").read_text()
        assert "DRY_RUN" in summary

    def test_lifecycle_api_failure_falls_back_to_three_newest(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: None,
            remote_branches=lambda: [
                "master",
                "release-5.0",
                "release-4.11",
                "release-4.10",
                "release-4.9",
            ],
        )

        assert exit_code == 0
        assert github.label_calls == [
            (
                24588,
                [
                    "backport release-5.0",
                    "backport release-4.11",
                    "backport release-4.10",
                ],
            )
        ]

    def test_existing_backport_label_is_not_re_added(self, tmp_path):
        pr = make_pr(labels=[{"name": "backport release-4.11"}, {"name": "approved"}])
        github = FakeGitHub(pr=pr)
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == [
            (24588, ["backport release-5.0", "backport release-4.10"])
        ]

    def test_existing_backport_pr_branch_is_skipped(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0", "4.11", "4.10"],
            remote_branches=lambda: [
                "master",
                "release-5.0",
                "release-4.11",
                "release-4.10",
                "backport-24588-to-release-4.10",
            ],
        )

        assert exit_code == 0
        assert github.label_calls == [
            (24588, ["backport release-5.0", "backport release-4.11"])
        ]

    def test_fork_pr_posts_jira_comment_instead_of_labels(self, tmp_path):
        pr = make_pr(head={"ref": "fix-flaky", "repo": {"full_name": "someone/fork"}})
        github = FakeGitHub(pr=pr)
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == []
        assert len(jira.comments) == 1
        key, body = jira.comments[0]
        assert key == "ROX-40244"
        assert "manual" in body.lower()
        assert jira.label_adds == [("ROX-40244", "CI_Backport_Manual_Requested")]

    def test_fork_comment_not_repeated_on_rerun(self, tmp_path):
        pr = make_pr(head={"ref": "fix-flaky", "repo": {"full_name": "someone/fork"}})
        github = FakeGitHub(pr=pr)
        jira = FakeJira(
            issues={
                "ROX-40244": make_issue(
                    labels=["CI_Failure", "CI_Backport_Manual_Requested"]
                )
            }
        )
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert jira.comments == []
        assert jira.label_adds == []

    def test_fork_pr_without_ci_failure_posts_nothing(self, tmp_path):
        # The CI_Failure check runs before the fork check.
        pr = make_pr(head={"ref": "fix-flaky", "repo": {"full_name": "someone/fork"}})
        github = FakeGitHub(pr=pr)
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=[])})
        config = make_config(tmp_path)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert jira.comments == []
        assert jira.label_adds == []

    def test_dry_run_fork_pr_posts_no_jira_comment(self, tmp_path):
        pr = make_pr(head={"ref": "fix-flaky", "repo": {"full_name": "someone/fork"}})
        github = FakeGitHub(pr=pr)
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, dry_run=True)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert jira.comments == []
        assert jira.label_adds == []
        summary = (tmp_path / "summary.md").read_text()
        assert "dry_run" in summary.lower()

    def test_pr_number_overrides_sha_lookup(self, tmp_path):
        github = FakeGitHub(pr=make_pr())
        jira = FakeJira(issues={"ROX-40244": make_issue(labels=["CI_Failure"])})
        config = make_config(tmp_path, pr_number=24588)

        exit_code = run_labeler(
            config,
            github=github,
            jira=jira,
            lifecycle_fetch=lambda: ["5.0"],
            remote_branches=lambda: ALL_BRANCHES,
        )

        assert exit_code == 0
        assert github.label_calls == [(24588, ["backport release-5.0"])]
