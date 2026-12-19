#!/usr/bin/env bash

set -euo pipefail

restore-all-dir-contents
import-additional-cas
exec /go/bin/dlv exec /usr/local/bin/scanner \
  --headless --listen=:2345 --api-version=2 --accept-multiclient -- "$@"

