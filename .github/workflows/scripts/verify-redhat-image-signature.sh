#!/usr/bin/env bash
# Run in a scratch directory. Skopeo saves the verified UBI image there.
set -euo pipefail

bundle=${1:?Usage: verify-redhat-image-signature.sh <bundle.json>}
image=registry.access.redhat.com/ubi9/ubi-micro

digest=$(skopeo inspect --retry-times 2 --raw "docker://${image}:latest" |
    jq -er '[.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64").digest]
            | select(length == 1) | .[0] | select(test("^sha256:[0-9a-f]{64}$"))')
echo "Checking ${image}@${digest}"

mkdir -p registries.d
echo '{"docker":{"registry.access.redhat.com":{"use-sigstore-attachments":true}}}' > registries.d/redhat.yaml
key_count=$(jq -er '.cosignKeys | length | select(. > 0)' "$bundle")
for ((i=0; i<key_count; i++)); do
    # The public registry mirrors UBI signatures from the canonical registry.redhat.io repository.
    jq --argjson i "$i" '{
        default: [{type: "sigstoreSigned", keyData: (.cosignKeys[$i].publicKey | @base64),
                   signedIdentity: {type: "exactRepository", dockerRepository: "registry.redhat.io/ubi9/ubi-micro"}}]
    }' "$bundle" > policy.json
    if skopeo --policy policy.json --registries.d registries.d copy --retry-times 2 \
            "docker://${image}@${digest}" dir:ubi; then
        jq -r --argjson i "$i" '"Verified with " + .cosignKeys[$i].name' "$bundle"
        exit 0
    fi
done

echo "::error::Could not verify ${image}@${digest} with any bundled Cosign key. Check registry availability and Red Hat's signer."
exit 1
