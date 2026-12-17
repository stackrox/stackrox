#!/usr/bin/env bash
#
# Fails when knip finds an unused file that is not listed in unused-files-baseline.txt.
# The baseline lists files that were already unused when this check was added,
# and files added before a follow-up PR wires them up.
# Remove a line when its file is deleted or imported again.
#
set -euo pipefail
export LC_ALL=C

cd "$(dirname "$0")/.."
baseline="unused-files-baseline.txt"
unused="$(mktemp)"
sorted_baseline="$(mktemp)"
trap 'rm -f "$unused" "$sorted_baseline"' EXIT

npx --no-install knip --no-progress --no-config-hints --no-exit-code --reporter json |
    node -e 'for (const i of JSON.parse(require("fs").readFileSync(0, "utf8")).issues) if (i.files.length) console.log(i.file)' |
    sort >"$unused"
sort "$baseline" >"$sorted_baseline"

no_longer_unused="$(comm -13 "$unused" "$sorted_baseline")"
if [[ -n "$no_longer_unused" ]]; then
    echo "These files in $baseline are no longer unused. Remove them from the list:"
    echo "$no_longer_unused"
fi

new_unused="$(comm -23 "$unused" "$sorted_baseline")"
if [[ -n "$new_unused" ]]; then
    echo "Unused files found. Import or delete them, or add an entry point to knip.jsonc."
    echo "Files that a follow-up PR will wire up can be added to $baseline, and removed once they are used:"
    echo "$new_unused"
    exit 1
fi
