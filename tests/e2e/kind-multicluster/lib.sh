#!/usr/bin/env bash
# @language: bash
#
# Cluster context management for the multi-cluster kind-ocp e2e framework.
# Sourced by setup-multicluster-ci.sh (never executed directly); the MC_*
# and WORK defaults are set by that entry after sourcing this file, and are
# available before any function defined here is called.
# shellcheck disable=SC2154  # set by setup-multicluster-ci.sh, the sourcing entry

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"

# scripts/lib.sh provides info/warn/die (with GitHub Actions annotations),
# github_group, require_executable/require_environment, and roxcurl.
# shellcheck source=../../../scripts/lib.sh
source "$REPO_ROOT/scripts/lib.sh"

require_tools() {
  require_executable kubectl
  require_executable jq
  require_executable envsubst
  require_executable "$ROXIE"
  require_environment MAIN_IMAGE_TAG "roxie derives all images from it"
}

derive_contexts() {
  [[ -n "$MC_CLUSTER_CONTEXTS" ]] && return 0
  local i ctxs=()
  for (( i=1; i<=MC_CLUSTER_COUNT; i++ )); do
    ctxs+=("kind-${MC_CLUSTER_PREFIX}-${i}")
  done
  MC_CLUSTER_CONTEXTS="${ctxs[*]}"
  info "derived contexts from prefix: ${MC_CLUSTER_CONTEXTS}"
}

resolve_kubeconfig() {
  [[ -n "${KUBECONFIG:-}" ]] && return 0
  command -v kind-ocp >/dev/null 2>&1 \
    || die "KUBECONFIG is unset and no kind-ocp binary on PATH to derive it"
  local ctx paths=() p
  for ctx in $MC_CLUSTER_CONTEXTS; do
    p="$(kind-ocp kubeconfig --config '' --prefix "$MC_CLUSTER_PREFIX" "${ctx#kind-}")" \
      || die "kind-ocp could not resolve a kubeconfig for ${ctx}"
    paths+=("$p")
  done
  KUBECONFIG="$(IFS=:; echo "${paths[*]}")"
  export KUBECONFIG
  info "derived KUBECONFIG from kind-ocp state: $KUBECONFIG"
}

# One self-contained kubeconfig per cluster, so per-cluster phases run in a
# subshell with KUBECONFIG pointing at exactly one cluster.
stage_kubeconfigs() {
  local ctx name
  for ctx in $MC_CLUSTER_CONTEXTS; do
    name="${ctx#kind-}"
    kubectl config get-contexts "$ctx" >/dev/null 2>&1 \
      || die "context '$ctx' not found in KUBECONFIG (created the clusters?)"
    kubectl config view --raw --minify --flatten --context "$ctx" >"$WORK/kc/$name"
    kubectl --kubeconfig "$WORK/kc/$name" get --raw /readyz >/dev/null 2>&1 \
      || die "cluster for context '$ctx' is not answering (kind-ocp create finished?)"
    info "staged kubeconfig for $name"
  done
}

# Contexts are kind-<cluster-name>: strip the prefix to get cluster names.
cluster_names() { local ctx; for ctx in $MC_CLUSTER_CONTEXTS; do echo "${ctx#kind-}"; done; }
# shellcheck disable=SC2086  # deliberate word-splitting of the context list
central_name() { set -- $MC_CLUSTER_CONTEXTS; echo "${1#kind-}"; }

require_unique_contexts() {
  local -A seen=()
  local ctx
  for ctx in $MC_CLUSTER_CONTEXTS; do
    if [[ -n "${seen[$ctx]:-}" ]]; then
      die "duplicate context '$ctx' in MC_CLUSTER_CONTEXTS (each entry must be a distinct cluster)"
    fi
    seen[$ctx]=1
  done
}

# stage() and verify() both enforce it: a suite must not silently test fewer
# clusters than it asked for.
require_count_matches_contexts() {
  (( MC_CLUSTER_COUNT >= 1 )) || die "MC_CLUSTER_COUNT must be >= 1"
  local n_ctx; n_ctx=$(wc -w <<<"$MC_CLUSTER_CONTEXTS")
  (( n_ctx == MC_CLUSTER_COUNT )) || die "MC_CLUSTER_CONTEXTS has $n_ctx contexts, MC_CLUSTER_COUNT=$MC_CLUSTER_COUNT"
}

# The kube-system namespace UID is the live cluster identity: minted once at
# bootstrap, never reused, so two contexts answering the same UID are one
# live cluster counted twice. $1 = name, $2 = epoch deadline; returns 1 with
# no output on expiry, so the caller records a failed row instead of
# aborting verification.
cluster_uid() {
  local name="$1" deadline="$2" uid=""
  [[ -f "$WORK/kc/$name" ]] \
    || die "no staged kubeconfig for '$name' ($WORK/kc/$name); run 'stage' first"
  while :; do
    uid="$(kubectl --request-timeout=30s --kubeconfig "$WORK/kc/$name" get ns kube-system \
      -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    [[ -n "$uid" ]] && { echo "$uid"; return 0; }
    (( $(date +%s) >= deadline )) && return 1
    sleep 10
  done
}

stage() {
  require_tools
  derive_contexts
  require_unique_contexts
  require_count_matches_contexts
  resolve_kubeconfig
  stage_kubeconfigs
}
