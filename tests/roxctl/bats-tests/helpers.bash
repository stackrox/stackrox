#!/usr/bin/env bash

# Allow to run the tests locally provided that bats-helpers are installed in $HOME/bats-core
bats_helpers_root="${HOME}/bats-core"
if [[ ! -f "${bats_helpers_root}/bats-support/load.bash" ]]; then
  # Location of bats-helpers in the CI image
  bats_helpers_root="/usr/lib/node_modules"
fi
load "${bats_helpers_root}/bats-support/load.bash"
load "${bats_helpers_root}/bats-assert/load.bash"

# yq_multidoc runs yq and strips --- document separators from output.
# yq 4.x adds separators between multi-doc results which shift assert_line indices.
yq_multidoc() {
  local output
  output=$(yq "$@") || return $?
  sed '/^---$/d' <<< "$output"
}

# luname outputs uname in lowercase
luname() {
  uname | tr '[:upper:]' '[:lower:]'
}

strip_deprecation_notice() {
  if [[ $# -gt 0 ]]; then
    printf '%s\n' "$1" | sed -e '/^Command ".*" is deprecated,/d'
    return
  fi
  sed -e '/^Command ".*" is deprecated,/d'
}

tmp_roxctl="tmp/roxctl-bats/bin"
# Exported because it is only used by the .bats files that load this file.
export test_data="$BATS_TEST_DIRNAME/../test-data"

delete-outdated-binaries() {
    local roxctl_ver="${1}"
    current_tag="$(make --quiet --no-print-directory tag)"
    echo "Roxctl version='${roxctl_ver}'" >&3
    echo "Current tag   ='${current_tag}'" >&3
    if [[ "${current_tag}" != "${roxctl_ver}" ]]; then
        echo "Roxctl version does not match current tag" >&3
        if [[ -n "$NO_BATS_ROXCTL_REBUILD" ]]; then
                echo "Doing nothing as NO_BATS_ROXCTL_REBUILD is set" >&3
        else
            echo "Deleting all roxctl binaries" >&3
            rm -f "${tmp_roxctl}"/roxctl*
        fi
    fi
}

# roxctl-development-cmd prints the path to roxctl built with GOTAGS=''. It builds the binary if needed
roxctl-development-cmd() {
  if [[ ! -x "${tmp_roxctl}/roxctl-dev" ]]; then
    _uname="$(luname)"
    _goarch="$(go env GOARCH)"
    mkdir -p "$tmp_roxctl"
    make -s "roxctl_${_uname}-${_goarch}" GOTAGS='' 2>&3
    mv "bin/${_uname}_${_goarch}/roxctl" "${tmp_roxctl}/roxctl-dev"
  fi
  echo "${tmp_roxctl}/roxctl-dev"
}

# roxctl-development runs roxctl built with GOTAGS=''. It builds the binary if needed
roxctl-development() {
   "$(roxctl-development-cmd)" --ca "" --insecure-skip-tls-verify "$@"
}

# roxctl-release-cmd prints the path to roxctl built with GOTAGS='release'. It builds the binary if needed
roxctl-release-cmd() {
  if [[ ! -x "${tmp_roxctl}/roxctl-release" ]]; then
    _uname="$(luname)"
    _goarch="$(go env GOARCH)"
    mkdir -p "$tmp_roxctl"
    make -s "roxctl_${_uname}-${_goarch}" GOTAGS='release' 2>&3
    mv "bin/${_uname}_${_goarch}/roxctl" "${tmp_roxctl}/roxctl-release"
  fi
  echo "${tmp_roxctl}/roxctl-release"
}

# roxctl-release runs roxctl built with GOTAGS='release'. It builds the binary if needed
roxctl-release() {
  "$(roxctl-release-cmd)" --ca "" --insecure-skip-tls-verify "$@"
}

# TODO ROX-9153 replace with bats-file
assert_file_exist() {
  local -r file="$1"
  if [[ ! -e "$file" ]]; then
    fail "ERROR: file '$file' does not exist"
  fi
}

roxctl_authenticated() {
  roxctl-development -e "$API_ENDPOINT" "$@"
}

yaml_valid() {
  assert_file_exist "$1"
  run yq e "$1"
  assert_success
}
