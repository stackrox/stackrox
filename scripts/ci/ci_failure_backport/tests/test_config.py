"""Tests for environment-based configuration."""

import pytest

from scripts.ci.ci_failure_backport.config import (
    ConfigError,
    JiraBackportConfig,
    LabelerConfig,
)


class TestLabelerConfigFromEnv:
    def test_reads_required_env(self, monkeypatch):
        env = {
            "GITHUB_REPOSITORY": "stackrox/stackrox",
            "GH_TOKEN": "gh-token",
            "JIRA_USER": "bot@example.com",
            "JIRA_TOKEN": "jira-token",
            "SHA": "abc123",
            "DRY_RUN": "false",
        }
        for key, value in env.items():
            monkeypatch.setenv(key, value)
        monkeypatch.delenv("PR_NUMBER", raising=False)
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)

        config = LabelerConfig.from_env()

        assert config.repo == "stackrox/stackrox"
        assert config.github_token == "gh-token"
        assert config.jira_user == "bot@example.com"
        assert config.jira_token == "jira-token"
        assert config.sha == "abc123"
        assert config.pr_number is None
        assert config.dry_run is False

    def test_pr_number_takes_precedence_over_sha(self, monkeypatch):
        monkeypatch.setenv("GH_TOKEN", "t")
        monkeypatch.setenv("JIRA_USER", "u")
        monkeypatch.setenv("JIRA_TOKEN", "j")
        monkeypatch.setenv("PR_NUMBER", "24588")

        config = LabelerConfig.from_env()

        assert config.pr_number == 24588
        assert config.sha is None

    def test_dry_run_true(self, monkeypatch):
        monkeypatch.setenv("GH_TOKEN", "t")
        monkeypatch.setenv("JIRA_USER", "u")
        monkeypatch.setenv("JIRA_TOKEN", "j")
        monkeypatch.setenv("PR_NUMBER", "24588")
        monkeypatch.setenv("DRY_RUN", "true")

        assert LabelerConfig.from_env().dry_run is True

    def test_missing_gh_token_raises(self, monkeypatch):
        monkeypatch.delenv("GH_TOKEN", raising=False)
        monkeypatch.setenv("JIRA_USER", "u")
        monkeypatch.setenv("JIRA_TOKEN", "j")
        monkeypatch.setenv("PR_NUMBER", "24588")

        with pytest.raises(ConfigError):
            LabelerConfig.from_env()

    def test_missing_jira_credentials_raise(self, monkeypatch):
        monkeypatch.setenv("GH_TOKEN", "t")
        monkeypatch.delenv("JIRA_USER", raising=False)
        monkeypatch.delenv("JIRA_TOKEN", raising=False)
        monkeypatch.setenv("PR_NUMBER", "24588")

        with pytest.raises(ConfigError):
            LabelerConfig.from_env()

    def test_neither_sha_nor_pr_number_raises(self, monkeypatch):
        monkeypatch.setenv("GH_TOKEN", "t")
        monkeypatch.setenv("JIRA_USER", "u")
        monkeypatch.setenv("JIRA_TOKEN", "j")
        monkeypatch.delenv("SHA", raising=False)
        monkeypatch.delenv("PR_NUMBER", raising=False)

        with pytest.raises(ConfigError):
            LabelerConfig.from_env()


class TestJiraBackportConfigFromEnv:
    def _set_env(self, monkeypatch, **overrides):
        env = {
            "GITHUB_REPOSITORY": "stackrox/stackrox",
            "GH_TOKEN": "gh-token",
            "JIRA_USER": "bot@example.com",
            "JIRA_TOKEN": "jira-token",
            "LABEL": "backport release-4.11",
            "ORIGINAL_PR": "24588",
            "CREATED_PRS": '{"release-4.11": 24600}',
        }
        env.update(overrides)
        for key, value in env.items():
            if value is None:
                monkeypatch.delenv(key, raising=False)
            else:
                monkeypatch.setenv(key, value)
        monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)

    def test_reads_required_env(self, monkeypatch):
        self._set_env(monkeypatch)

        config = JiraBackportConfig.from_env()

        assert config.label == "backport release-4.11"
        assert config.original_pr == 24588
        assert config.created_prs == {"release-4.11": 24600}
        assert config.repo == "stackrox/stackrox"
        assert config.dry_run is False

    def test_dry_run_true(self, monkeypatch):
        self._set_env(monkeypatch, DRY_RUN="true")
        assert JiraBackportConfig.from_env().dry_run is True

    def test_non_backport_label_raises(self, monkeypatch):
        self._set_env(monkeypatch, LABEL="some other label")
        with pytest.raises(ConfigError):
            JiraBackportConfig.from_env()

    def test_missing_created_prs_raises(self, monkeypatch):
        self._set_env(monkeypatch, CREATED_PRS=None)
        with pytest.raises(ConfigError):
            JiraBackportConfig.from_env()

    def test_invalid_created_prs_raises(self, monkeypatch):
        self._set_env(monkeypatch, CREATED_PRS="not json")
        with pytest.raises(ConfigError):
            JiraBackportConfig.from_env()
