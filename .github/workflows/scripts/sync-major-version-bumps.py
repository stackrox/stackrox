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

Local runs are safe by default: outside CI the script forces dry-run mode;
set ALLOW_NON_CI_RUN=true to allow real runs (e.g. testing against a fork).
"""

import json
import logging
import os
import shutil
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

# GitHub Actions always sets these; fall back to the canonical repo for local runs.
REPO_URL = (
    f"{os.environ.get('GITHUB_SERVER_URL', 'https://github.com')}/"
    f"{os.environ.get('GITHUB_REPOSITORY', 'stackrox/stackrox')}"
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

    # Outside CI, default to dry-run so local runs cannot push branches,
    # create/close PRs, or delete anything. Opting in with ALLOW_NON_CI_RUN=1
    # (e.g. to test against a fork) is a deliberate act.
    if os.environ.get("CI") != "true" and os.environ.get("ALLOW_NON_CI_RUN") != "true":
        if not dry_run:
            logging.warning("Not running in CI and ALLOW_NON_CI_RUN is unset; forcing dry-run mode.")
        dry_run = True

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


def process_branch(branch, master_content, dry_run):
    ref = f"origin/{branch}"

    if not branch_exists(ref):
        return ":grey_question: Branch does not exist"

    branch_content = git_show_safe(ref, BUMP_FILE)
    if branch_content is None:
        return ":fast_forward: Branch exists but bump file not present"

    if master_content.rstrip() == branch_content.rstrip():
        return cleanup_stale_sync(branch, dry_run)

    if dry_run:
        return ":fast_forward: File differs (dry-run, no PR created)"

    return create_or_update_pr(branch, master_content)


def cleanup_stale_sync(branch, dry_run):
    """When the release branch is already up to date, remove any sync
    artifacts from an earlier run: an open PR whose content is stale (e.g.
    the same change landed on the release branch by other means), or an
    orphaned sync branch left behind by a merged PR or an aborted run.
    """
    sync_branch = f"{SYNC_BRANCH_PREFIX}{branch}"
    existing_pr = find_open_pr(sync_branch, branch)
    branch_on_remote = remote_branch_exists(sync_branch)

    if not existing_pr and not branch_on_remote:
        return ":white_check_mark: File matches master"

    stale = []
    if existing_pr:
        stale.append(f"[PR #{existing_pr['number']}]({existing_pr['url']})")
    if branch_on_remote:
        stale.append(f"`{sync_branch}`")

    if dry_run:
        return (
            ":fast_forward: File matches master; would clean up stale "
            f"{', '.join(stale)} (dry-run)"
        )

    # Close the PR before deleting its head branch: closing with a comment
    # leaves a human-readable reason; deleting the branch would close the PR
    # too, but without any explanation.
    if existing_pr:
        run([
            "gh", "pr", "close", str(existing_pr["number"]),
            "--comment", (
                f"`{BUMP_FILE}` on `{branch}` already matches `master`; "
                "closing this stale sync PR."
            ),
        ])
    if branch_on_remote:
        run(["git", "push", "origin", "--delete", sync_branch])
    return f":recycle: Cleaned up stale {', '.join(stale)}"


def create_or_update_pr(branch, master_content):
    sync_branch = f"{SYNC_BRANCH_PREFIX}{branch}"
    # Rewriting the sync branch from the current base branch on every run keeps
    # it free of stale history (old base tips, manual commits) regardless of
    # whether it was previously updated, orphaned without a PR, or left behind
    # by a merged PR. Pushing identical content just moves the PR head to a new
    # commit SHA, which is harmless.
    rebuild_sync_branch(sync_branch, branch, master_content)

    # gh pr create is not idempotent: it fails if an open PR already exists
    # for this head/base pair, so check first.
    existing_pr = find_open_pr(sync_branch, branch)
    if existing_pr:
        return f":arrows_counterclockwise: [PR #{existing_pr['number']}]({existing_pr['url']}) updated"

    pr_url = open_pr(sync_branch, branch)
    pr_number = pr_url.rstrip("/").split("/")[-1]
    return f":arrow_right: [PR #{pr_number}]({pr_url}) created"


def rebuild_sync_branch(sync_branch, base_branch, master_content):
    """Recreate the sync branch from scratch: current base branch plus one
    commit with the new file content, then force-push it.

    All modifications happen in a temporary, disposable worktree so the
    main checkout is never touched; only remote refs change.

    Fetching both branches refreshes the remote-tracking refs so that
    --force-with-lease can verify them. The sync branch is only fetched
    when it exists on the remote; if it was created between the check and
    the push, the lease check fails safely with "stale info" instead of
    silently overwriting it.
    """
    with tempfile.TemporaryDirectory(
        prefix="sync-version-bumps-", ignore_cleanup_errors=True
    ) as worktree:
        try:
            run(["git", "fetch", "origin", base_branch])
            # The sync branch may not exist yet on the first run; only fetch
            # (strictly) when it does, so a real network error stays loud.
            if remote_branch_exists(sync_branch):
                run(["git", "fetch", "origin", sync_branch])
            run(["git", "worktree", "add", "-B", sync_branch, worktree, f"origin/{base_branch}"])
            bump_path = os.path.join(worktree, BUMP_FILE)
            os.makedirs(os.path.dirname(bump_path), exist_ok=True)
            with open(bump_path, "w") as f:
                f.write(master_content)
            run(["git", "-C", worktree, "add", BUMP_FILE])
            run(
                ["git", "-C", worktree, "commit", "-m", f"chore: sync {BUMP_FILE} from master"],
                env=git_identity_env(),
            )
            run(["git", "-C", worktree, "push", "--force-with-lease", "-u", "origin", sync_branch])
        finally:
            # Best-effort cleanup; must not mask the original error.
            # Mostly for local runs: leftover worktree state would break
            # every subsequent run, while CI runners are disposable.
            # Order matters: delete the directory first, then prune drops
            # the stale registration, then the branch can be deleted.
            shutil.rmtree(worktree, ignore_errors=True)
            run(["git", "worktree", "prune"], check=False)
            run(["git", "branch", "-D", sync_branch], check=False)


def find_open_pr(head, base):
    """Find the open PR from the given head branch into base and return
    its number and URL.

    At most one PR is expected; raises an error if the selection matches
    more than one, since that means our filtering logic is broken.
    """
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
    _, stdout = run([
        "gh", "pr", "create",
        "--head", sync_branch,
        "--base", base_branch,
        "--title", f"chore({base_branch}): sync major version bumps file from master",
        "--body", (
            f"Automated sync of [`{BUMP_FILE}`]({BUMP_FILE_URL}) from `master` to `{base_branch}`.\n\n"
            "This keeps the major version bump history up to date so that builds "
            "from this release branch compute correct version compatibility ranges."
        ),
    ], capture_output=True)
    return stdout.strip()


def git_identity_env():
    """Author/committer identity for the sync commit, passed via env vars
    instead of `git config` so the user's git configuration is never touched.

    In CI, the workflow provides GIT_AUTHOR_NAME/EMAIL. Locally they are
    usually absent and git falls back to the user's own identity, which is
    only reached in opt-in (ALLOW_NON_CI_RUN=true) non-dry runs.
    """
    name = os.environ.get("GIT_AUTHOR_NAME")
    email = os.environ.get("GIT_AUTHOR_EMAIL")
    if not name or not email:
        return None
    return {
        "GIT_AUTHOR_NAME": name,
        "GIT_AUTHOR_EMAIL": email,
        "GIT_COMMITTER_NAME": os.environ.get("GIT_COMMITTER_NAME", name),
        "GIT_COMMITTER_EMAIL": os.environ.get("GIT_COMMITTER_EMAIL", email),
    }


def branch_exists(ref):
    # -q suppresses the resolved hash on stdout and errors on stderr.
    ok, _ = run(["git", "rev-parse", "--verify", "-q", ref], check=False)
    return ok


def remote_branch_exists(branch):
    """Check whether the branch exists on origin.

    git ls-remote --exit-code exits 2 when no refs match, so check=False is
    used and "not found" is reported as a normal negative result, not an
    error.
    """
    ok, _ = run(["git", "ls-remote", "--exit-code", "--heads", "origin", branch], check=False)
    return ok


def git_show_safe(ref, path):
    ok, stdout = run(["git", "show", f"{ref}:{path}"], check=False, capture_output=True)
    return stdout if ok else None


def run(cmd, capture_output=False, check=True, timeout=RUN_TIMEOUT, env=None):
    logging.debug(f"Running: {' '.join(cmd)}")
    result = subprocess.run(
        cmd,
        capture_output=capture_output,
        stdin=subprocess.DEVNULL,
        text=True,
        check=False,
        timeout=timeout,
        env={**os.environ, **env} if env else None,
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
