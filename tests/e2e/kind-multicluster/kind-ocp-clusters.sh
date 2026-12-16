#!/usr/bin/env bash
# @language: bash
#
# Adapts the `clusters` output of the external kind-ocp create action
# (guzalv/kind-ocp/.github/actions/create: a single-line JSON object keyed by
# cluster name, each value {"kubeconfig": <path>, "context": <name>}) to what
# the multi-cluster framework consumes. Reads that JSON on stdin.
#
# USAGE:
#   kind-ocp-clusters.sh env <prefix> <count>
#       Strict. Requires exactly the clusters <prefix>-1..<prefix>-<count>,
#       each with an existing kubeconfig file and the context kind-<name>,
#       and prints GITHUB_ENV lines:
#         KUBECONFIG=<kubeconfig of -1>:<kubeconfig of -2>:...
#         MC_CLUSTER_CONTEXTS=kind-<prefix>-1 kind-<prefix>-2 ...
#       ordered by cluster index, not by the JSON key order: the first
#       context is the framework's Central cluster, and the first
#       kubeconfig's current-context is the merged default. Exits
#       non-zero, printing nothing on stdout, on any mismatch.
#   kind-ocp-clusters.sh targets
#       Lenient, for diagnostics after a failure. Prints one
#       "<context><TAB><kubeconfig>" line per usable entry, ordered by
#       cluster index; empty, malformed, or partial input yields fewer (or
#       no) lines and still exits 0. Paths only: never kubeconfig content.
set -euo pipefail

die() { printf 'kind-ocp-clusters: %s\n' "$*" >&2; exit 1; }

# The numeric suffix orders <prefix>-10 after <prefix>-9 (lexical key order
# would not); non-indexed names sort last, by name.
readonly JQ_ORDERED='
  | to_entries
  | map(. + {idx: ((.key | capture("-(?<n>[0-9]+)$").n | tonumber) // 1e9)})
  | sort_by(.idx, .key)'

cmd_env() {
  local prefix="${1:-}" count="${2:-}" json
  [[ "$prefix" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "invalid prefix"
  [[ "$count" =~ ^[1-9][0-9]*$ ]] || die "count must be a positive integer"
  json="$(cat)"

  # One JSON object of exactly <prefix>-1..<prefix>-<count>. A kubeconfig
  # path must be non-empty and free of ':' (the KUBECONFIG list separator),
  # CR/LF (a GITHUB_ENV line break), and TAB/backslash (which @tsv escapes).
  local rows
  rows="$(jq -er --arg prefix "$prefix" --argjson count "$count" '
    if type != "object" then error("clusters output is not a JSON object") else . end
    | [range(1; $count + 1) | "\($prefix)-\(.)"] as $want
    | if (keys | sort) != ($want | sort)
        then error("clusters output does not name exactly \($prefix)-1..\($prefix)-\($count)")
        else . end
    | if all(.[]; (.kubeconfig | type == "string" and length > 0 and (test("[:\t\r\n\\\\]") | not)))
        then . else error("clusters output has an unusable kubeconfig path") end
    | if all(to_entries[]; .value.context == "kind-" + .key)
        then . else error("clusters output has a context other than kind-<name>") end
    '"${JQ_ORDERED}"'
    | .[] | [.value.context, .value.kubeconfig] | @tsv
  ' <<<"$json")" || die "unusable clusters output"

  local ctx kc kubeconfigs=() contexts=()
  while IFS=$'\t' read -r ctx kc; do
    [[ -f "$kc" ]] || die "kubeconfig for ${ctx} does not exist"
    kubeconfigs+=("$kc")
    contexts+=("$ctx")
  done <<<"$rows"
  [[ "${#contexts[@]}" -eq "$count" ]] || die "expected ${count} clusters, got ${#contexts[@]}"

  printf 'KUBECONFIG=%s\n' "$(IFS=:; echo "${kubeconfigs[*]}")"
  printf 'MC_CLUSTER_CONTEXTS=%s\n' "${contexts[*]}"
}

cmd_targets() {
  local json
  json="$(cat)"
  [[ -n "$json" ]] || return 0
  # Keep only entries whose context is kind-<name> and safe as a file name
  # component, and whose path is one line without TAB/backslash; never fail
  # the caller.
  jq -r '
    if type == "object" then . else {} end
    | with_entries(select(
        (.value | type == "object")
        and (.value.context | type == "string" and test("^[A-Za-z0-9._-]+$"))
        and .value.context == "kind-" + .key
        and (.value.kubeconfig | type == "string" and length > 0 and (test("[\t\r\n\\\\]") | not))))
    '"${JQ_ORDERED}"'
    | .[] | [.value.context, .value.kubeconfig] | @tsv
  ' <<<"$json" 2>/dev/null || {
    printf 'kind-ocp-clusters: clusters output is not JSON; no diagnostics targets\n' >&2
  }
}

case "${1:-}" in
  env) shift; cmd_env "$@" ;;
  targets) shift; cmd_targets ;;
  *) die "usage: $0 env <prefix> <count> | targets  (clusters JSON on stdin)" ;;
esac
