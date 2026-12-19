#!/usr/bin/env bash

# Checks GitHub workflow and action files for ubuntu-latest runners, and workflow files for
# missing permissions and permissions: write-all.
#
# Usage: check-workflow-hygiene.sh [--update-baseline] [<repo root>]
#
# Files listed in workflow-hygiene-baseline.txt are exempt from the permissions check they are
# listed for. --update-baseline regenerates that list from the current workflow files.

set -euo pipefail

update_baseline=false
if [[ "${1:-}" == "--update-baseline" ]]; then
    update_baseline=true
    shift
fi
cd "${1:-"$(dirname "${BASH_SOURCE[0]}")/../.."}"

if ! command -v yq > /dev/null; then
    echo "ERROR: yq command not found. Please install yq (https://github.com/mikefarah/yq)." >&2
    exit 1
fi

baseline=scripts/ci/workflow-hygiene-baseline.txt
failed=0

# Prints the line of each runs-on value that contains ubuntu-latest. For jobs that take runs-on from
# the matrix, also prints the matrix lines that contain it.
unpinned_runner_lines() {
    yq eval '
        explode(.) |
        (
            (.. | select(tag == "!!map") | select(has("runs-on")) | .["runs-on"]),
            (.jobs[] | select([.["runs-on"] | .. | select(tag == "!!str") | select(test("matrix"))] | length > 0) | .strategy.matrix)
        ) |
        .. | select(tag == "!!str") | select(test("(?i)(^|[^[:alnum:]_-])ubuntu-latest([^[:alnum:]_-]|$)")) | line
    ' "$1" | sort -nu
}

# Prints true if permissions is set at top level or in every job.
has_permissions() {
    yq eval '
        explode(.) |
        .permissions != null or
            ((.jobs | length) > 0 and ([.jobs[] | select(.permissions == null)] | length) == 0)
    ' "$1"
}

# Prints true if permissions is write-all, in any case, at top level or in any job.
has_write_all() {
    yq eval 'explode(.) | [.permissions, .jobs[].permissions] | any_c(tag == "!!str" and downcase == "write-all")' "$1"
}

in_baseline() {
    [[ -f "$baseline" ]] && grep -qxF "$1 $2" "$baseline"
}

# Usage: check_permissions <baseline check name> <file> <true if the file violates it> <message>
check_permissions() {
    local check="$1" file="$2" violation="$3" message="$4"
    if [[ "$violation" == true ]]; then
        if [[ "$update_baseline" == true ]]; then
            echo "$check $file" >> "$new_baseline"
        elif ! in_baseline "$check" "$file"; then
            echo "${file}: ${message}"
            failed=1
        fi
    elif [[ "$update_baseline" == false ]] && in_baseline "$check" "$file"; then
        echo "NOTICE: ${file} no longer needs its '${check}' entry. Remove it from ${baseline}."
    fi
}

shopt -s nullglob
workflows=(.github/workflows/*.yml .github/workflows/*.yaml)
if [[ ${#workflows[@]} -eq 0 ]]; then
    echo "ERROR: no workflow files found in $PWD/.github/workflows." >&2
    exit 1
fi

if [[ "$update_baseline" == true ]]; then
    new_baseline="$(mktemp)"
    trap 'rm -f "$new_baseline"' EXIT
fi

for file in "${workflows[@]}"; do
    # Assigned separately so that a yq error, such as invalid YAML, stops the script.
    permissions="$(has_permissions "$file")"
    write_all="$(has_write_all "$file")"
    missing=true
    [[ "$permissions" != true ]] || missing=false
    check_permissions missing-permissions "$file" "$missing" \
        "no permissions at top level or in every job. Add a least-privilege permissions block (e.g. contents: read)."
    check_permissions write-all "$file" "$write_all" \
        "permissions: write-all grants every scope. List only the scopes the workflow needs."
done

if [[ "$update_baseline" == true ]]; then
    {
        echo "# Existing workflow files that are exempt from a check in check-workflow-hygiene.sh."
        echo "# Each line is '<check> <file>', where check is missing-permissions or write-all."
        echo "# Do not add new files. Generated with: scripts/ci/check-workflow-hygiene.sh --update-baseline"
        LC_ALL=C sort "$new_baseline"
    } > "$baseline"
    exit 0
fi

if [[ -f "$baseline" ]]; then
    while read -r check file; do
        [[ -n "$check" && "$check" != "#"* ]] || continue
        [[ -f "$file" ]] || echo "NOTICE: ${file} no longer exists. Remove it from ${baseline}."
    done < "$baseline"
fi

actions="$(find .github/actions -name 'action.y*ml' 2> /dev/null | LC_ALL=C sort || true)"
while IFS= read -r file; do
    [[ -n "$file" ]] || continue
    lines="$(unpinned_runner_lines "$file")"
    for line in $lines; do
        echo "${file}:${line}: runs-on uses ubuntu-latest. Pin a version such as ubuntu-24.04 so jobs don't break when GitHub moves the latest label."
        failed=1
    done
done <<< "$(printf '%s\n' "${workflows[@]}" "$actions")"

exit "$failed"
