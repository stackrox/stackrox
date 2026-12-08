#!/bin/bash
# Collect and summarize FIPS 140-only violations from a `go test` output log.
#
# Usage: fips-only-report.sh <log-file> [<log-file>...]
#
# Go test binaries abort on the first FIPS 140-only panic, so each package
# reports at most one violation per run. Accepted uses are allow-listed in
# code at the call site via crypto/fips140.WithoutEnforcement; once wrapped,
# the next run surfaces the following violation in that package.
#
# The script is informational: the test step itself fails the job. It exits
# non-zero only if it cannot read a requested log file.

set -euo pipefail

if [[ "$#" -lt 1 ]]; then
    echo "usage: $0 <log-file> [<log-file>...]" >&2
    exit 2
fi

for log in "$@"; do
    if [[ ! -r "$log" ]]; then
        echo "error: cannot read log file: $log" >&2
        exit 1
    fi
done

# go test -v output from parallel packages interleaves, so the FAIL <pkg>
# marker lines cannot be trusted for attribution. Instead, derive the package
# from the first stackrox frame in the panic's goroutine dump, which is
# always accurate.
report_one_log() {
    local log="$1"
    # Emit one record per FIPS-only panic:
    #   package<TAB>test<TAB>algorithm<TAB>rox call site (or -)
    awk '
        /^--- FAIL: /                { test_name = $3 }
        /^panic: .*not allowed in FIPS 140-only mode/ {
            msg = $0
            sub(/^panic: /, "", msg)
            sub(/ \[recovered, repanicked\]$/, "", msg)
            # Find the first stackrox frame in the following goroutine dump.
            callsite = "-"
            while ((getline line) > 0) {
                if (line ~ /github\.com\/stackrox\/rox\//) {
                    # Trim leading whitespace and the arguments after "(".
                    sub(/^[ \t]+/, "", line)
                    sub(/\(.*/, "", line)
                    callsite = line
                    break
                }
                if (line ~ /^(FAIL|ok|---)/) break
            }
            # Derive the package from the call site frame.
            pkg = callsite
            sub(/\.[^.]*$/, "", pkg)
            if (pkg == "") pkg = "unknown"
            printf "%s\t%s\t%s\t%s\n", pkg, test_name, msg, callsite
        }
    ' "$log"
}

{
    for log in "$@"; do
        report_one_log "$log"
    done
} | sort -u | awk -F'\t' '
    BEGIN {
        print "## FIPS 140-only violations"
        print ""
        print "Non-approved crypto use, as surfaced by GODEBUG=fips140=only."
        print "Each package stops at its first violation; more may follow in"
        print "the same package once this one is fixed or accepted."
        print ""
        print "| Package | Test | Violation | Rox call site |"
        print "|---|---|---|---|"
    }
    { printf "| `%s` | `%s` | %s | `%s` |\n", $1, $2, $3, $4 }
    END {
        if (NR == 0) {
            print "| _none_ | | | |"
        } else {
            print ""
            printf "**Total: %d violation(s).**\n", NR
            print ""
            print "To accept a use, wrap the call site in"
            print "`crypto/fips140.WithoutEnforcement` and keep the scope tight."
        }
    }
'
