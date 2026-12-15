#!/usr/bin/env python3

"""
Detects CI builds whose version, as computed by `make tag`, contradicts the
major version bump history in pkg/version/productstreams/major_version_bumps.yaml.

`make tag` derives the build version from the most recent git tag reachable
from the checked-out commit. Two contradictions are checked:

- Phantom versions: Y-streams that should not exist. If, for example, the
  bump file says 5.0 follows 4.11, but a 4.12.x tag is reachable from
  master, builds get stamped 4.12.x even though that Y-stream was skipped.
- Missing bump entries: a major.x.0 build with no recorded bump ending at
  that major (e.g. 6.0 with no "5.y -> 6.0" entry). The Go implementation
  cannot compute the previous Y-stream for such a version.

Both mean someone forgot to record a major version bump (or the tagging
logic needs updating). The check is intentionally not wired into any
required CI context: it runs on a schedule and alerts via a failing
(non-required) job plus a healthchecks.io dead-man's switch, so it never
blocks PR merges.
"""

import logging
import os
import re
import subprocess
import sys

BUMP_FILE = "pkg/version/productstreams/major_version_bumps.yaml"
RUN_TIMEOUT = 120  # seconds

logging.basicConfig(stream=sys.stderr, level=logging.DEBUG, format="%(levelname)s: %(message)s")


def main():
    try:
        check_version(make_tag(), load_bumps())
    except (RuntimeError, ValueError) as e:
        write_failure_summary(e)
        logging.error(str(e))
        return 1
    return 0


def make_tag():
    """Runs `make tag` and returns its output (the version string)."""
    _, tag = run(["make", "--quiet", "--no-print-directory", "tag"], capture_output=True)
    lines = [line for line in tag.splitlines() if line.strip()]
    if not lines:
        raise RuntimeError("`make tag` produced no output")
    return lines[-1]


def load_bumps():
    """Returns the ((from_major, from_minor), (to_major, to_minor)) entries of BUMP_FILE.

    The file's validity is not re-validated here: the Go package parses the
    committed file on init and crashes on invalid content, so a malformed
    file cannot survive a build or test run.

    The file is a fixed, simple format; a minimal line-based parser avoids
    a PyYAML dependency (not part of the GitHub runner image).
    """
    entries = []
    current = {}
    try:
        f = open(BUMP_FILE, encoding="utf-8")
    except OSError as e:
        raise RuntimeError(f"cannot open {BUMP_FILE}: {e}") from e
    with f:
        for lineno, line in enumerate(f, 1):
            # Strip comments so that commented-out entries are ignored, like
            # a real YAML parser (and thus the Go implementation) would.
            line = line.split("#", 1)[0]
            match = re.search(r"\b(from|to):\s*\"?(\d+\.\d+)\"?", line)
            if not match:
                continue
            key, value = match.group(1), match.group(2)
            if key in current:
                raise ValueError(f"{BUMP_FILE}:{lineno}: duplicate '{key}' key in bump entry")
            current[key] = parse_xy(value)
            if len(current) == 2:
                entries.append((current["from"], current["to"]))
                current = {}
    if current:
        raise ValueError(f"{BUMP_FILE}: incomplete bump entry")
    if not entries:
        raise ValueError(f"{BUMP_FILE}: no bump entries found")
    return entries


def parse_xy(version):
    """Extracts the (major, minor) pair from a version string.

    Mirrors productstreams.ParseXYFromVersionString: accepts formats such as
    "4.11", "4.11.2", "4.11.0-rc.1" and "4.11.0-123-gabcdef1234".
    """
    before = version.split("-", 1)[0]
    parts = before.split(".")
    if len(parts) not in (2, 3):
        raise ValueError(f"expected major.minor[.patch] format, got {version!r}")
    major, minor = int(parts[0]), int(parts[1])
    if major <= 0 or minor < 0:
        raise ValueError(f"invalid major.minor in version {version!r}")
    return (major, minor)


def check_version(tag, bumps):
    xy = parse_xy(tag)
    check_for_phantom_version(tag, xy, bumps)
    check_for_missing_bump(tag, xy, bumps)


def check_for_phantom_version(tag, xy, bumps):
    """Raises if the Y-stream of `tag` should not exist per the bump history.

    A phantom version is one past a recorded bump point within the same
    major, e.g. 4.12.x when the history says 5.0 follows 4.11. Versions in
    majors without a recorded bump point (e.g. the current major) have no
    ceiling and cannot be checked.
    """
    for frm, to in bumps:
        if xy[0] == frm[0] and xy[1] > frm[1]:
            raise RuntimeError(
                f"`make tag` reports {tag}: Y-stream {xy[0]}.{xy[1]} is a phantom version, "
                f"because {BUMP_FILE} says {frm[0]}.{frm[1]} is followed by {to[0]}.{to[1]}. "
                f"Either the bump history is missing an entry, or the git tags that "
                f"`make tag` derives the version from need to be updated."
            )


def check_for_missing_bump(tag, xy, bumps):
    """Raises if a major.0 build has no bump entry ending at that major.

    This mirrors the Go behavior: GetPreviousYStream cannot compute the
    previous Y-stream of a major.0 version without a recorded bump, so
    version compatibility ranges break for such builds.
    """
    if xy[1] == 0 and xy not in [to for _, to in bumps]:
        raise RuntimeError(
            f"`make tag` reports {tag}: there is no entry in {BUMP_FILE} whose 'to' is "
            f"{xy[0]}.{xy[1]}, so the bump history does not know what precedes this major. "
            f"Add the missing major version bump entry."
        )


def write_failure_summary(error):
    # Only failures get a step summary: it explains the red job. A summary on
    # success would be noise nobody reads.
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY", "")
    if not summary_path:
        return
    with open(summary_path, "a", encoding="utf-8") as f:
        f.write(f"## Major version bumps check: FAILED\n\n{error}\n")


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


if __name__ == "__main__":
    sys.exit(main())
