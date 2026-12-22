#!/usr/bin/env python3

"""
Syncs major version bumps file (see BUMP_FILE value below) from master
to supported release branches.

For each supported version, the script:
1. Checks if a release branch exists and contains the bump file
2. Compares the file content with master
3. Creates or updates a sync PR if they differ, or cleans up any stale
   sync PR/branch left over from an earlier run if they match

Supported versions are resolved from the RH Product Lifecycle API or
from the SUPPORTED_VERSIONS_OVERRIDE environment variable.
"""

import json
import logging
import os
import subprocess
import sys
import tempfile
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

REPO_URL = (
        os.environ.get('GITHUB_SERVER_URL', 'https://github.com') + "/" +
        os.environ.get('GITHUB_REPOSITORY', 'stackrox/stackrox')
)
BUMP_FILE_URL = f"{REPO_URL}/blob/master/{BUMP_FILE}"

logging.basicConfig(
    stream=sys.stderr, level=logging.DEBUG, format="%(levelname)s: %(message)s"
)


def main():
    event_name = os.environ.get("GITHUB_EVENT_NAME", "")
    dry_run = os.environ.get("DRY_RUN", "true") == "true" or event_name == "pull_request"
    override = os.environ.get("SUPPORTED_VERSIONS_OVERRIDE", "")
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY", "")

    if os.environ.get("CI") != "true" and os.environ.get("DRY_RUN") is None:
        logging.warning("Not running in CI and DRY_RUN is unset; dry-run mode applies.")

    versions = get_supported_versions(override)
    master_content = git_show_safe("origin/master", BUMP_FILE)
    if master_content is None:
        logging.error(f"{BUMP_FILE} not found on master")
        return 1

    results = []
    for version in versions:
        branch = f"release-{version}"
        status = process_branch(branch, master_content, dry_run)
        results.append((version, branch, status))
        logging.info(f"{branch}: {status}")

    write_summary(results, master_content, summary_path, dry_run)

    return 0


def get_supported_versions(override):
    if override:
        versions = [v.strip() for v in override.split(",") if v.strip()]
        logging.info(f"Using override supported versions: {versions}")
        return versions

    for attempt in range(1, LIFECYCLE_API_MAX_RETRIES + 1):
        try:
            # access.redhat.com is fronted by bot protection (Akamai) that rejects
            # requests with Python's default "Python-urllib/x" user agent (HTTP 403).
            # Any non-Python UA works; Mozilla/5.0 matches the convention used by
            # .openshift-ci/get_latest_helm_chart_versions.py for the same API.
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


def process_branch(base_branch, master_content, dry_run):
    ref = f"origin/{base_branch}"

    if not local_branch_exists(ref):
        return ":grey_question: Branch does not exist"

    branch_content = git_show_safe(ref, BUMP_FILE)
    if branch_content is None:
        return f":fast_forward: Branch exists but {BUMP_FILE} file not present"

    sync_branch = f"{SYNC_BRANCH_PREFIX}{base_branch}"

    run(["git", "fetch", "origin", base_branch])
    remote_sync_branch_exists = remote_branch_exists(sync_branch)
    if remote_sync_branch_exists:
        run(["git", "fetch", "origin", sync_branch])

    existing_pr = find_open_pr(sync_branch, base_branch)

    statuses = []

    def append_status(message, dry_run=None):
        dry_run_message = " (actually not, because of dry run)" if dry_run else ""
        statuses.append(message + dry_run_message)

    if master_content.rstrip() == branch_content.rstrip():
        append_status(":white_check_mark: File matches master")
        if existing_pr:
            if not dry_run:
                close_pr(str(existing_pr["number"]), base_branch)
            append_status(f":recycle: Closed stale PR <{existing_pr['url']}>", dry_run=dry_run)
        if remote_sync_branch_exists:
            if not dry_run:
                delete_remote_branch(sync_branch)
            append_status(f":recycle: Delete stale branch {base_branch}", dry_run=dry_run)
    else:
        rebuild_sync_branch(sync_branch, base_branch, master_content, dry_run)
        append_status(f"Branch {sync_branch} pushed", dry_run=dry_run)
        if existing_pr:
            append_status(f":arrows_counterclockwise: PR <{existing_pr['url']}> updated")
        else:
            if not dry_run:
                pr = open_pr(sync_branch, base_branch)
                append_status(f":arrow_right: PR <{pr['url']}> created")
            else:
                append_status(":arrow_right: Would have opened a new PR but did not due to dry run")

    return ', '.join(statuses)


def rebuild_sync_branch(sync_branch, base_branch, master_content, dry_run):
    # Recreate the sync branch from scratch (current base branch plus one
    # commit) and force-push it, all inside a disposable worktree so the
    # main checkout is never touched.
    # Relies on process_branch having fetched both branches: --force-with-lease
    # only means something against fresh remote-tracking refs.
    with tempfile.TemporaryDirectory(
            prefix="sync-version-bumps-", ignore_cleanup_errors=True
    ) as worktree:
        try:
            run(["git", "worktree", "add", "-B", sync_branch, worktree, f"origin/{base_branch}"])
            bump_path = os.path.join(worktree, BUMP_FILE)
            os.makedirs(os.path.dirname(bump_path), exist_ok=True)
            with open(bump_path, "w") as f:
                f.write(master_content)
            run(["git", "-C", worktree, "add", BUMP_FILE])
            run(["git", "-C", worktree, "commit", "-m", f"chore: sync {os.path.basename(BUMP_FILE)} from master"])
            if not dry_run:
                run(["git", "-C", worktree, "push", "--force-with-lease", "-u", "origin", sync_branch])
        finally:
            run(["git", "worktree", "remove", "--force", worktree], check=False)


def find_open_pr(head, base):
    _, stdout = run(
        ["gh", "pr", "list",
         "--state", "open",
         "--base", base,
         "--head", head,
         "--limit", "2",
         "--json", "number,url",
         "--jq", "."],
        capture_output=True,
    )
    prs = json.loads(stdout)
    if len(prs) > 1:
        raise RuntimeError(
            f"Expected at most one open PR from {head} into {base}, "
            f"but found {len(prs)}: {[pr['url'] for pr in prs]}"
        )
    return prs[0] if prs else None


def open_pr(sync_branch, base_branch):
    # gh pr create fails if an open PR already exists for this head/base
    # pair, hence the find_open_pr lookup in process_branch.
    _, stdout = run([
        "gh", "pr", "create",
        "--head", sync_branch,
        "--base", base_branch,
        "--title", f"chore({base_branch}): sync {os.path.basename(BUMP_FILE)} from master",
        "--body", (
            f"Automated sync of [`{BUMP_FILE}`]({BUMP_FILE_URL}) from `master` to `{base_branch}`.\n\n"
            "This keeps the major version bump history up to date so that builds "
            "from this release branch compute correct version compatibility ranges."
        ),
    ], capture_output=True)
    pr_url = stdout.strip()
    pr_number = pr_url.rstrip("/").split("/")[-1]
    return {"number": pr_number, "url": pr_url}


def close_pr(pr_number, base_branch):
    run([
        "gh", "pr", "close", pr_number,
        "--comment",
        f"`{BUMP_FILE}` on `{base_branch}` already matches `master`; closing this stale sync PR.",
    ])


def local_branch_exists(ref):
    # -q suppresses the resolved hash on stdout and errors on stderr.
    ok, _ = run(["git", "rev-parse", "--verify", "-q", ref], check=False)
    return ok


def remote_branch_exists(branch):
    # Takes a bare branch name, unlike local_branch_exists which takes a ref.
    # ls-remote --exit-code exits 2 when no refs match, hence check=False.
    ok, _ = run(["git", "ls-remote", "--exit-code", "--heads", "origin", branch], check=False)
    return ok


def delete_remote_branch(branch):
    run(["git", "push", "origin", "--delete", branch])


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


def write_summary(results, master_content, summary_path, dry_run):
    lines = ["## Sync major version bumps to release branches - summary\n"]

    if dry_run:
        lines.append("> **Dry-run mode** — no PRs were created or updated.\n")

    lines.append(f"Source of truth for the sync is [`{BUMP_FILE}`]({BUMP_FILE_URL}) on `master`:\n")
    lines.append(f"```yaml\n{master_content.rstrip()}\n```\n")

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
