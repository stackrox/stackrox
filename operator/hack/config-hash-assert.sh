#!/bin/bash

set -eu -o pipefail

# Asserts that the Stackrox pod templates listed in <assert-fixture> carry
# the expected <config-hash> annotation, by running a nested `kuttl assert`
# on the fixture expanded with the hash via envsubst, against
# <deployment-namespace>.
#
# Usage: config-hash-assert.sh <deployment-namespace> <config-hash> <assert-fixture>
# <assert-fixture> is resolved relative to the caller's working directory,
# which is the kuttl test case directory.

if [[ $# != 3 ]]; then
    echo >&2 "Usage: $0 <deployment-namespace> <config-hash> <assert-fixture>"
    exit 1
fi

deployment_namespace="$1"
config_hash="$2"
assert_fixture="$3"

echo "Expected config-hash: $config_hash"

# Generate assert file with the given config hash
assert_file=$(mktemp)
env - PATH="$PATH" CONFIG_HASH="$config_hash" envsubst < "$assert_fixture" > "$assert_file"

# Run kuttl assert on the generated file
${KUTTL:-kubectl-kuttl} assert --namespace "$deployment_namespace" --timeout 30 "$assert_file"
rm "$assert_file"

# Verify that each Stackrox pod has the expected config-hash annotation
mismatch_pods=$(retry-kubectl.sh get pods -n "$deployment_namespace" -o json | jq -r --arg hash "$config_hash" '[.items[]
  | select(.metadata.labels["app.kubernetes.io/name"]=="stackrox")
  | select(.metadata.annotations["app.stackrox.io/config-hash"] != $hash)
  | .metadata.name] | @tsv')
if [ -n "$mismatch_pods" ]; then
    echo "ERROR: Pods with missing or mismatched app.stackrox.io/config-hash in namespace $deployment_namespace:"
    printf '%s\n' "$mismatch_pods"
    exit 1
fi
