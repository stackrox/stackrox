#!/usr/bin/env bash
set -euo pipefail

marker=scanner/updater/ci/temporary-adoption
if [[ -n $(git ls-files -- "$marker") ]]; then
    echo "::error file=$marker::Temporary Scanner CI adoption is for trial runs only. Use separate publication and adoption PRs." >&2
    exit 1
fi

# Forbid checked-in deployment pins to preview streams and GCS object generations.
preview='ci-preview-pr-[0-9]+-[[:xdigit:]]{40}'
generation='v4/vulnerability-bundles/[^[:space:]/]+/vulnerabilities[.]zip([?&][^[:space:]]*generation=[0-9]+|#[0-9]+)'
comparison="(SCANNER_CI_BUNDLE_COMPARE|scanner-bundle-comparison)[[:space:]]*([:?+]?=|:)[[:space:]]*[\"']?preview([[:space:]\"';#]|$)"
if matches=$(git grep --cached -I -l -E "$preview|$generation|$comparison" -- \
    .github/actions .github/workflows .openshift-ci ci deploy image scanner/image scripts tests \
    ':(glob)**/Makefile' ':(exclude)scripts/ci/jobs/check-scanner-ci-adoption_test.bats'); then
    printf '::error::Remove literal Scanner bundle preview or generation pins from these deployment inputs:\n%s\n' "$matches" >&2
    exit 1
elif [[ $? -ne 1 ]]; then
    exit 1
fi

archives=$(git ls-files -- \
    ':(glob)**/vulnerabilities.zip' ':(glob)**/ci-minimal*.zip' ':(glob)**/ci-preview*.zip')
if [[ -n "$archives" ]]; then
    printf '::error::Remove generated Scanner CI bundle archives from Git:\n%s\n' "$archives" >&2
    exit 1
fi
