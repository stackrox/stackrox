#!/usr/bin/env bash
set -euo pipefail

bundle=${1:?Usage: check-redhat-key-downloads.sh <bundle.json>}
# Record each reviewed Red Hat download independently of the live page.
declare -A sources=(
    [release-key-3]=https://security.access.redhat.com/data/63405576.txt
)

bundle_names=$(jq -er '.cosignKeys[].name' "$bundle" | sort)
if ! diff -u <(printf '%s\n' "${!sources[@]}" | sort) <(echo "$bundle_names"); then
    echo "::error::The reviewed key downloads must cover the keys in $bundle."
    exit 1
fi

fingerprint() {
    openssl pkey -pubin -outform DER | sha256sum | cut -d' ' -f1
}

for name in "${!sources[@]}"; do
    url=${sources[$name]}
    echo "Checking $name at $url"
    expected=$(jq -er --arg name "$name" '.cosignKeys[] | select(.name == $name).publicKey' "$bundle" | fingerprint)
    actual=$(curl --fail --silent --show-error --location --proto '=https' --retry 3 --max-time 30 "$url" | fingerprint)
    if [[ "$actual" != "$expected" ]]; then
        echo "::error::$name download fingerprint is $actual. The bundle contains $expected. Confirm the change with Red Hat."
        exit 1
    fi
    echo "Matched SHA-256: $actual"
done
