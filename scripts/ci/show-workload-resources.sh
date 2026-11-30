#!/usr/bin/env bash
# Compare the operator input, reconciled deployments and admitted pods during CI sizing trials.
set -euo pipefail

namespace="$1"
kubectl -n "$namespace" get centrals,securedclusters -o json |
    jq -c '.items[] | .kind as $kind | .spec | paths(objects) as $p |
        select($p[-1] == "resources") | {kind: $kind, path: $p, resources: getpath($p)}'
kubectl -n "$namespace" get deployments,pods -o json |
    jq -c '.items[] | . as $object | (.spec.template.spec // .spec) |
        {kind: $object.kind, name: $object.metadata.name, node: .nodeName,
         initContainers: [(.initContainers[]?) | {name, restartPolicy, resources}],
         containers: [.containers[] | {name, resources}]}'
