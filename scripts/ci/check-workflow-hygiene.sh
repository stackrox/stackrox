#!/usr/bin/env bash

# Checks GitHub workflow and action files for unpinned runners and missing permissions.
#
# Usage: check-workflow-hygiene.sh [<base ref>]
# The base ref can also be set with BASE_REF. It defaults to origin/master.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)"
cd "$ROOT"

base_ref="${1:-${BASE_REF:-origin/master}}"
workflows=':(glob).github/workflows/*.y*ml'
actions=':(glob).github/actions/**/action.y*ml'
failed=0

# Succeeds if permissions is set at top level or in every job. Nesting is read from indentation.
has_permissions() {
    awk '
        /^[[:space:]]*(#|$)/ { next }
        /^permissions:/ { top = 1 }
        /^[^ ]/ { in_jobs = /^jobs:/; next }
        !in_jobs { next }
        { indent = match($0, /[^ ]/) }
        !job_indent { job_indent = indent }
        indent == job_indent { jobs++; key_indent = 0; next }
        !key_indent { key_indent = indent }
        indent == key_indent && /^ *permissions:/ { covered++ }
        END { exit !(top || (jobs > 0 && covered == jobs)) }
    ' "$1"
}

# git grep exits with 1 when nothing matches, anything higher is a real error.
unpinned="$(git grep -nE '^[[:space:]]*(-[[:space:]]+)?runs-on:[^#]*ubuntu-latest([^[:alnum:]_-]|$)' \
    -- "$workflows" "$actions")" || [[ $? -eq 1 ]]
while IFS=: read -r file line _; do
    [[ -n "$file" ]] || continue
    echo "${file}:${line}: runs-on uses ubuntu-latest. Pin a version such as ubuntu-24.04 so jobs don't break when GitHub moves the latest label."
    failed=1
done <<< "$unpinned"

# Only changed workflows are checked, so existing ones can get permissions over time.
merge_base="$(git merge-base "$base_ref" HEAD)"
changed="$(git diff --name-only --no-renames --diff-filter=d "$merge_base" -- "$workflows")"
while IFS= read -r file; do
    [[ -n "$file" ]] || continue
    if ! has_permissions "$file"; then
        echo "${file}: no permissions at top level or in every job. Add a least-privilege permissions block (e.g. contents: read)."
        failed=1
    fi
done <<< "$changed"

exit "$failed"
