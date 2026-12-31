#!/usr/bin/env bash
#
# Checks that the lines a PR adds to CHANGELOG.md are in the right section.
#
# Local run:
#
#   scripts/ci/check-changelog-placement.sh <base ref or sha> <target branch>
#
set -euo pipefail

if [[ "$#" -ne 2 ]]; then
    echo >&2 "Usage: $0 <base ref or sha> <target branch>"
    exit 2
fi

BASE="$1"
TARGET_BRANCH="$2"

# Prints the line numbers, in the HEAD version of CHANGELOG.md, of lines inserted since the merge base.
# Only pure insertions count (old range count 0), so edits of existing lines are ignored.
added_line_numbers() {
    git diff --no-ext-diff --no-color --unified=0 "${BASE}...HEAD" -- ':/CHANGELOG.md' | awk '
        /^@@ / {
            split(substr($2, 2), old, ",")
            if (old[2] != "0") next
            split(substr($3, 2), range, ",")
            count = range[2] == "" ? 1 : range[2]
            for (i = 0; i < count; i++) print range[1] + i
        }'
}

# Prints "<line number> <section heading>" for the first non-blank added line of each section.
# The heading is empty for lines above the first section.
added_sections() {
    git show HEAD:CHANGELOG.md | awk '
        NR == FNR { added[$1]; next }
        /^## \[/ { section = $0 }
        NF && (FNR in added) && !(section in seen) { seen[section]; print FNR, section }
    ' <(echo "$added") -
}

git merge-base "$BASE" HEAD >/dev/null 2>&1 || {
    echo >&2 "needs full history (fetch-depth: 0): no merge base between $BASE and HEAD"
    exit 2
}

added="$(added_line_numbers)"
[[ -n "$added" ]] || exit 0

sections="$(added_sections)"
[[ -n "$sections" ]] || exit 0

case "$TARGET_BRANCH" in
master | main)
    status=0
    while read -r line section; do
        [[ "$section" != "## [NEXT RELEASE]" ]] || continue
        echo "::error file=CHANGELOG.md,line=${line}::New CHANGELOG.md entries go under ## [NEXT RELEASE];" \
            "found additions ${section:+under }${section:-above the first release heading} at line ${line}."
        status=1
    done <<<"$sections"
    exit "$status"
    ;;
release-*)
    echo "::warning file=CHANGELOG.md,line=${sections%% *}::Entries are not added to patch-release changelogs" \
        "because they cause merge conflicts. Wait for the start-release workflow to create the section," \
        "then rebase and add the entry."
    ;;
esac
