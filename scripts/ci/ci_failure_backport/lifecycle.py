"""Red Hat Product Lifecycle API helpers.

The API returns the support phases of every product version, e.g.::

    {"data": [{"name": "...", "versions": [
        {"name": "5.0", "type": "Full Support", ...},
        {"name": "4.10", "type": "Maintenance support", ...},
        {"name": "4.9", "type": "End of support", ...},
    ]}]}

CI-failure fixes are backported to versions in "Full Support" or
"Maintenance support" (the caller additionally includes pre-GA branches). The
API requires no authentication.
"""

import json
import re
from collections.abc import Callable
from typing import Any
from urllib.parse import quote
from urllib.request import Request, urlopen

LIFECYCLE_API_URL = "https://access.redhat.com/product-life-cycles/api/v1/products"
DEFAULT_PRODUCT_NAME = "Red Hat Advanced Cluster Security for Kubernetes"
SUPPORTED_PHASE_TYPES = frozenset({"full support", "maintenance support"})


def parse_supported_versions(data: Any) -> list[str]:
    """Extract supported version names from a Lifecycle API response.

    Args:
        data: Parsed JSON response body

    Returns:
        Version names (e.g. "5.0") in "Full Support" or "Maintenance support"
        phase, sorted newest first; empty list for malformed input
    """
    versions: list[str] = []
    if not isinstance(data, dict):
        return versions
    for product in data.get("data") or []:
        if not isinstance(product, dict):
            continue
        for version in product.get("versions") or []:
            if not isinstance(version, dict):
                continue
            name = version.get("name")
            phase_type = version.get("type")
            if not name or not isinstance(phase_type, str):
                continue
            if phase_type.strip().lower() not in SUPPORTED_PHASE_TYPES:
                continue
            versions.append(name)
    return sorted(set(versions), key=_version_key, reverse=True)


def fetch_supported_versions(
    opener: Callable[..., Any] = urlopen,
    product_name: str = DEFAULT_PRODUCT_NAME,
    timeout: int = 30,
) -> list[str] | None:
    """Fetch supported version names from the Product Lifecycle API.

    Args:
        opener: urlopen-compatible callable (injectable for tests)
        product_name: Product to look up
        timeout: Request timeout in seconds

    Returns:
        Version names sorted newest first, or None if the API could not be
        reached, answered with an unknown product, or returned garbage
    """
    url = f"{LIFECYCLE_API_URL}?name={quote(product_name)}"
    req = Request(url)
    req.add_header("Accept", "application/json")
    try:
        with opener(req, timeout=timeout) as response:
            data = json.loads(response.read())
    except Exception as e:  # noqa: BLE001 - any failure means "fall back"
        print(f"Product Lifecycle API request failed: {e}")
        return None
    if not isinstance(data, dict) or not data.get("data"):
        return None
    return parse_supported_versions(data)


def version_to_branch(version: str) -> str:
    """Turn a version name like "5.0" into a branch name like "release-5.0"."""
    return f"release-{version}"


def _version_key(version: str) -> tuple[int, ...]:
    """Sort key for dotted version names; unparsable names sort lowest."""
    return tuple(int(part) for part in re.findall(r"\d+", version))
