#!/usr/bin/env bash
# @language: bash
#
# roxie deployment for the multi-cluster kind-ocp e2e framework: renders the
# yaml/ templates and drives roxie for Central and every SecuredCluster.
# Sourced by setup-multicluster-ci.sh (never executed directly); the MC_*,
# WORK/STATE_DIR and TEMPLATE_DIR variables are set by that entry before
# this file is sourced.
# shellcheck disable=SC2154  # set by setup-multicluster-ci.sh, the sourcing entry

# shellcheck disable=SC2016  # envsubst reads these literally, not the shell
CENTRAL_TEMPLATE_VARS='${MAIN_IMAGE_TAG} ${MC_IMAGE_REGISTRY} ${ROX_NS}'
SECURED_CLUSTER_TEMPLATE_VARS="$CENTRAL_TEMPLATE_VARS"' ${CLUSTER_NAME} ${CENTRAL_ENDPOINT}'

# Overridable hooks: a suite that needs scanners (or anything else the
# templates do not set) overrides these after sourcing, or replaces the
# template files. envsubst is an external binary: it sees only exported
# variables, so every template variable is passed as a command prefix.
write_central_config() {
  MAIN_IMAGE_TAG="$MAIN_IMAGE_TAG" MC_IMAGE_REGISTRY="$MC_IMAGE_REGISTRY" ROX_NS="$ROX_NS" \
    envsubst "$CENTRAL_TEMPLATE_VARS" \
    <"$TEMPLATE_DIR/roxie-central.yaml" >"$WORK/roxie-central.yaml"
}

write_secured_cluster_config() {
  local name="$1" endpoint="$2"
  MAIN_IMAGE_TAG="$MAIN_IMAGE_TAG" MC_IMAGE_REGISTRY="$MC_IMAGE_REGISTRY" ROX_NS="$ROX_NS" \
    CLUSTER_NAME="$name" CENTRAL_ENDPOINT="$endpoint" \
    envsubst "$SECURED_CLUSTER_TEMPLATE_VARS" \
    <"$TEMPLATE_DIR/roxie-secured-cluster.yaml" >"$WORK/roxie-secured-cluster-${name}.yaml"
}

deploy_central_roxie() {
  local name; name="$(central_name)"
  info "deploying Central on ${name} via roxie (resourceProfile=ci, LB exposure)"
  write_central_config
  (
    # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
    export KUBECONFIG="$WORK/kc/$name"
    "$ROXIE" deploy central --config "$WORK/roxie-central.yaml" \
      --envrc "$STATE_DIR/roxie.envrc"
  )
  # roxie's envrc carries API_ENDPOINT, ROX_ADMIN_PASSWORD, ROX_CA_CERT_FILE.
  # shellcheck source=/dev/null
  source "$STATE_DIR/roxie.envrc"
  [[ -n "${API_ENDPOINT:-}" ]] || die "roxie envrc did not provide API_ENDPOINT"
  echo "$API_ENDPOINT" >"$STATE_DIR/api-endpoint"
  echo "${ROX_ADMIN_PASSWORD:-}" >"$STATE_DIR/admin-password"
  # Persist the CA: secured-cluster deploys must not depend on wherever roxie dropped it.
  if [[ -n "${ROX_CA_CERT_FILE:-}" && -f "$ROX_CA_CERT_FILE" ]]; then
    cp -f "$ROX_CA_CERT_FILE" "$STATE_DIR/ca.crt"
    ROX_CA_CERT_FILE="$STATE_DIR/ca.crt"
  fi
  info "Central endpoint: $API_ENDPOINT"
}

deploy_secured_cluster_roxie() {
  local name="$1"
  info "deploying SecuredCluster on ${name} via roxie"
  write_secured_cluster_config "$name" "$API_ENDPOINT"
  (
    # shellcheck disable=SC2030,SC2031 # subshell isolation is the point
    export KUBECONFIG="$WORK/kc/$name"
    export ROX_ADMIN_PASSWORD ROX_CA_CERT_FILE="${ROX_CA_CERT_FILE:-}"
    "$ROXIE" deploy secured-cluster --config "$WORK/roxie-secured-cluster-${name}.yaml"
  )
}

deploy() {
  require_tools
  require_unique_contexts
  require_count_matches_contexts
  # The entry creates $WORK/kc at source time, so check the staged files,
  # not the directory: deploy must refuse before the first roxie call.
  local name
  for name in $(cluster_names); do
    [[ -f "$WORK/kc/$name" ]] \
      || die "no staged kubeconfig for '$name' ($WORK/kc/$name); run 'stage' first"
  done
  github_group "deploy Central on $(central_name)"
  deploy_central_roxie
  github_endgroup
  # Every cluster, including the Central one: the SecuredCluster is
  # co-located there.
  local name
  for name in $(cluster_names); do
    github_group "deploy SecuredCluster on $name"
    deploy_secured_cluster_roxie "$name"
    github_endgroup
  done
}
