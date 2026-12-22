#!/usr/bin/env bats

setup() {
  set -uo pipefail
}

@test "Multi-cluster deployment is ready" {
  verify_clusters
  if ! verify_scanning; then
    warn "scanning gate (verify_scanning) failed: Scanner V4 is not serving scans on the Central cluster"
    return 1
  fi
  info "ALL secured clusters ready in Central"
}
