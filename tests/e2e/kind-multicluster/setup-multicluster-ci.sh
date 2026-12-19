#!/usr/bin/env bash
# @language: bash
#
# Stand up StackRox Central + N secured clusters for multi-cluster e2e on the
# kind-ocp clusters (github.com/stackrox/kind-ocp) created OUTSIDE this script
# (CI: kind-ocp's own create/delete actions; locally: see README.md, or use
# the Makefile entry points).
# Suite-agnostic: suites source this file and compose the stages around their
# own setup (README.md, "Adding a suite on top"). The implementation lives in
# lib.sh (contexts/kubeconfigs/identity), deploy.sh (roxie, yaml/ templates)
# and verify.sh (readiness gate, proof.json).
#
# USAGE:
#   setup-multicluster-ci.sh up        # stage + deploy + verify
#   setup-multicluster-ci.sh stage     # prechecks + kubeconfig staging only
#   setup-multicluster-ci.sh deploy    # roxie deploy (needs a prior 'stage')
#   setup-multicluster-ci.sh verify    # re-run verification only
#
# KEY ENV (defaults in parentheses; set before sourcing to override):
#   MC_CLUSTER_CONTEXTS="kind-a kind-b"  contexts, first = Central cluster
#                                       (derived as kind-<prefix>-<1..N>;
#                                       each entry must be a distinct live
#                                       cluster)
#   MC_CLUSTER_PREFIX=mc-ci             kind-ocp cluster name prefix
#   MC_CLUSTER_COUNT=2                  number of secured clusters (>=1)
#   KUBECONFIG=...                      must resolve every context (unset +
#                                       kind-ocp on PATH => built from
#                                       kind-ocp's state root)
#   MAIN_IMAGE_TAG=<tag>                REQUIRED: roxie derives every image
#                                       from it; must exist on
#                                       quay.io/stackrox-io
#   MC_IMAGE_REGISTRY=quay.io/stackrox-io  registry roxie deploys StackRox
#                                       images from (public: no credentials
#                                       needed to pull or verify)
#   ROXIE=scripts/roxie.sh              roxie binary or wrapper (repo-pinned)
#   ROX_ADMIN_PASSWORD=<pw>             Central admin password (roxie
#                                       generates one if unset)
#   WORK=...                            state/work dir (${TMPDIR:-/tmp}/
#                                       kind-mc-ci/<prefix>)
#   TIMEOUT_RESULTS=600                 seconds, per-cluster verify budget
#
# REQUIRES: kubectl, jq, envsubst, roxie (or scripts/roxie.sh + network to
# fetch it); kind-ocp and cloud-provider-kind are only needed outside, to
# create the clusters.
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

# Everything under WORK is cluster credentials, and the roxie children write
# theirs there too (envrc with the admin password); chmod is needed because
# mkdir -p keeps the mode of dirs left by a pre-umask run.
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

# Runs only when executed: suite scripts source this file and drive the
# stages themselves.
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
