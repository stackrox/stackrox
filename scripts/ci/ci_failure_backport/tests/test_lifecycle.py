"""Tests for Product Lifecycle API parsing and fetching."""

import json

from scripts.ci.ci_failure_backport.lifecycle import (
    fetch_supported_versions,
    parse_supported_versions,
    version_to_branch,
)

SAMPLE_API_RESPONSE = {
    "data": [
        {
            "name": "Red Hat Advanced Cluster Security for Kubernetes",
            "versions": [
                {"name": "5.0", "type": "Full Support"},
                {"name": "4.11", "type": "Full Support"},
                {"name": "4.10", "type": "Maintenance support"},
                {"name": "4.9", "type": "End of support"},
                {"name": "4.8", "type": "Extended update support"},
                {"name": "4.7", "type": "Maintenance Support"},
            ],
        },
    ],
}


class TestParseSupportedVersions:
    def test_keeps_full_and_maintenance_support(self):
        versions = parse_supported_versions(SAMPLE_API_RESPONSE)
        assert versions == ["5.0", "4.11", "4.10", "4.7"]

    def test_type_matching_is_case_insensitive(self):
        data = {
            "data": [{"versions": [{"name": "4.10", "type": "MAINTENANCE SUPPORT"}]}]
        }
        assert parse_supported_versions(data) == ["4.10"]

    def test_drops_unsupported_types(self):
        versions = parse_supported_versions(SAMPLE_API_RESPONSE)
        assert "4.9" not in versions
        assert "4.8" not in versions

    def test_empty_versions(self):
        assert parse_supported_versions({"data": [{"versions": []}]}) == []

    def test_missing_data_key(self):
        assert parse_supported_versions({}) == []

    def test_null_versions(self):
        assert parse_supported_versions({"data": [{"versions": None}]}) == []

    def test_malformed_version_entries_are_skipped(self):
        data = {
            "data": [
                {
                    "versions": [
                        {"name": "4.10", "type": "Full Support"},
                        {"type": "Full Support"},  # no name
                        {"name": "4.11"},  # no type
                        "garbage",
                    ],
                },
            ],
        }
        assert parse_supported_versions(data) == ["4.10"]


class TestFetchSupportedVersions:
    def _fake_opener(self, response_data):
        requests = []

        def opener(req, timeout=None):
            requests.append(req)
            return _FakeResponse(response_data)

        return opener, requests

    def test_fetches_and_parses(self):
        opener, requests = self._fake_opener(SAMPLE_API_RESPONSE)
        versions = fetch_supported_versions(opener=opener)
        assert versions == ["5.0", "4.11", "4.10", "4.7"]
        assert len(requests) == 1
        url = requests[0].full_url
        assert "product-life-cycles" in url
        assert "Advanced%20Cluster%20Security" in url

    def test_returns_none_on_http_error(self):
        from urllib.error import HTTPError

        def opener(req, timeout=None):
            raise HTTPError(req.full_url, 500, "server error", {}, None)

        assert fetch_supported_versions(opener=opener) is None

    def test_returns_none_on_network_error(self):
        from urllib.error import URLError

        def opener(req, timeout=None):
            raise URLError("connection refused")

        assert fetch_supported_versions(opener=opener) is None

    def test_returns_none_on_invalid_json(self):
        def opener(req, timeout=None):
            return _RawResponse(b"<html>not json</html>")

        assert fetch_supported_versions(opener=opener) is None

    def test_returns_none_when_no_product_found(self):
        opener, _ = self._fake_opener({"data": []})
        assert fetch_supported_versions(opener=opener) is None


class TestVersionToBranch:
    def test_converts_version_to_branch(self):
        assert version_to_branch("5.0") == "release-5.0"
        assert version_to_branch("4.11") == "release-4.11"


class _FakeResponse:
    def __init__(self, data):
        self._data = data

    def read(self):
        return json.dumps(self._data).encode()

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False


class _RawResponse:
    def __init__(self, raw):
        self._raw = raw

    def read(self):
        return self._raw

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False
