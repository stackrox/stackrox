#!/usr/bin/env bash
# Watch PR checks; exit as soon as a check newly reaches a terminal (pass/fail)
# state, so the caller can react to the newest result immediately.
#
# NOTE: after ANY change to this script, run the co-located regression suite:
#   .claude/skills/babysit-ci/test-watch-checks.sh          (or QUICK=1 ... to skip slow tests)
# It is self-contained (fakes gh, needs no cluster or network) and must pass.
#
# The first poll establishes the baseline (possibly empty, e.g. when no checks
# are running yet); any checks that have already FAILED at that point are
# reported immediately so they can be triaged. The baseline is persisted to a
# state file, so a restarted watcher (this script is meant to be re-armed
# after every notification) resumes from the last reported snapshot instead of
# silently absorbing results that landed in between, reporting only newly
# terminal checks.
#
# A check going back to pending (e.g. a rerun of a failed check) updates the
# baseline without exiting; when it reaches a terminal state again, that
# result is reported. When no considered check is pending anymore, the
# watcher prints "=== ALL CHECKS TERMINAL ===" (with any new results) and
# exits so the caller can give a final summary. With --completion-grace, the
# board must stay complete for that many seconds first, so freshly triggered
# tests (which take a moment to register) are not missed.
#
# Poll failures (auth or network errors) are distinguished from empty results
# and retried; the script gives up after 5 consecutive failed polls.
#
# Exits 0 when new terminal results were printed or all checks are terminal,
# 1 on timeout, 2 on usage errors, 3 after repeated poll failures, 4 when the
# state file or its directory cannot be written.
#
# Usage:
#   watch-checks.sh <PR-number> [--repo <owner/name>] [--only <substring>]
#                   [--interval <seconds>] [--timeout <minutes>]
#                   [--state-file <path>] [--completion-grace <seconds>]
#                   [--expect <comma-separated name substrings>]
set -u

# gh pr checks --json output is parsed with jq.
if ! command -v jq >/dev/null 2>&1; then
  echo "error: jq is required to parse gh pr checks --json output" >&2
  exit 2
fi

REPO="stackrox/stackrox"
ONLY=""
INTERVAL=90
TIMEOUT=360
STATE_FILE=""
COMPLETION_GRACE=0
EXPECT=""
EXPECT_SINCE=""
MAX_POLL_FAILURES=5

usage() {
  cat <<EOF
Usage: $(basename "$0") <PR-number> [options]

Watch the checks of a GitHub pull request and exit as soon as a check newly
reaches a terminal (pass/fail) state, printing only the new result(s).

Options:
  --repo <owner/name>   GitHub repository (default: ${REPO})
  --only <substring>    only consider checks whose name contains this substring
  --interval <seconds>  poll interval in seconds (default: ${INTERVAL})
  --timeout <minutes>   give up after this many minutes (default: ${TIMEOUT})
  --state-file <path>   snapshot file for restart safety
                        (default: \${TMPDIR:-/tmp}/watch-checks-<uid>/watch-checks-<repo>-<pr>.state)
  --completion-grace <seconds>
                        require the board to stay complete for this long before
                        reporting completion (default: ${COMPLETION_GRACE}); use this
                        when tests were just triggered and need time to register
  --expect <list>       comma-separated check entries that must appear on the board
                        before completion is accepted (e.g. jobs you just triggered
                        with /test). An entry is a name substring, or
                        "name@<current link>" for a re-triggered job: then only a
                        DIFFERENT link (a new execution) satisfies it.
  --expect-since <RFC3339 UTC>
                        an expected check only counts once its execution started at or
                        after this timestamp (e.g. when you posted /test), so a
                        pre-existing terminal result for a rerun job does not satisfy
                        the expectation
  -h, --help            show this help
EOF
}

is_positive_integer() {
  case "${1:-}" in
    '' | *[!0-9]*) return 1 ;;
  esac
  [ "$1" -gt 0 ]
}

is_non_negative_integer() {
  case "${1:-}" in
    '' | *[!0-9]*) return 1 ;;
  esac
  return 0
}

if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then
  usage
  exit 0
fi

if [ $# -lt 1 ]; then
  usage >&2
  exit 2
fi

PR_NUMBER="$1"
shift

while [ $# -gt 0 ]; do
  # Every supported option takes a value; reject a dangling one up front.
  case "$1" in
    --repo | --only | --interval | --timeout | --state-file | --completion-grace | --expect | --expect-since)
      if [ $# -lt 2 ]; then
        echo "error: $1 requires a value" >&2
        usage >&2
        exit 2
      fi
      ;;
  esac
  case "$1" in
    --repo) REPO="$2" ;;
    --only) ONLY="$2" ;;
    --interval) INTERVAL="$2" ;;
    --timeout) TIMEOUT="$2" ;;
    --state-file) STATE_FILE="$2" ;;
    --completion-grace) COMPLETION_GRACE="$2" ;;
    --expect) EXPECT="$2" ;;
    --expect-since) EXPECT_SINCE="$2" ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift 2
done

if ! is_positive_integer "$PR_NUMBER"; then
  echo "error: PR number must be a positive integer, got: ${PR_NUMBER}" >&2
  usage >&2
  exit 2
fi
if ! is_positive_integer "$INTERVAL"; then
  echo "error: --interval must be a positive integer, got: ${INTERVAL}" >&2
  usage >&2
  exit 2
fi
if ! is_positive_integer "$TIMEOUT"; then
  echo "error: --timeout must be a positive integer, got: ${TIMEOUT}" >&2
  usage >&2
  exit 2
fi
if ! is_non_negative_integer "$COMPLETION_GRACE"; then
  echo "error: --completion-grace must be a non-negative integer, got: ${COMPLETION_GRACE}" >&2
  usage >&2
  exit 2
fi

# Bash arithmetic treats leading-zero constants as octal (e.g. 010 == 8, 08 is
# invalid); normalize to base 10 so padded values behave as decimal.
TIMEOUT=$((10#$TIMEOUT))
COMPLETION_GRACE=$((10#$COMPLETION_GRACE))

if [ -z "$STATE_FILE" ]; then
  # Keep the snapshot out of a predictable path in the shared temporary
  # directory: a pre-planted symlink there could redirect the write. A
  # user-owned 0700 directory prevents that.
  state_dir="${TMPDIR:-/tmp}/watch-checks-${UID}"
  # A symlink at this predictable path could redirect the chmod or the
  # snapshot write; a legitimate state directory is never a symlink.
  if [ -L "$state_dir" ]; then
    echo "error: state directory ${state_dir} is a symlink" >&2
    exit 4
  fi
  if [ -e "$state_dir" ]; then
    if [ ! -d "$state_dir" ] || [ ! -O "$state_dir" ]; then
      echo "error: state directory ${state_dir} is not a directory owned by you" >&2
      exit 4
    fi
  elif ! mkdir -m 700 "$state_dir"; then
    echo "error: cannot create state directory ${state_dir}" >&2
    exit 4
  fi
  chmod 700 "$state_dir"
  STATE_FILE="${state_dir}/watch-checks-${REPO//\//-}-${PR_NUMBER}.state"
fi

echo "Watching checks on ${REPO}#${PR_NUMBER} (interval ${INTERVAL}s, timeout ${TIMEOUT}m)"

ERR_FILE="$(mktemp)"
trap 'rm -f "$ERR_FILE"' EXIT

# Populates RAW with the `gh pr checks --json name,bucket,link,startedAt` output and
# returns 0 on a successful poll. `gh pr checks` exits non-zero when any check
# has failed; that is still a successful poll. An empty output combined with
# the "no checks reported" error is a valid empty result; any other error
# means the query itself failed and is reported as a poll failure. When a
# timeout implementation is available (timeout, or gtimeout from coreutils on
# macOS), the call is bounded by the remaining timeout budget (gh itself has
# no request timeout, so a stalled connection could otherwise block the
# watcher indefinitely); a cut-off call counts as a failed poll. The JSON
# output is used because the plain text renderer collapses the cancel bucket
# into "fail".
RAW=""
BOUND_CMD=""
if command -v timeout >/dev/null 2>&1; then
  BOUND_CMD="timeout"
elif command -v gtimeout >/dev/null 2>&1; then
  BOUND_CMD="gtimeout"
else
  echo "warning: neither timeout nor gtimeout found; gh calls are NOT bounded, so a stalled" >&2
  echo "connection can block this watcher past --timeout. Install coreutils (gtimeout) to bound them." >&2
fi
poll_checks() {
  local budget=$((deadline - SECONDS))
  # Cap each call independently: a normal poll takes seconds, and a stalled
  # call must be cut quickly so the retry logic can engage, not only when the
  # session deadline approaches.
  if [ "$budget" -gt 120 ]; then
    budget=120
  fi
  if [ "$budget" -lt 1 ]; then
    budget=1
  fi
  local rc=0
  if [ -n "$BOUND_CMD" ]; then
    RAW="$("$BOUND_CMD" "$budget" gh -R "$REPO" pr checks "$PR_NUMBER" --json name,bucket,link,startedAt 2>"$ERR_FILE")" || rc=$?
  else
    RAW="$(gh -R "$REPO" pr checks "$PR_NUMBER" --json name,bucket,link,startedAt 2>"$ERR_FILE")" || rc=$?
  fi
  if [ "$rc" -eq 124 ]; then
    echo "gh pr checks timed out (budget ${budget}s)" >"$ERR_FILE"
    return 1
  fi
  if [ -n "$RAW" ]; then
    return 0
  fi
  if grep -q "no checks reported on the" "$ERR_FILE" 2>/dev/null; then
    return 0
  fi
  return 1
}

# Render RAW (gh's JSON check list) as "name<TAB>bucket<TAB>link<TAB>startedAt"
# rows. Buckets are pass, fail, pending, skipping or cancel; startedAt is an
# RFC3339 UTC timestamp (lexicographically comparable).
check_rows() {
  printf '%s\n' "$RAW" | jq -r '.[] | [.name, .bucket, .link, (.startedAt // "")] | @tsv'
}

# Terminal check rows considered under --only, as "name<TAB>bucket<TAB>link".
# The link identifies the execution, so a result from a new run (e.g. after a
# retest or a new commit) differs from a saved snapshot row with the same name
# and bucket and is reported again; it also gives the caller the run link for
# triage. "cancel" (e.g. a run aborted by a newer push) is treated as a
# terminal, failure-like state; "skipping" is terminal but informational. The
# --only filter matches the check NAME as a literal substring only, so URLs in
# other columns cannot match.
terminal_rows() {
  check_rows |
    awk -F'\t' -v only="$ONLY" \
      '($2 == "pass" || $2 == "fail" || $2 == "cancel" || $2 == "skipping") && (only == "" || index($1, only) > 0) {print $1 "\t" $2 "\t" $3}' |
    sort
}

# Whether any considered check is still pending.
has_pending() {
  check_rows |
    awk -F'\t' -v only="$ONLY" \
      '$2 == "pending" && (only == "" || index($1, only) > 0) {found = 1} END {exit !found}'
}

# Number of considered checks (any state). Completion requires a non-empty
# considered board: an empty poll result ("no checks reported") or a board with
# no rows matching --only must not be reported as complete.
considered_count() {
  check_rows |
    awk -F'\t' -v only="$ONLY" \
      'length($0) > 0 && (only == "" || index($1, only) > 0) {n++} END {print n + 0}'
}

all_terminal() {
  [ "$(considered_count)" -gt 0 ] && ! has_pending
}

# Whether every --expect entry matches at least one check on the board.
# Completion is gated on this so that newly triggered jobs (which can take
# minutes to register) are not missed just because the old board looked
# complete. An entry is either "name-substring" or "name-substring@link":
#  - plain entries are satisfied by a matching check whose execution started
#    at or after --expect-since; Prow rows report no start time (the zero
#    value "0001-01-01T00:00:00Z"), which cannot be filtered, so they count.
#  - "@link" entries (the check's CURRENT link, for re-triggered jobs) are
#    only satisfied by a matching check with a DIFFERENT link, i.e. evidence
#    of a new execution — this also covers Prow reruns and executions that
#    finish before the first poll.
all_expected_present() {
  [ -z "$EXPECT" ] && return 0
  local spec name oldlink
  local IFS=','
  for spec in $EXPECT; do
    name="${spec%%@*}"
    oldlink=""
    case "$spec" in
      *@*) oldlink="${spec#*@}" ;;
    esac
    if ! check_rows | awk -F'\t' -v e="$name" -v since="$EXPECT_SINCE" -v old="$oldlink" \
      'index($1, e) > 0 && ((old != "" && $3 != old) || (old == "" && (since == "" || $4 == "" || $4 == "0001-01-01T00:00:00Z" || $4 >= since))) {found = 1} END {exit !found}'; then
      return 1
    fi
  done
  return 0
}

snapshot_lines() {
  if [ -n "$1" ]; then printf '%s\n' "$1"; fi
}

# Rows added to the snapshot, including the URL for triage.
added_terminal() {
  diff <(snapshot_lines "$prev") <(snapshot_lines "$1") | grep '^>' | sed 's/^> //'
}

# Persist the snapshot so a restarted watcher resumes from it. A failed save
# would silently break restart safety, so treat it as fatal.
save_state() {
  if ! printf '%s' "$1" >"$STATE_FILE" 2>/dev/null; then
    echo "error: cannot write state file ${STATE_FILE}; restart safety is broken" >&2
    exit 4
  fi
}

prev=""
baseline_set=0

# Resume from a previous watcher's snapshot so checks that went terminal
# between watchers are still reported. The snapshot may legitimately be empty
# (all checks were pending when it was saved), so test for existence, not size.
if [ -f "$STATE_FILE" ]; then
  prev="$(cat "$STATE_FILE")"
  baseline_set=1
  echo "Resuming from snapshot in ${STATE_FILE}"
fi

consecutive_failures=0
deadline=$((TIMEOUT * 60))
SECONDS=0
# SECONDS value when the board was first seen complete in this stretch, -1 if
# it is not complete (0 is a valid observation time). Used for
# --completion-grace.
complete_since=-1

# Sleep for the poll interval, but never past the deadline: a long interval
# must not extend the effective timeout.
sleep_until_next_poll() {
  local remaining=$((deadline - SECONDS))
  if [ "$remaining" -gt "$INTERVAL" ]; then
    remaining=$INTERVAL
  fi
  if [ "$remaining" -gt 0 ]; then
    sleep "$remaining"
  fi
}

while ((SECONDS < deadline)); do
  # Timestamp the poll start: the board reflects the moment the request was
  # made, not when gh returns, so the completion grace must be measured from
  # here.
  poll_started=$SECONDS
  if ! poll_checks; then
    consecutive_failures=$((consecutive_failures + 1))
    echo "warning: gh pr checks failed (${consecutive_failures}/${MAX_POLL_FAILURES}): $(cat "$ERR_FILE")" >&2
    if [ "$consecutive_failures" -ge "$MAX_POLL_FAILURES" ]; then
      echo "error: giving up after ${MAX_POLL_FAILURES} consecutive failed polls" >&2
      exit 3
    fi
    sleep_until_next_poll
    continue
  fi
  consecutive_failures=0

  if all_terminal && all_expected_present; then
    if [ "$complete_since" -lt 0 ]; then
      # The board was fetched at some point during the call, so start the
      # grace only after the observation returned; comparing against later
      # polls' start times keeps the final request's latency out of the
      # measurement. Both choices bias toward waiting longer, never less.
      complete_since=$SECONDS
    fi
    if [ "$COMPLETION_GRACE" -le 0 ] || ((poll_started - complete_since >= COMPLETION_GRACE)); then
      completion_ok=1
    else
      completion_ok=0
    fi
  else
    complete_since=-1
    completion_ok=0
  fi

  cur="$(terminal_rows)"
  if [ "$baseline_set" -eq 0 ]; then
    prev="$cur"
    baseline_set=1
    save_state "$prev"
    # Fresh start (no state file): surface failures that are already terminal
    # so they get triaged instead of silently becoming part of the baseline.
    # A resumed watcher does not do this; it reports only results that are new
    # since its saved snapshot.
    fails="$(printf '%s\n' "$cur" | awk -F'\t' '$2 == "fail" || $2 == "cancel"')"
    if [ -n "$fails" ]; then
      echo "=== ALREADY-TERMINAL FAILURE(S) AT WATCHER START ==="
      echo "$fails"
      if [ "$completion_ok" -eq 1 ]; then
        echo "=== ALL CHECKS TERMINAL ==="
      fi
      exit 0
    fi
  else
    added="$(added_terminal "$cur")"
    if [ -n "$added" ]; then
      echo "=== NEW TERMINAL CHECK RESULT(S) ==="
      echo "$added"
      save_state "$cur"
      if [ "$completion_ok" -eq 1 ]; then
        echo "=== ALL CHECKS TERMINAL ==="
      fi
      exit 0
    fi
    # No new terminal results: adopt the current snapshot (it may have lost
    # rows, e.g. a check going back to pending for a rerun) and keep waiting.
  fi
  # Signal completion when nothing is pending anymore, so the caller can give
  # a final summary instead of waiting for the timeout (this also covers a
  # fresh watcher starting against an already-complete board). With
  # --completion-grace, the board must first stay complete that long, so
  # freshly triggered tests still have time to register.
  if [ "$completion_ok" -eq 1 ]; then
    echo "=== ALL CHECKS TERMINAL ==="
    save_state "$cur"
    exit 0
  fi
  prev="$cur"
  save_state "$prev"
  sleep_until_next_poll
done

echo "Timed out after ${TIMEOUT}m with no new terminal results (snapshot kept in ${STATE_FILE})"
exit 1
