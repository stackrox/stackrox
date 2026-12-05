#!/usr/bin/env bash
set -euo pipefail

config=qa-tests-backend/scripts/run-part-1.sh
if git grep --cached -qF ci-preview-pr- -- "$config"; then
    echo "::error file=$config::Remove the temporary Scanner preview URL before merging." >&2
    exit 1
elif [[ $? != 1 ]]; then
    exit 1
fi
