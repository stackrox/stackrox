#!/usr/bin/env python3

"""
Syncs pkg/version/productstreams/major_version_bumps.yaml from master
to supported release branches.

For each supported version, the script:
1. Checks if a release branch exists and contains the bump file
2. Compares the file content with master
3. Creates or updates a sync PR if they differ

Supported versions are resolved from the RH Product Lifecycle API or
from the SUPPORTED_VERSIONS_OVERRIDE environment variable.
"""

import json
import logging
import os
import subprocess
import sys
import time
from urllib.error import URLError
from urllib.request import Request, urlopen

BUMP_FILE = "pkg/version/productstreams/major_version_bumps.yaml"
SYNC_BRANCH_PREFIX = "automated/sync-version-bumps-"
LIFECYCLE_API_URL = (
    "https://access.redhat.com/product-life-cycles/api/v1/products"
    "?name=Red%20Hat%20Advanced%20Cluster%20Security%20for%20Kubernetes"
)
LIFECYCLE_API_MAX_RETRIES = 3
LIFECYCLE_API_RETRY_DELAY = 5  # seconds
LIFECYCLE_API_TIMEOUT = 30  # seconds
RUN_TIMEOUT = 120  # seconds

logging.basicConfig(
    stream=sys.stderr, level=logging.DEBUG, format="%(levelname)s: %(message)s"
)


def main():
    event_name = os.environ.get("GITHUB_EVENT_NAME", "")
    dry_run = os.environ.get("DRY_RUN", "true") == "true" or event_name == "pull_request"
    override = os.environ.get("SUPPORTED_VERSIONS_OVERRIDE", "")
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY", "")

    versions = get_supported_versions(override)
    master_content = git_show_safe("origin/master", BUMP_FILE)
    if master_content is None:
        logging.error(f"{BUMP_FILE} not found on master")
        return 1

    configure_git()

    results = []
    for version in versions:
        branch = f"release-{version}"
        status = process_branch(branch, master_content, dry_run)
        results.append((version, branch, status))
        logging.info(f"{branch}: {status}")

    write_summary(results, summary_path, dry_run)

    return 0


def get_supported_versions(override):
    if override:
        versions = [v.strip() for v in override.split(",") if v.strip()]
        logging.info(f"Using override supported versions: {versions}")
        return versions

    for attempt in range(1, LIFECYCLE_API_MAX_RETRIES + 1):
        try:
            req = Request(url=LIFECYCLE_API_URL, headers={"User-Agent": "Mozilla/5.0"})
            with urlopen(req, timeout=LIFECYCLE_API_TIMEOUT) as response:
                data = json.loads(response.read().decode("utf-8"))

            versions = [
                v["name"]
                for v in data["data"][0]["versions"]
                if v.get("type") != "End of life"
            ]
            logging.info(f"Fetched supported versions from RH Product Lifecycle API: {versions}")
            return versions
        except (URLError, KeyError, IndexError, json.JSONDecodeError):
            logging.warning(
                f"Fetching supported versions from RH Product Lifecycle API "
                f"attempt {attempt}/{LIFECYCLE_API_MAX_RETRIES} failed",
                exc_info=True,
            )
            if attempt < LIFECYCLE_API_MAX_RETRIES:
                time.sleep(LIFECYCLE_API_RETRY_DELAY)

    raise RuntimeError(
        f"Failed to fetch supported versions from RH Product Lifecycle API after "
        f"{LIFECYCLE_API_MAX_RETRIES} attempts; the API may be unreachable or "
        "may have returned unexpected data. "
        "Trigger a manual run with the 'supported-versions' input to override."
    )


def process_branch(branch, master_content, dry_run):
    ref = f"origin/{branch}"

    if not branch_exists(ref):
        return ":grey_question: Branch does not exist"

    branch_content = git_show_safe(ref, BUMP_FILE)
    if branch_content is None:
        return ":fast_forward: Branch exists but bump file not present"

    if master_content.rstrip() == branch_content.rstrip():
        return ":white_check_mark: File matches master"

    if dry_run:
        return ":fast_forward: File differs (dry-run, no PR created)"

    return create_or_update_pr(branch, master_content)


def create_or_update_pr(branch, master_content):
    sync_branch = f"{SYNC_BRANCH_PREFIX}{branch}"
    existing_pr = find_open_pr(sync_branch, branch)

    if existing_pr:
        pr_number = existing_pr["number"]
        sync_content = git_show_safe(f"origin/{sync_branch}", BUMP_FILE)
        if sync_content is not None and sync_content.rstrip() == master_content.rstrip():
            return f":white_check_mark: PR #{pr_number} already has latest content"

        update_sync_branch(sync_branch, master_content)
        return f":arrows_counterclockwise: PR #{pr_number} updated with new commit"

    cleanup_stale_branch(sync_branch)
    create_sync_branch(sync_branch, branch, master_content)
    pr_number = open_pr(sync_branch, branch)
    return f":arrow_right: PR #{pr_number} created"


def find_open_pr(head, base):
    """Find the open PR from the given head branch into base.

    At most one PR is expected; raise an error if the selection matches
    more than one, since that means our filtering logic is broken.
    """
    _, stdout = run(
        ["gh", "pr", "list",
         "--state", "open",
         "--base", base,
         "--head", head,
         "--limit", "2",
         "--json", "number",
         "--jq", "."],
        capture_output=True,
    )
    prs = json.loads(stdout)
    if len(prs) > 1:
        raise RuntimeError(
            f"Expected at most one open PR from {head} into {base}, "
            f"but found {len(prs)}: {[pr['number'] for pr in prs]}"
        )
    return {"number": prs[0]["number"]} if prs else None


def cleanup_stale_branch(sync_branch):
    """Delete a remote sync branch if it exists without an open PR."""
    if branch_exists(f"origin/{sync_branch}"):
        logging.info(f"Deleting stale remote branch {sync_branch}")
        run(["git", "push", "origin", "--delete", sync_branch], check=False)


def create_sync_branch(sync_branch, base_branch, master_content):
    try:
        run(["git", "checkout", "-B", sync_branch, f"origin/{base_branch}"])
        with open(BUMP_FILE, "w") as f:
            f.write(master_content)
        run(["git", "add", BUMP_FILE])
        run(["git", "commit", "-m", "chore: sync major_version_bumps.yaml from master"])
        # --force-with-lease in case cleanup_stale_branch failed to delete the remote branch.
        run(["git", "push", "--force-with-lease", "-u", "origin", sync_branch])
    finally:
        reset_worktree()


def update_sync_branch(sync_branch, master_content):
    try:
        run(["git", "fetch", "origin", sync_branch])
        run(["git", "checkout", "-B", sync_branch, f"origin/{sync_branch}"])
        with open(BUMP_FILE, "w") as f:
            f.write(master_content)
        run(["git", "add", BUMP_FILE])
        run(["git", "commit", "-m", "chore: sync major_version_bumps.yaml from master"])
        run(["git", "push", "origin", sync_branch])
    finally:
        reset_worktree()


def open_pr(sync_branch, base_branch):
    _, stdout = run([
        "gh", "pr", "create",
        "--head", sync_branch,
        "--base", base_branch,
        "--draft",
        "--title", f"chore({base_branch}): sync major_version_bumps.yaml from master",
        "--body", (
            f"Automated sync of `{BUMP_FILE}` from `master` to `{base_branch}`.\n\n"
            "This keeps the major version bump history up to date so that builds "
            "from this release branch compute correct version compatibility ranges."
        ),
    ], capture_output=True)
    pr_url = stdout.strip()
    pr_number = pr_url.rstrip("/").split("/")[-1]
    return pr_number


def configure_git():
    name = os.environ.get("GIT_AUTHOR_NAME", "rhacs-bot")
    email = os.environ.get("GIT_AUTHOR_EMAIL", "rhacs-bot@redhat.com")
    run(["git", "config", "user.name", name])
    run(["git", "config", "user.email", email])


def reset_worktree():
    run(["git", "reset", "HEAD", "--", "."], check=False)
    run(["git", "checkout", "--", "."], check=False)
    run(["git", "clean", "-fd"], check=False)


def branch_exists(ref):
    # -q suppresses the resolved hash on stdout and errors on stderr.
    ok, _ = run(["git", "rev-parse", "--verify", "-q", ref], check=False)
    return ok


def git_show_safe(ref, path):
    ok, stdout = run(["git", "show", f"{ref}:{path}"], check=False, capture_output=True)
    return stdout if ok else None


def run(cmd, capture_output=False, check=True, timeout=RUN_TIMEOUT):
    logging.debug(f"Running: {' '.join(cmd)}")
    result = subprocess.run(
        cmd,
        capture_output=capture_output,
        stdin=subprocess.DEVNULL,
        text=True,
        check=False,
        timeout=timeout,
    )
    logging.debug(f"Exit code: {result.returncode}")
    stderr = (result.stderr or "").strip()
    stdout = (result.stdout or "").strip()
    if stderr:
        logging.debug("stderr: " + stderr)
    if stdout:
        logging.debug("stdout: " + stdout)
    if check:
        result.check_returncode()
    return (result.returncode == 0, result.stdout)


def write_summary(results, summary_path, dry_run):
    lines = ["## Version bump sync summary\n"]

    if dry_run:
        lines.append("> **Dry-run mode** — no PRs were created or updated.\n")

    lines.append("| Version | Branch | Status |")
    lines.append("|---------|--------|--------|")
    for version, branch, status in results:
        lines.append(f"| {version} | {branch} | {status} |")
    lines.append("")

    summary = "\n".join(lines)
    logging.info(f"\n{summary}")

    if summary_path:
        with open(summary_path, "a") as f:
            f.write(summary)


if __name__ == "__main__":
    sys.exit(main())
