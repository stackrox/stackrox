#!/usr/bin/env bash
# @language: bash
set -euo pipefail

# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX-mc-ci}"
MC_CLUSTER_COUNT="${MC_CLUSTER_COUNT:-2}"
MC_CLUSTER_CONTEXTS="${MC_CLUSTER_CONTEXTS:-}"
DEFAULT_WORK="${TMPDIR:-/tmp}/kind-mc-ci/${MC_CLUSTER_PREFIX:-mc-ci}"
WORKSPACE_MARKER=.kind-mc-workspace

clean() (
  [[ "$MC_CLUSTER_PREFIX" == *[![:space:]]* ]] || die "MC_CLUSTER_PREFIX must be non-empty"
  [[ "${WORK-$DEFAULT_WORK}" == "$DEFAULT_WORK" ]] \
    || die "refusing to clean a custom WORK directory"
  case "$MC_CLUSTER_PREFIX" in
    .|..|*/*) die "MC_CLUSTER_PREFIX must be one directory name" ;;
  esac
  [[ -e "$DEFAULT_WORK" || -L "$DEFAULT_WORK" ]] || exit 0
  local expected
  expected="$(CDPATH='' cd -L -- "$DEFAULT_WORK" && pwd -L)" || die "cannot access workspace: $DEFAULT_WORK"
  CDPATH='' cd -P -- "$DEFAULT_WORK" || die "cannot access workspace: $DEFAULT_WORK"
  # macOS exposes its standard temporary directories through /private aliases.
  [[ "$PWD" == "$expected" || ( "$OSTYPE" == darwin* &&
    ( "$expected" == /tmp/* || "$expected" == /var/* ) && "$PWD" == "/private$expected" ) ]] \
    || die "refusing to clean through a symlink"
  [[ ! -L state && ! -L kc ]] \
    || die "refusing to clean through a symlink"
  [[ -O . && ! -L "$WORKSPACE_MARKER" && -d "$WORKSPACE_MARKER" && -O "$WORKSPACE_MARKER" ]] \
    || die "refusing to clean an unclaimed workspace: $DEFAULT_WORK"

  if [[ -z "$MC_CLUSTER_CONTEXTS" ]]; then
    [[ "$MC_CLUSTER_COUNT" =~ ^[1-9][0-9]*$ ]] || die "MC_CLUSTER_COUNT must be a positive integer"
    derive_contexts
  fi
  # Leave directories intact because they may contain files from other runs.
  local -a contexts files=(
    roxie-central.yaml
    state/{api-endpoint,admin-password,ca.crt,roxie.envrc,proof.json,proof.json.tmp,report.xml}
  )
  local ctx name
  read -r -a contexts <<< "${MC_CLUSTER_CONTEXTS//$'\n'/ }"
  for ctx in "${contexts[@]}"; do
    name="${ctx#kind-}"
    case "$name" in
      ''|.|..|*/*) die "invalid cluster name for cleanup: '$name'" ;;
    esac
    files+=("kc/$name" "roxie-secured-cluster-$name.yaml")
  done
  rm -f -- "${files[@]}"
)

if [[ "${BASH_SOURCE[0]}" == "$0" && "${1:-}" == clean ]]; then
  clean
  exit
fi

MC_CLUSTER_PREFIX="${MC_CLUSTER_PREFIX:-mc-ci}"
MC_IMAGE_REGISTRY="${MC_IMAGE_REGISTRY:-quay.io/stackrox-io}"
MAIN_IMAGE_TAG="${MAIN_IMAGE_TAG:-}"
ROXIE="${ROXIE:-$REPO_ROOT/scripts/roxie.sh}"
ROX_ADMIN_PASSWORD="${ROX_ADMIN_PASSWORD:-}"
WORK="${WORK:-$DEFAULT_WORK}"
TIMEOUT_RESULTS="${TIMEOUT_RESULTS:-600}"
ROX_NS="stackrox"
TEMPLATE_DIR="$SCRIPT_DIR/yaml"

# Protect cluster credentials even in directories left by a pre-umask run.
umask 077
if [[ "$WORK" == "$DEFAULT_WORK" ]]; then
  mkdir -p -- "${WORK%/*}"
  (
    CDPATH='' cd -P -- "${WORK%/*}"
    # Claim only after mkdir succeeds, in a parent other users cannot write.
    if [[ -O . && -n "$(find . -prune ! -perm -020 ! -perm -002 -print)" ]] &&
       mkdir -- "${WORK##*/}" 2>/dev/null; then
      mkdir -- "${WORK##*/}/$WORKSPACE_MARKER"
    fi
  )
fi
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
    *) die "unknown command '$cmd' (use: up | stage | deploy | verify | clean)" ;;
  esac
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi
