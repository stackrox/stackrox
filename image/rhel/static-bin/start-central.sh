#!/usr/bin/env bash

set -euo pipefail

. "$(dirname "$0")/debug"

/stackrox/bin/migrator || dump_cpu_info

exec /go/bin/dlv exec /stackrox/central \
  --headless --listen=:2345 --api-version=2 --accept-multiclient -- "$@"

