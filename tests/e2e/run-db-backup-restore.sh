#!/usr/bin/env bash
set -e -o pipefail

export ROX_SCANNER_V4=false
source tests/e2e/lib.sh
source tests/scripts/setup-certs.sh
source scripts/ci/sensor-wait.sh

export_test_environment
setup_deployment_env false false

roxie_config="$(mktemp)"
merge_yaml "$roxie_config" <<'EOF'
central:
  resourceProfile: tiny
securedCluster:
  resourceProfile: tiny
EOF
deploy_stackrox_with_roxie_compat "$roxie_config"
rm -f "$roxie_config"

db_backup_and_restore_test /tmp/db-backup-restore-test
