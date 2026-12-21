#!/usr/bin/env bash
# @language: bash
#
# Multi-cluster e2e framework on the kind-ocp clusters
# (github.com/stackrox/kind-ocp), created outside this script. Env reference
# and sourcing contract: README.md.
set -euo pipefail

# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-mc-ci}"
MC_CLUSTER_COUNT="${MC_CLUSTER_COUNT:-2}"
MC_CLUSTER_CONTEXTS="${MC_CLUSTER_CONTEXTS:-}"
MC_IMAGE_REGISTRY="${MC_IMAGE_REGISTRY:-quay.io/stackrox-io}"
MAIN_IMAGE_TAG="${MAIN_IMAGE_TAG:-}"
ROXIE="${ROXIE:-$REPO_ROOT/scripts/roxie.sh}"
ROX_ADMIN_PASSWORD="${ROX_ADMIN_PASSWORD:-}"
WORK="${WORK:-${TMPDIR:-/tmp}/kind-mc-ci/${MC_CLUSTER_PREFIX}}"
TIMEOUT_RESULTS="${TIMEOUT_RESULTS:-600}"
ROX_NS="stackrox"
TEMPLATE_DIR="$SCRIPT_DIR/yaml"

# Everything under WORK is cluster credentials, and roxie children write
# theirs there too; chmod because mkdir -p keeps the mode of dirs left by a
# pre-umask run.
umask 077
STATE_DIR="$WORK/state"
mkdir -p "$STATE_DIR" "$WORK/kc"
chmod 0700 "$STATE_DIR" "$WORK/kc"

# shellcheck source=deploy.sh
source "$SCRIPT_DIR/deploy.sh"
# shellcheck source=verify.sh
source "$SCRIPT_DIR/verify.sh"

up() {
  stage
  deploy
  verify
}

main() {
  local cmd="${1:-up}"
  case "$cmd" in
    up)     up ;;
    stage)  stage ;;
    deploy) derive_contexts; deploy ;;
    verify) derive_contexts; verify ;;
    *) die "unknown command '$cmd' (use: up | stage | deploy | verify)" ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
