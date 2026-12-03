#!/usr/bin/env bash
# Regression tests for watch-checks.sh, using a fake gh on PATH.
#
# Usage:
#   .claude/skills/babysit-ci/test-watch-checks.sh          # full run (~10 min)
#   QUICK=1 .claude/skills/babysit-ci/test-watch-checks.sh  # skip the slow timing tests (~7 min)
#
# Several behavior tests legitimately take a full minute each: the script's
# --timeout unit is whole minutes (minimum 1), and those tests verify the
# timeout and grace semantics by waiting it out.
#
# Exits 0 when every check passes, 1 otherwise. No cluster or network needed:
# the fake gh serves check boards from fixture files in a temp directory.
set -u

SCRIPT="$(cd "$(dirname "$0")" && pwd)/watch-checks.sh"
WORK="$(mktemp -d)"
FAKE_GH="$WORK/gh"
export PATH="$WORK:$PATH"

pass=0
fail=0

check() { # check <name> <expected-exit> <actual-exit>
  if [ "$2" = "$3" ]; then
    pass=$((pass + 1))
    echo "PASS: $1"
  else
    fail=$((fail + 1))
    echo "FAIL: $1 (expected exit $2, got $3)"
    echo "${out:-}"
  fi
}

expect_out() { # expect_out <name> <grep-pattern> [negated]
  if [ "${3:-}" = negated ]; then
    if ! echo "${out:-}" | grep -q -- "$2"; then
      pass=$((pass + 1)); echo "PASS: $1"
    else
      fail=$((fail + 1)); echo "FAIL: $1"; echo "${out:-}"
    fi
  else
    if echo "${out:-}" | grep -q -- "$2"; then
      pass=$((pass + 1)); echo "PASS: $1"
    else
      fail=$((fail + 1)); echo "FAIL: $1"; echo "${out:-}"
    fi
  fi
}

slow_test() { # skip the ~60s timing tests in QUICK mode
  [ -n "${QUICK:-}" ] && return 1
  return 0
}

# Fixture helpers: rows are TSV "name<TAB>bucket<TAB>link<TAB>startedAt".
row() { printf '%s\t%s\t%s\t%s\n' "$1" "$2" "${3:-}" "${4:-}"; }
# Snapshot rows are TSV "name<TAB>bucket<TAB>link" and must be in sorted order.
srow() { printf '%s\t%s\t%s\n' "$1" "$2" "$3"; }

# Fake gh: each invocation prints the next fixture from $WORK/seq/<n> (as
# gh --json name,bucket,link,startedAt), consuming it via a counter. Optional
# sidecar files: <n>.slow (sleep its content's seconds before responding),
# <n>.err (stderr), <n>.exit (exit status). When the sequence is exhausted,
# the last state is held (like steady-state CI).
cat >"$FAKE_GH" <<EOF
#!/usr/bin/env bash
n="\$(cat "$WORK/counter" 2>/dev/null || echo 1)"
echo "\$((n + 1))" >"$WORK/counter"
f=""
for ((m = n; m >= 1; m--)); do
  if [ -f "$WORK/seq/\$m" ] || [ -f "$WORK/seq/\$m.err" ] || [ -f "$WORK/seq/\$m.slow" ]; then
    f="$WORK/seq/\$m"
    break
  fi
done
[ -n "\$f" ] || exit 0
[ -f "\$f.slow" ] && sleep "\$(cat "\$f.slow")"
[ -s "\$f" ] && jq -R -s -c 'split("\n") | map(select(length > 0)) | map(split("\t")) | map({name: .[0], bucket: .[1], link: .[2], startedAt: .[3]})' <"\$f"
[ -f "\$f.err" ] && cat "\$f.err" >&2
[ -f "\$f.exit" ] && exit "\$(cat "\$f.exit")"
exit 0
EOF
chmod +x "$FAKE_GH"

reset_seq() {
  rm -rf "$WORK/seq" "$WORK/counter"
  mkdir -p "$WORK/seq"
  echo 1 >"$WORK/counter"
}

# --- 1: argument validation ---
reset_seq
out="$("$SCRIPT" 1 --timeout abc 2>&1)"; check "bad --timeout rejected" 2 $?
out="$("$SCRIPT" 1 --timeoutx 2>&1)"; check "unknown option rejected" 2 $?
out="$("$SCRIPT" 1 --completion-grace -5 2>&1)"; check "negative grace rejected" 2 $?

# --- 2: baseline then new pass reported ---
reset_seq
{ row go pending u; } >"$WORK/seq/1"
{ row go pending u; } >"$WORK/seq/2"
{ row go pass u; } >"$WORK/seq/3"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s2.state" 2>&1)"
check "new pass reported, exit 0" 0 $?
expect_out "delta contains the pass row" "go	pass"
if grep -q "go	pass" "$WORK/s2.state"; then
  pass=$((pass+1)); echo "PASS: state updated"
else
  fail=$((fail+1)); echo "FAIL: state not updated"
fi

# --- 3: rerun cycle fail -> pending -> fail is reported ---
reset_seq
{ srow go fail u; } >"$WORK/s3.state"
{ row go fail u; row lint pending u9; } >"$WORK/seq/1"
{ row go pending u; row lint pending u9; } >"$WORK/seq/2"
{ row go pending u; row lint pending u9; } >"$WORK/seq/3"
{ row go fail u; row lint pending u9; } >"$WORK/seq/4"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s3.state" 2>&1)"
check "re-failure after rerun reported" 0 $?
expect_out "delta contains the re-failure" "go	fail"
# The fake gh's counter shows how many polls ran: 5 means the watcher polled
# through all four fixtures (reporting only after the re-failure at fixture 4)
# instead of exiting early on the seeded failure.
if [ "$(cat "$WORK/counter")" -eq 5 ]; then
  pass=$((pass+1)); echo "PASS: watcher polled through the rerun cycle"
else
  fail=$((fail+1)); echo "FAIL: watcher exited after $(( $(cat "$WORK/counter") - 1 )) polls"
fi

# --- 4: restart safety (resume from snapshot, report in-between result) ---
reset_seq
{ row go pass u1; row prow pending u9; } >"$WORK/seq/1"
{ row go pass u1; row style pass u2; row prow pending u9; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s4a.state" 2>&1)"
check "first run reports style pass" 0 $?
{ row go pass u1; row style pass u2; row go-bench fail u3; row prow pending u9; } >"$WORK/seq/3"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s4a.state" 2>&1)"
check "restart reports in-between result" 0 $?
expect_out "in-between failure reported on restart" "go-bench	fail"
expect_out "resume notice printed" "Resuming from snapshot"

# --- 5: repeated poll failures exit 3 with diagnostic ---
reset_seq
for i in 1 2 3 4 5 6 7 8; do
  : >"$WORK/seq/$i"
  echo "gh: authentication failed" >"$WORK/seq/$i.err"
  echo 1 >"$WORK/seq/$i.exit"
done
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s5.state" 2>&1)"
check "repeated poll failures exit 3" 3 $?
expect_out "diagnostic surfaced" "authentication failed"

# --- 6: benign no-checks result is a valid empty baseline ---
reset_seq
for i in 1 2 3; do
  : >"$WORK/seq/$i"
  echo "no checks reported on the 'branch' branch" >"$WORK/seq/$i.err"
  echo 1 >"$WORK/seq/$i.exit"
done
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s6.state" 2>&1)"
check "benign no-checks -> timeout exit 1" 1 $?

# --- 7: --only matches names only; failure then re-pass reported ---
reset_seq
{ row go pass u1; row ci/prow/x fail u2; } >"$WORK/seq/1"
{ row go pass u1; row ci/prow/x pending u2; } >"$WORK/seq/2"
{ row go pass u1; row ci/prow/x pass u2; } >"$WORK/seq/3"
out="$("$SCRIPT" 42 --only ci/prow --interval 1 --timeout 2 --state-file "$WORK/s7.state" 2>&1)"
check "fresh start reports pre-existing prow failure" 0 $?
expect_out "prow failure in fresh report" "ci/prow/x	fail"
out="$("$SCRIPT" 42 --only ci/prow --interval 1 --timeout 2 --state-file "$WORK/s7.state" 2>&1)"
check "resumed --only watcher reports prow re-pass" 0 $?
expect_out "prow re-pass in delta" "ci/prow/x	pass"

# --- 8: empty state file is a valid snapshot ---
reset_seq
: >"$WORK/s8.state"
{ row go pass u1; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s8.state" 2>&1)"
check "empty snapshot resumed, in-between result reported" 0 $?
expect_out "result vs empty snapshot reported" "go	pass"
expect_out "resume notice for empty snapshot" "Resuming from snapshot"

# --- 9: unwritable state file exits 4 ---
reset_seq
{ row go pass u1; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/no-such-dir/x.state" 2>&1)"
check "unwritable state file exits 4" 4 $?
expect_out "write error surfaced" "cannot write state file"

# --- 10: fresh start reports pre-existing failures ---
reset_seq
{ row go pass u1; row style fail u2; } >"$WORK/seq/1"
{ row go pass u1; row style fail u2; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s10.state" 2>&1)"
check "fresh start reports pre-existing failure" 0 $?
expect_out "pre-existing failure surfaced" "style	fail"

# --- 11: resumed watcher with complete board signals completion, no re-report ---
reset_seq
{ srow ci/prow/job pass u-old; srow go pass u; } >"$WORK/s11.state"
{ row go pass u; row ci/prow/job pass u-old; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s11.state" 2>&1)"
check "resumed watcher signals completion" 0 $?
expect_out "completion signaled" "ALL CHECKS TERMINAL"
expect_out "no re-report of saved rows" "NEW TERMINAL" negated

# --- 12: fresh all-passed board signals completion ---
reset_seq
{ row go pass u1; row style pass u2; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s12.state" 2>&1)"
check "fresh all-passed completion" 0 $?
expect_out "all-passed completion signaled" "ALL CHECKS TERMINAL"

# --- 13: pending checks keep the watcher waiting ---
reset_seq
{ row go pass u1; row style pending u2; } >"$WORK/seq/1"
{ row go pass u1; row style pending u2; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s13.state" 2>&1)"
check "pending check -> timeout, no completion" 1 $?
expect_out "no completion while pending" "ALL CHECKS TERMINAL" negated

# --- 14: --only with no matching checks keeps waiting ---
reset_seq
{ row go pass u1; row style pass u2; } >"$WORK/seq/1"
{ row go pass u1; row style pass u2; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --only ci/prow --interval 1 --timeout 1 --state-file "$WORK/s14.state" 2>&1)"
check "empty filtered board -> timeout, no completion" 1 $?
expect_out "no completion for empty filtered board" "ALL CHECKS TERMINAL" negated

# --- 15: same-name check failing in a new run is reported on resume ---
reset_seq
{ srow go fail u1; } >"$WORK/s15.state"
{ row go fail u2; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s15.state" 2>&1)"
check "new-execution failure reported on resume" 0 $?
expect_out "new-execution failure reported" "go	fail"

# --- 16: --only matches the check name only, literally ---
# The row's NAME omits "stackrox" while its LINK contains it: name-only
# filtering must leave no considered checks (timeout, exit 1), while link
# matching would complete the board (exit 0) and fail the assertions.
reset_seq
{ row go pass "https://github.com/stackrox/stackrox/run/1"; } >"$WORK/seq/1"
{ row go pass "https://github.com/stackrox/stackrox/run/1"; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --only stackrox --interval 1 --timeout 1 --state-file "$WORK/s16.state" 2>&1)"
check "URL-only match not counted as considered check" 1 $?
expect_out "no completion on URL-only match" "ALL CHECKS TERMINAL" negated

# --- 17: grace longer than timeout defers completion ---
reset_seq
{ row go pass u1; } >"$WORK/seq/1"
{ row go pass u1; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --completion-grace 999 --state-file "$WORK/s17.state" 2>&1)"
check "grace longer than timeout -> no completion" 1 $?
expect_out "grace defers completion" "ALL CHECKS TERMINAL" negated

# --- 18: small grace completes after the board stays stable ---
reset_seq
{ srow go pass u; } >"$WORK/s18.state"
{ row go pass u; } >"$WORK/seq/1"
{ row go pass u; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --completion-grace 2 --state-file "$WORK/s18.state" 2>&1)"
check "completion after grace" 0 $?
expect_out "completion after grace signaled" "ALL CHECKS TERMINAL"

# --- 19: cancelled check reported as failure-like with URL ---
reset_seq
{ row go cancel "https://run/1"; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s19.state" 2>&1)"
check "cancelled check reported at fresh start" 0 $?
expect_out "cancel reported with URL" "go	cancel	https://run/1"

# --- 20: default state dir is a user-owned 0700 directory ---
# Isolated via a test-local TMPDIR so it never touches the real default
# state directory shared with live watcher sessions.
reset_seq
mkdir -p "$WORK/tmpdir20"
{ row go pass u1; } >"$WORK/seq/1"
out="$(TMPDIR="$WORK/tmpdir20" "$SCRIPT" 42 --interval 1 --timeout 1 2>&1)"
check "default state dir run completes" 0 $?
d="$WORK/tmpdir20/watch-checks-${UID}"
if [ -d "$d" ] && [ -O "$d" ] && [ "$(stat -c %a "$d")" = "700" ]; then
  pass=$((pass+1)); echo "PASS: default state dir is user-owned 0700"
else
  fail=$((fail+1)); echo "FAIL: default state dir wrong: $d ($(stat -c %a "$d" 2>/dev/null))"
fi

# --- 21: pending -> skipping transition is reported ---
reset_seq
{ row go pending u1; row other pending u2; } >"$WORK/seq/1"
{ row go skipping u1; row other pending u2; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 2 --state-file "$WORK/s21.state" 2>&1)"
check "pending -> skipping reported" 0 $?
expect_out "skipping transition reported" "go	skipping"

# --- 22: symlinked state dir is rejected ---
reset_seq
mkdir -p "$WORK/tmpdir"
ln -s /etc "$WORK/tmpdir/watch-checks-${UID}"
{ row go pass u1; } >"$WORK/seq/1"
out="$(TMPDIR="$WORK/tmpdir" "$SCRIPT" 42 --interval 1 --timeout 1 2>&1)"
check "symlinked state dir rejected" 4 $?
expect_out "symlink rejected with message" "symlink"

# --- 23: --expect gates completion until the job appears ---
reset_seq
{ srow go pass u; } >"$WORK/s23a.state"
{ row go pass u; } >"$WORK/seq/1"
{ row go pass u; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect ci/prow/new-job --state-file "$WORK/s23a.state" 2>&1)"
check "expected job absent -> timeout, no completion" 1 $?
expect_out "completion gated on expected job" "ALL CHECKS TERMINAL" negated
reset_seq
{ srow go pass u; } >"$WORK/s23b.state"
{ row go pass u; row ci/prow/new-job pass u2; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect ci/prow/new-job --state-file "$WORK/s23b.state" 2>&1)"
check "expected job present -> completion" 0 $?
expect_out "completion with expected job" "ALL CHECKS TERMINAL"

# --- 24: --expect-since rejects a pre-existing rerun result ---
reset_seq
{ srow ci/prow/job pass u-old; srow go pass u; } >"$WORK/s24a.state"
{ row go pass u; row ci/prow/job pass u-old "2026-12-01T00:00:00Z"; } >"$WORK/seq/1"
{ row go pass u; row ci/prow/job pass u-old "2026-12-01T00:00:00Z"; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect ci/prow/job --expect-since 2026-12-02T12:00:00Z --state-file "$WORK/s24a.state" 2>&1)"
check "old execution does not satisfy expect-since" 1 $?
expect_out "pre-existing result rejected" "ALL CHECKS TERMINAL" negated
reset_seq
{ srow go pass u; } >"$WORK/s24b.state"
{ row go pass u; row ci/prow/job pass u-new "2026-12-02T12:05:00Z"; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect ci/prow/job --expect-since 2026-12-02T12:00:00Z --state-file "$WORK/s24b.state" 2>&1)"
check "new execution satisfies expect-since" 0 $?
expect_out "new execution accepted" "ALL CHECKS TERMINAL"

# --- 25: Prow rows (zero startedAt) always satisfy --expect-since ---
reset_seq
{ srow ci/prow/job pass u-old; srow go pass u; } >"$WORK/s25.state"
{ row go pass u; row ci/prow/job pass u-old "0001-01-01T00:00:00Z"; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect ci/prow/job --expect-since 2026-12-02T12:00:00Z --state-file "$WORK/s25.state" 2>&1)"
check "prow zero-timestamp satisfies expect-since" 0 $?
expect_out "prow zero-timestamp accepted" "ALL CHECKS TERMINAL"

# --- 26: @oldlink entry requires a new execution ---
reset_seq
{ srow ci/prow/job pass u-old; srow go pass u; } >"$WORK/s26a.state"
{ row go pass u; row ci/prow/job pass u-old "0001-01-01T00:00:00Z"; } >"$WORK/seq/1"
{ row go pass u; row ci/prow/job pass u-old "0001-01-01T00:00:00Z"; } >"$WORK/seq/2"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect "ci/prow/job@u-old" --state-file "$WORK/s26a.state" 2>&1)"
check "same link does not satisfy @oldlink entry" 1 $?
expect_out "old execution rejected by @oldlink" "ALL CHECKS TERMINAL" negated
reset_seq
{ srow ci/prow/job pass u-old; srow go pass u; } >"$WORK/s26b.state"
{ row go pass u; row ci/prow/job pass u-new "0001-01-01T00:00:00Z"; } >"$WORK/seq/1"
out="$("$SCRIPT" 42 --interval 1 --timeout 1 --expect "ci/prow/job@u-old" --state-file "$WORK/s26b.state" 2>&1)"
check "different link satisfies @oldlink entry" 0 $?
expect_out "new execution accepted by @oldlink" "ALL CHECKS TERMINAL"

# --- 27 (slow): a long interval must not extend the timeout ---
if slow_test; then
  reset_seq
  { row go pending u; } >"$WORK/seq/1"
  { row go pending u; } >"$WORK/seq/2"
  start=$SECONDS
  out="$("$SCRIPT" 42 --interval 3600 --timeout 1 --state-file "$WORK/s27.state" 2>&1)"
  rc=$?
  elapsed=$((SECONDS - start))
  check "long interval capped by timeout" 1 "$rc"
  if [ "$elapsed" -lt 120 ]; then
    pass=$((pass+1)); echo "PASS: timeout honored despite long interval (${elapsed}s)"
  else
    fail=$((fail+1)); echo "FAIL: long interval extended the timeout (${elapsed}s)"
  fi
fi

# --- 28 (slow): completion grace measured from poll START, not return time ---
if slow_test; then
  reset_seq
  { srow go pass u; } >"$WORK/s28.state"
  { row go pass u; } >"$WORK/seq/1"
  echo 8 >"$WORK/seq/2.slow"
  { row go pass u; } >"$WORK/seq/2"
  { row go pass u; } >"$WORK/seq/3"
  start=$SECONDS
  out="$("$SCRIPT" 42 --interval 1 --timeout 2 --completion-grace 5 --state-file "$WORK/s28.state" 2>&1)"
  rc=$?
  elapsed=$((SECONDS - start))
  check "grace from poll start completes" 0 "$rc"
  if [ "$elapsed" -ge 10 ]; then
    pass=$((pass+1)); echo "PASS: slow poll did not satisfy the grace (${elapsed}s)"
  else
    fail=$((fail+1)); echo "FAIL: grace measured from poll return (${elapsed}s)"
  fi
fi

# --- 29 (slow): a hung gh call is bounded by the remaining timeout ---
if slow_test; then
  if ! command -v timeout >/dev/null 2>&1 && ! command -v gtimeout >/dev/null 2>&1; then
    echo "SKIP: hung-call bounding test needs timeout or gtimeout (the watcher's documented fallback is unbounded without them)"
  else
    reset_seq
    echo 600 >"$WORK/seq/1.slow"
    start=$SECONDS
    out="$("$SCRIPT" 42 --interval 1 --timeout 1 --state-file "$WORK/s29.state" 2>&1)"
    rc=$?
    elapsed=$((SECONDS - start))
    check "hung gh call bounded -> timeout exit 1" 1 "$rc"
    if [ "$elapsed" -lt 300 ]; then
      pass=$((pass+1)); echo "PASS: hung call cut by budget (${elapsed}s)"
    else
      fail=$((fail+1)); echo "FAIL: hung call not bounded (${elapsed}s)"
    fi
    expect_out "timeout diagnostic surfaced" "timed out (budget"
  fi
fi

echo
echo "RESULTS: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
