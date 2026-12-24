#!/usr/bin/env bash

# A library of CI related reusable bash functions

SCRIPTS_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)"
# shellcheck source=../../scripts/lib.sh
source "$SCRIPTS_ROOT/scripts/lib.sh"
# shellcheck source=../../scripts/ci/metrics.sh
source "$SCRIPTS_ROOT/scripts/ci/metrics.sh"
# shellcheck source=../../scripts/ci/test_state.sh
source "$SCRIPTS_ROOT/scripts/ci/test_state.sh"
# shellcheck source=../../scripts/ci/gcp.sh
source "$SCRIPTS_ROOT/scripts/ci/gcp.sh"

set -euo pipefail

# ensure_writable_bash_env points BASH_ENV at a temp file when the CI image
# default (/etc/initial-bash.env) is not readable or writable by the process
# UID. Child bash then stops erroring on source, and cci-export can persist env.
ensure_writable_bash_env() {
    if [[ -z "${BASH_ENV:-}" ]]; then
        return 0
    fi
    if [[ -r "${BASH_ENV}" && -w "${BASH_ENV}" ]]; then
        return 0
    fi

    local new_bash_env
    new_bash_env="$(mktemp)" || return 1
    if [[ -r "${BASH_ENV}" ]]; then
        if ! cp "${BASH_ENV}" "${new_bash_env}"; then
            rm -f "${new_bash_env}"
            return 1
        fi
    fi
    BASH_ENV="${new_bash_env}"
    export BASH_ENV
}

# OpenShift CI cannot read /etc/initial-bash.env (random user). Switch BASH_ENV
# to a writable file now, before make and status.sh start more bash processes.
if is_CI; then
    ensure_writable_bash_env
fi

ensure_CI() {
    if ! is_CI; then
        die "A CI environment is required."
    fi
}

# validate_image_tag rejects empty tags and tags that contain whitespace.
# Docker and Kubernetes reject image references with leading or trailing whitespace.
validate_image_tag() {
    local tag="${1:-}"
    if [[ -z "$tag" ]]; then
        die "image tag is not provided or empty"
    fi
    if [[ "$tag" =~ [[:space:]] ]]; then
        die "image tag '$(printf %q "$tag")' contains whitespace; image tags must not include spaces, tabs, or newlines"
    fi
}

# is_sensitive_env_name returns success when it guesses by the variable name that it may have some sensitive secret value
is_sensitive_env_name() {
    local name="$1"
    [[ "$name" =~ (PASSWORD|TOKEN|SECRET|_SA|KEY|WEBHOOK|IDENTITY|SERVICE_ACCOUNT|CRED) ]]
}

# is_not_sensitive_value returns success for empty or placeholder values that need no
# masking even under a sensitive-looking name.
is_not_sensitive_value() {
    local value="$1"
    case "${value,,}" in
        ''|true|false|disabled|enabled|none|null|on|off|yes|no|auto|'[]'|'{}') return 0 ;;
    esac
    return 1
}

# gha_mask_value registers a value with GitHub Actions so later log output shows it as "***".
# Masking only applies to output written after this runs.
# The runner decodes %25, %0D, and %0A in command data, so the value is encoded the same way as
# escapeData in actions/toolkit (% first). Otherwise the registered mask could differ from the value.
gha_mask_value() {
    local value="$1"
    value="${value//%/%25}"
    value="${value//$'\r'/%0D}"
    value="${value//$'\n'/%0A}"
    printf '::add-mask::%s\n' "$value"
}

ci_export() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: ci_export <env-name> <env-value>"
    fi

    local env_name="$1"
    local env_value="$2"

    if is_GITHUB_ACTIONS; then
        # Mask before writing to GITHUB_ENV. GHA prints GITHUB_ENV values in the env: block of
        # every later step. It only masks values that come from the secrets context
        # (e.g. ${{ secrets.FOO }}), and values generated at runtime are not among them.
        if is_sensitive_env_name "$env_name" && ! is_not_sensitive_value "$env_value"; then
            gha_mask_value "$env_value"
        fi
        export "${env_name}"="${env_value}"
        if [[ -z "${GITHUB_ENV:-}" ]]; then
            die "GITHUB_ENV is unset in the environment even though GITHUB_ACTION is set"
        fi
        if [[ "$env_value" == *$'\n'* ]]; then
            # GHA also supports multi-line values, which need to be added to $GITHUB_ENV with a
            # special syntax.
            # See https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-commands#multiline-strings
            local delimiter="EOF_${env_name}_$$"
            printf '%s<<%s\n%s\n%s\n' "$env_name" "$delimiter" "$env_value" "$delimiter" >> "$GITHUB_ENV"
        else
            # GHA needs the environment variables to be unquoted and unescaped, they are parsed literally.
            echo "${env_name}=${env_value}" >> "$GITHUB_ENV"
        fi
    elif command -v cci-export >/dev/null; then
        ensure_writable_bash_env || return 1
        cci-export "$env_name" "$env_value"
    else
        export "$env_name"="$env_value"
    fi
}

# set_ci_shared_export() - for openshift-ci and GHA this is state shared between steps.
set_ci_shared_export() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: set_ci_shared_export <env-name> <env-value>"
    fi

    ci_export "$@"

    local env_name="$1"
    local env_value="$2"

    printf 'export %s=%q\n' "${env_name}" "${env_value}" >> "${SHARED_DIR:-/tmp}/shared_env"
    printf '%s=%q\n' "${env_name}" "${env_value}" >> "${GITHUB_ENV:-/dev/null}"
}

ci_exit_trap() {
    local exit_code="$?"
    info "Executing a general purpose exit trap for CI"
    echo "Exit code is: ${exit_code}"

    if [[ "${exit_code}" == "0" ]]; then
        set_ci_shared_export JOB_DISPATCH_OUTCOME "${OUTCOME_PASSED}"
    elif [[ "${exit_code}" == "130" ]]; then
        set_ci_shared_export JOB_DISPATCH_OUTCOME "${OUTCOME_CANCELED}"
    else
        set_ci_shared_export JOB_DISPATCH_OUTCOME "${OUTCOME_FAILED}"
    fi

    post_process_test_results "${JOB_SLACK_FAILURE_ATTACHMENTS}" "${JOB_JUNIT2JIRA_SUMMARY_FILE}"

    while [[ -e /tmp/hold ]]; do
        info "Holding this job for debug"
        sleep 60
    done

    handle_dangling_processes

    gate_flaky_tests "${exit_code}"
}

# handle_dangling_processes() - The OpenShift CI ci-operator will not complete a
# test job if there are processes remaining that were started by the job. While
# processes _should_ be cleaned up by their creators it is common that some are
# not, so this exists as a fail safe.
handle_dangling_processes() {
    info "Process state at exit:"
    ps -e -O ppid

    # Build the set of ancestor PIDs (parent, grandparent, ... up to init).
    # Killing an ancestor terminates us and the step script above us, causing
    # the Prow entrypoint to report "signal: terminated" / exit 255.
    local ancestor_list=" $$ "
    local cur_pid
    cur_pid=$(ps -o ppid= -p "$$" 2>/dev/null | tr -d ' ') || true
    while [[ -n "${cur_pid:-}" && "$cur_pid" -gt 1 ]] 2>/dev/null; do
        ancestor_list+="$cur_pid "
        cur_pid=$(ps -o ppid= -p "$cur_pid" 2>/dev/null | tr -d ' ') || break
    done

    local psline pid ppid
    ps -e -O ppid | while read -r pid ppid psline; do
        # Example output:
        #     PID    PPID S TTY          TIME COMMAND
        #       1       0 S ?        00:00:00 /tmp/entrypoint-wrapper/entrypoint-wrapper /tools/entrypoint
        # [...]
        #  179283      25 R ?        00:00:00 ps -e -O ppid

        # trim leading whitespace
        psline="$pid $ppid $psline"
        if [[ "$pid" == "PID" ]]; then
            # Ignoring header
            continue
        fi
        if [[ "$ancestor_list" == *" $pid "* ]]; then
            echo "Ignoring self/ancestor: $psline"
            continue
        fi
        if [[ "$ppid" == "$$" ]]; then
            echo "Ignoring child: $psline"
            continue
        fi
        if [[ "$psline" =~ entrypoint|defunct ]]; then
            echo "Ignoring ci-operator entrypoint or defunct process: $psline"
            continue
        fi
        echo "A candidate to kill: $psline"
        echo "Will kill $pid"
        kill "$pid" || {
            echo "Error killing $pid"
        }
    done
}

create_exit_trap() {
    trap ci_exit_trap EXIT
}

setup_deployment_env() {
    info "Setting up the deployment environment"

    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: setup_deployment_env <docker-login> <use-websocket>"
    fi

    local docker_login="$1"
    local use_websocket="$2"

    if [[ "$docker_login" == "true" ]]; then
        registry_ro_login "quay.io/rhacs-eng"
    fi

    if [[ "$use_websocket" == "true" ]]; then
        ci_export CLUSTER_API_ENDPOINT "wss://central.stackrox:443"
    fi

    ci_export REGISTRY_USERNAME "$QUAY_RHACS_ENG_RO_USERNAME"
    ci_export REGISTRY_PASSWORD "$QUAY_RHACS_ENG_RO_PASSWORD"
    if [[ -z "${MAIN_IMAGE_TAG:-}" ]]; then
        ci_export MAIN_IMAGE_TAG "$(make --quiet --no-print-directory tag)"
    fi

    ci_export ROX_PRODUCT_BRANDING "RHACS_BRANDING"
}

get_central_debug_dump() {
    info "Getting a central debug dump"

    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: get_central_debug_dump <output_dir>"
    fi

    local output_dir="$1"

    require_environment "API_ENDPOINT"
    require_environment "ROX_ADMIN_PASSWORD"
    roxctl -e "${API_ENDPOINT}" --ca "" --insecure-skip-tls-verify \
        central debug dump --output-dir "${output_dir}"
    ls -l "${output_dir}"
}

process_central_metrics() {
    info "Processing metrics from central debug dump"

    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: process_central_metrics <debug_dump_dir>"
    fi

    local output_dir="$1"

    local base_link
    local metrics_output
    local csv_output
    local debug_dump_zip
    base_link="$(get_base_link)"
    metrics_output="$(mktemp --suffix=.prom)"
    csv_output="$(mktemp --suffix=.csv)"
    # shellcheck disable=SC2012
    debug_dump_zip="$(ls -t "${output_dir}"/*.zip | head -1)"
    unzip -p "${debug_dump_zip}" metrics-1 > "${metrics_output}"

    get_prometheus_metrics_parser

    local metadata="build_tag=${STACKROX_BUILD_TAG:-none},build_id=${BUILD_ID:-none},orchestrator_flavor=${ORCHESTRATOR_FLAVOR:-PROW},job_name=${JOB_NAME:-missing},base_link=${base_link}"
    prometheus-metric-parser single \
        --format csv \
        --file "${metrics_output}" \
        --labels "${metadata}" \
        > "${csv_output}"

    setup_gcp
    save_central_metrics "${csv_output}"
}

get_prometheus_metrics_parser() {
    local parserBin
    local parserDir
    parserBin=$(make prometheus-metric-parser -C "$ROOT" --silent | tail -1)
    parserDir=$(dirname "${parserBin}")
    export PATH="$parserDir":$PATH
    prometheus-metric-parser help
}

get_central_diagnostics() {
    info "Getting central diagnostics"

    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: get_central_diagnostics <output_dir>"
    fi

    local output_dir="$1"

    require_environment "API_ENDPOINT"
    require_environment "ROX_ADMIN_PASSWORD"
    roxctl -e "${API_ENDPOINT}" --ca "" --insecure-skip-tls-verify \
        central debug download-diagnostics --output-dir "${output_dir}"
    ls -l "${output_dir}"
}

push_image_manifest_lists() {
    info "Pushing main and roxctl images as manifest lists"

    if [[ "$#" -ne 3 ]]; then
        die "missing arg. usage: push_image_manifest_lists <push_context> <brand> <architectures (CSV)>"
    fi

    local push_context="$1"
    local brand="$2"
    local architectures="$3"

    local main_image_set=("main" "roxctl")

    local registry
    registry="$(registry_from_branding "$brand")"

    local tag
    tag="$(make --quiet --no-print-directory tag)"

    registry_rw_login "$registry"
    for image in "${main_image_set[@]}"; do
        retry 5 true \
          "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/${image}:${tag}" "$architectures" | cat
        if [[ "$push_context" == "merge-to-master" ]]; then
            retry 5 true \
              "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/${image}:latest" "$architectures" | cat
        fi
    done
}

registry_from_branding() {
    local branding="$1"
    if [[ "$branding" == "STACKROX_BRANDING" ]]; then
        registry="quay.io/stackrox-io"
    elif [[ "$branding" == "RHACS_BRANDING" ]]; then
        registry="quay.io/rhacs-eng"
    else
        die "$branding is not a supported branding"
    fi
    echo "$registry"
}

push_main_image_set() {
    info "Pushing main and roxctl images"

    if [[ "$#" -ne 3 ]]; then
        die "missing arg. usage: push_main_image_set <push_context> <brand> <arch>"
    fi

    local push_context="$1"
    local brand="$2"
    local arch="$3"

    local main_image_set=("main" "roxctl")

    _push_main_image_set() {
        local registry="$1"
        local tag="$2"

        for image in "${main_image_set[@]}"; do
            retry 5 true \
              docker push "${registry}/${image}:${tag}" | cat
        done
    }

    _tag_main_image_set() {
        local local_tag="$1"
        local registry="$2"
        local remote_tag="$3"

        for image in "${main_image_set[@]}"; do
            docker tag "stackrox/${image}:${local_tag}" "${registry}/${image}:${remote_tag}"
        done
    }

    local registry
    registry="$(registry_from_branding "$brand")"

    local tag
    tag="$(make --quiet --no-print-directory tag)"

    registry_rw_login "$registry"

    _tag_main_image_set "$tag" "$registry" "$tag-$arch"
    _push_main_image_set "$registry" "$tag-$arch"

    if [[ "$push_context" == "merge-to-master" ]]; then
        _tag_main_image_set "$tag" "$registry" "latest-${arch}"
        _push_main_image_set "$registry" "latest-${arch}"
    fi
}

push_operator_image() {
    info "Pushing stackrox-operator image"

    if [[ "$#" -ne 3 ]]; then
        die "Missing parameter. Usage: push_operator_image <push_context> <brand> <arch>"
    fi

    local push_context="$1" # Allowed to be empty.
    local brand="$2"
    local arch="$3"

    if [[ "$brand" == "" ]]; then
        die "Brand must be non-empty"
    fi
    if [[ "$arch" == "" ]]; then
        die "Arch must be non-empty"
    fi

    _push_operator_image() {
        local registry="$1"
        local tag="$2"
        local arch="$3"

        retry 5 true \
            docker push "${registry}/stackrox-operator:${tag}-${arch}" | cat
    }

    local registry
    registry="$(registry_from_branding "$brand")"

    local tag
    tag="$(make -C operator/ --quiet --no-print-directory tag)"

    registry_rw_login "$registry"

    docker tag "${registry}/stackrox-operator:${tag}" "${registry}/stackrox-operator:${tag}-${arch}"
    _push_operator_image "$registry" "$tag" "$arch"

    if [[ "$push_context" == "merge-to-master" ]]; then
        docker tag "${registry}/stackrox-operator:${tag}" "${registry}/stackrox-operator:latest-${arch}"
        _push_operator_image "$registry" "latest" "$arch"
    fi

    if [[ $tag =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        # For release builds, also push a major.minor tag, see operator/install/README.md
        local major_minor="${tag%.*}"
        docker tag "${registry}/stackrox-operator:${tag}" "${registry}/stackrox-operator:${major_minor}-${arch}"
        _push_operator_image "$registry" "$major_minor" "$arch"
    fi
}

push_scanner_image_manifest_lists() {
    info "Pushing scanner-v4 image as manifest list"

    if [[ "$#" -ne 2 ]]; then
        die "missing arg. usage: push_scanner_image_manifest_lists <registry> <architectures (CSV)>"
    fi

    local registry="$1"
    local architectures="$2"
    local scanner_image_set=("scanner-v4")

    local tag
    tag="$(make --quiet --no-print-directory -C scanner tag)"
    registry_rw_login "$registry"
    for image in "${scanner_image_set[@]}"; do
        retry 5 true \
          "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/${image}:${tag}" "$architectures" | cat
    done
}

push_scanner_image_set() {
    info "Pushing scanner-v4 image"

    if [[ "$#" -ne 2 ]]; then
        die "missing arg. usage: push_scanner_image_set <registry> <arch>"
    fi

    local registry="$1"
    local arch="$2"

    local scanner_image_set=("scanner-v4")

    _push_scanner_image_set() {
        local registry="$1"
        local tag="$2"

        for image in "${scanner_image_set[@]}"; do
            retry 5 true \
              docker push "${registry}/${image}:${tag}" | cat
        done
    }

    _tag_scanner_image_set() {
        local local_tag="$1"
        local registry="$2"
        local remote_tag="$3"

        for image in "${scanner_image_set[@]}"; do
            docker tag "stackrox/${image}:${local_tag}" "${registry}/${image}:${remote_tag}"
        done
    }

    local tag
    tag="$(make --quiet --no-print-directory -C scanner tag)"

    registry_rw_login "$registry"

    _tag_scanner_image_set "$tag" "$registry" "$tag-$arch"
    _push_scanner_image_set "$registry" "$tag-$arch"
}

push_operator_manifest_lists() {
    info "Pushing stackrox-operator images as manifest lists"

    if [[ "$#" -ne 3 ]]; then
        die "missing arg. usage: push_image_manifest_lists <push_context> <brand> <architectures (CSV)>"
    fi

    local push_context="$1"
    local brand="$2"
    local architectures="$3"

    local registry
    registry="$(registry_from_branding "$brand")"

    local tag
    tag="$(make -C operator --quiet --no-print-directory tag)"

    registry_rw_login "$registry"
    retry 5 true \
        "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/stackrox-operator:${tag}" "$architectures" | cat
    if [[ "$push_context" == "merge-to-master" ]]; then
        retry 5 true \
            "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/stackrox-operator:latest" "$architectures" | cat
    fi
    if [[ $tag =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
        # For release builds, also push a major.minor tag, see operator/install/README.md
        local major_minor="${tag%.*}"
        retry 5 true \
            "$SCRIPTS_ROOT/scripts/ci/push-as-multiarch-manifest-list.sh" "${registry}/stackrox-operator:${major_minor}" "$architectures" | cat
    fi
}

registry_rw_login() {
    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: registry_rw_login <registry>"
    fi

    local registry="$1"

    case "$registry" in
        quay.io/rhacs-eng)
            _login() {
                # shellcheck disable=SC2317
                docker login -u "$QUAY_RHACS_ENG_RW_USERNAME" --password-stdin <<<"$QUAY_RHACS_ENG_RW_PASSWORD" quay.io
            }
            retry 5 true _login
            ;;
        quay.io/stackrox-io)
            _login() {
                # shellcheck disable=SC2317
                docker login -u "$QUAY_STACKROX_IO_RW_USERNAME" --password-stdin <<<"$QUAY_STACKROX_IO_RW_PASSWORD" quay.io
            }
            retry 5 true _login
            ;;
        *)
            die "Unsupported registry login: $registry"
    esac
}

registry_ro_login() {
    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: registry_ro_login <registry>"
    fi

    local registry="$1"

    case "$registry" in
        quay.io/rhacs-eng)
            _login() {
                # shellcheck disable=SC2317
                docker login -u "$QUAY_RHACS_ENG_RO_USERNAME" --password-stdin <<<"$QUAY_RHACS_ENG_RO_PASSWORD" quay.io
            }
            retry 5 true _login
            ;;
        *)
            die "Unsupported registry login: $registry"
    esac
}

push_matching_collector_scanner_images() {
    info "Pushing collector & scanner images tagged with main-version using skopeo"

    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: push_matching_collector_scanner_images <brand>"
    fi

    local brand="$1"

    local registry
    registry="$(registry_from_branding "$brand")"

    _retag() {
        skopeo copy --retry-times 5 --all "docker://$1" "docker://$2"
    }

    local main_tag
    main_tag="$(make --quiet --no-print-directory tag)"
    local collector_version
    collector_version="$(make --quiet --no-print-directory collector-tag)"
    local fact_version
    fact_version="$(make --quiet --no-print-directory fact-tag)"

    registry_rw_login "${registry}"

    _retag "${registry}/collector:${collector_version}"      "${registry}/collector:${main_tag}"

    _retag "${registry}/fact:${fact_version}" "${registry}/fact:${main_tag}"
}

# Best-effort early abort while waiting for images: if the workflow building
# the images (build.yaml) has already failed for this commit, stop waiting
# instead of burning the rest of the timeout (and a running cluster) on images
# that will never be pushed. Any problem with the API check just means we keep
# polling as before.
abort_wait_if_build_failed() {
    if [[ "${USE_KONFLUX_IMAGES:-}" == "true" ]]; then
        # The images are built by Konflux, not by the build workflow.
        return
    fi
    if [[ "${GITHUB_EVENT_NAME:-}" == "workflow_dispatch" ]]; then
        # A human dispatched this with an explicit image tag; let the timeout decide.
        return
    fi
    if [[ -z "${GH_TOKEN:-}" || -z "${GITHUB_REPOSITORY:-}" ]]; then
        return
    fi

    local commit_sha
    commit_sha="$(get_commit_sha 2>/dev/null)" || return

    local conclusion
    conclusion="$(
        gh api "repos/${GITHUB_REPOSITORY}/actions/runs?head_sha=${commit_sha}&per_page=100" \
            --jq '[.workflow_runs[] | select(.path == ".github/workflows/build.yaml")] | max_by(.created_at) | select(.status == "completed") | .conclusion' 2>/dev/null
    )" || return
    [[ -n "${conclusion}" ]] || return

    if [[ "${conclusion}" == "failure" || "${conclusion}" == "cancelled" ]]; then
        save_junit_failure "Image_Availability" "The build failed; the images will never be pushed." \
            "build.yaml for commit ${commit_sha} was ${conclusion}."
        die "ERROR: build workflow ${conclusion} for commit ${commit_sha}; images will not be pushed. Aborting instead of waiting further."
    fi
}

poll_for_system_test_images() {
    info "Polling for images required for system tests"

    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: poll_for_system_test_images <seconds to wait>"
    fi

    local time_limit="$1"

    require_environment "QUAY_RHACS_ENG_BEARER_TOKEN"

    local image_list
    image_list="$(mktemp)"
    populate_stackrox_image_list "${image_list}"
    info "Will poll for the following images:"
    while IFS=' ' read -r name tag; do
        info "  ${name}:${tag}"
    done < "${image_list}"

    local start_time
    start_time="$(date '+%s')"

    local tag
    local image
    local success="true"
    while read -r image tag
    do
        while ! check_rhacs_eng_image_exists "$image" "$tag"
        do
            info "$image does not exist"
            if (( $(date '+%s') - start_time > time_limit )); then
                success="false"
                break 2
            fi
            abort_wait_if_build_failed
            sleep 60
        done
    done < "$image_list"

    local images_available=("Image_Availability" "Were the required images built successfully by GitHub Actions?")
    if [[ "$success" == "true" ]]; then
        save_junit_success "${images_available[@]}"
        info "All images exist."
        touch "${STATE_IMAGES_AVAILABLE}"
    else
        local commit_sha="$(get_commit_sha)"
        local build_details="Build results are unknown"
        local build_results
        if build_results="$(check-workflow-run --workflow=build.yaml --head-SHA="${commit_sha}")"; then
            build_details="GitHub Actions workflow status for build.yaml:
$build_results"
        fi
        info "${build_details}"
        save_junit_failure "${images_available[@]}" "${build_details}"
        die "ERROR: Timed out waiting for images after ${time_limit} seconds"
    fi
}

# Image prefetch is broken into two sets:
# - prebuilt: test fixture images that already exist prior to CI job execution.
#   Prefetch for these images can start as soon as the cluster is ready.
# - system: the product images under test 'stackrox-images'. Prefetch for these
#   should not start until the images are built to avoid backoff noise in the
#   prefetcher logs.

image_prefetcher_await_msg_prefix="Waiting for pre-fetcher"

image_prefetcher_prebuilt_start() {
    info "Starting image pre-fetcher of pre-built images (NOT built for current commit)..."
    junit_wrap image-prefetcher-prebuilt-start \
               "Start image pre-fetcher for pre-built images (NOT built for current commit)." \
               "See log for error details." \
               _image_prefetcher_prebuilt_start
}

image_prefetcher_system_start() {
    info "Starting image pre-fetcher of system images (built for current commit)..."
    junit_wrap image-prefetcher-system-start \
               "Start image pre-fetcher for system images (built for current commit)." \
               "See log for error details." \
               _image_prefetcher_system_start
}

_image_prefetcher_prebuilt_start() {
    # NOTE: when changing this function, make corresponding changes to
    # _image_prefetcher_prebuilt_await

    case "$CI_JOB_NAME" in
    *qa-e2e-tests*)
        image_prefetcher_start_set qa-e2e
        _set_quay_pull_policy
        ;;
    *nongroovy-e2e-tests*)
        image_prefetcher_start_set qa-nongroovy-e2e
        _set_quay_pull_policy
        ;;
    *nongroovy-compatibility-tests)
        image_prefetcher_start_set nongroovy-compatibility
        _set_quay_pull_policy
        ;;
    *compatibility-tests)
        image_prefetcher_start_set compatibility
        _set_quay_pull_policy
        ;;
    *-operator-e2e-tests)
        image_prefetcher_start_set operator-e2e
        # TODO(ROX-20508): pre-fetch images of the release from which operator upgrade test starts as well.
        ;;
    *)
        info "No pre-built image prefetching is currently performed for: ${CI_JOB_NAME}."
        ;;
    esac
}

# Override imagePullPolicy for quay.io images to prefer prefetched images.
# Unfortunately https://github.com/kubernetes/kubernetes/issues/138175 broke
# this for a handful of images that are also pulled from another registry
# (but have the same content digest).
# On GKE, we worked this around with kubelet credential plugin integration in the image
# prefetcher, so in this case we can use `Never` to enforce that the prefetch list stays
# complete — any image missing from prefetch list fails loudly.
# On providers (OCP, EKS, AKS) that do not have credential plugin integration (yet),
# use IfNotPresent instead.
# TODO(ROX-35031): set this unconditionally to Never when a proper fix is available in all supported OCP versions
_set_quay_pull_policy() {
    local policy="Never"
    if [[ "${KUBERNETES_PROVIDER}" != "gke" ]]; then
        policy="IfNotPresent"
    fi
    ci_export "IMAGE_PULL_POLICY_FOR_QUAY_IO" "$policy"
}

_image_prefetcher_system_start() {
    # NOTE: when changing this function, make corresponding changes to
    # _image_prefetcher_system_await

    case "$CI_JOB_NAME" in
    # ROX-24818: GKE is excluded from system image prefetch as it causes
    # flakes in test.
    *-operator-e2e-tests|*ocp*qa-e2e-tests*)
        image_prefetcher_start_set stackrox-images
        ;;
    # Enabling scanner V4 installation tests as well, even though they also run on GKE,
    # for gathering some more data points for CI reliability.
    *-scanner-v4-install-tests)
        image_prefetcher_start_set stackrox-images
        ;;
    *)
        info "No system image prefetching is performed for: ${CI_JOB_NAME}."
        ;;
    esac
}

image_prefetcher_start_set() {
    local ns="prefetch-images"
    local name="$1"

    make image-prefetcher-deploy-bin
    local image_prefetcher_deploy_bin
    image_prefetcher_deploy_bin="$(make print-image-prefetcher-deploy-bin)"
    local image_prefetcher_version
    image_prefetcher_version="$(go -C tools/test list -m -f '{{.Version}}' github.com/stackrox/image-prefetcher/deploy)"

    info "Using ${image_prefetcher_deploy_bin} ${image_prefetcher_version} for image prefetch deployment"

    local manifest
    manifest=$(mktemp)

    local kubelet_image_creds
    case "${KUBERNETES_PROVIDER}" in
    gke)
        flavor=vanilla
        kubelet_image_creds=GKE
        ;;
    eks|aks)
        flavor=vanilla
        kubelet_image_creds="" # i.e. disabled
        ;;
    ocp)
        flavor=ocp
        kubelet_image_creds="" # i.e. disabled
        ;;
    *)
        die "unsupported KUBERNETES_PROVIDER: ${KUBERNETES_PROVIDER}"
        ;;
    esac

    # daemonset, etc
    ${image_prefetcher_deploy_bin} \
        --use-kubelet-image-credential-integration="${kubelet_image_creds}" \
        --version="${image_prefetcher_version}" \
        --k8s-flavor="$flavor" \
        --secret=stackrox \
        --collect-metrics \
        --namespace="$ns" \
        "$name" > "$manifest"

    # image list
    local image_list
    image_list=$(mktemp)
    populate_prefetcher_image_list "$name" "${image_list}"

    # Filter out gcr.io images on non-GKE clusters (they require GKE-specific credentials)
    if [[ "${KUBERNETES_PROVIDER}" != "gke" ]]; then
        local filtered_image_list
        filtered_image_list=$(mktemp)
        info "Filtering out *.gcr.io images for non-GKE cluster"
        grep -v -E '^([^/]+\.)?gcr\.io/' "${image_list}" > "${filtered_image_list}" || true
        mv "${filtered_image_list}" "${image_list}"
    fi

    echo "---" >> "$manifest"
    kubectl create --dry-run=client -o yaml configmap "$name" --from-file="images.txt=$image_list" >> "$manifest"

    # pull secret
    REGISTRY_PASSWORD="${QUAY_RHACS_ENG_RO_PASSWORD}" \
    REGISTRY_USERNAME="${QUAY_RHACS_ENG_RO_USERNAME}" \
    NAMESPACE=$ns \
      make -C operator stackrox-image-pull-secret

    # apply configmap, daemonset etc
    retry 5 true kubectl apply --namespace=$ns -f "$manifest"
    info "Image pre-fetcher is now running in the background. Its status will be checked later (look for message starting with ${image_prefetcher_await_msg_prefix}). Proceeding with other tasks in the meantime."
    rm -f "$image_list" "$manifest"
}

image_prefetcher_prebuilt_await() {
    if [[ "${IMAGE_PREFETCH_DISABLED:-false}" == "true" ]]; then
        return
    fi

    info "${image_prefetcher_await_msg_prefix} of pre-built images to complete..."
    junit_wrap image-prefetcher-prebuilt-await \
               "Waiting for pre-fetcher of pre-built images to complete." \
               "See log for error details." \
               _image_prefetcher_prebuilt_await
}

image_prefetcher_system_await() {
    if [[ "${IMAGE_PREFETCH_DISABLED:-false}" == "true" ]]; then
        return
    fi

    info "${image_prefetcher_await_msg_prefix} of system images to complete..."
    junit_wrap image-prefetcher-system-await \
               "Waiting for pre-fetcher of system images to complete." \
               "See log for error details." \
               _image_prefetcher_system_await
}

_image_prefetcher_prebuilt_await() {
    case "$CI_JOB_NAME" in

    # Note: when adding a case for a new test job below, add a image_prefetcher_prebuilt_await call
    # at the last moment before any of the prebuilt images is used. (See other existing examples.)
    # This way we save time since prefetching can happen in parallel with whatever other setup the test job needs.

    *qa-e2e-tests*)
        image_prefetcher_await_set qa-e2e
        ;;
    *nongroovy-e2e-tests*)
        image_prefetcher_await_set qa-nongroovy-e2e
        ;;
    *compatibility-tests)
        image_prefetcher_await_set compatibility
        ;;
    *-operator-e2e-tests)
        image_prefetcher_await_set operator-e2e
        # TODO(ROX-20508): pre-fetch images of the release from which operator upgrade test starts as well.
        ;;
    *)
        info "No pre-built image prefetching is currently performed for: ${CI_JOB_NAME}. Nothing to wait for."
        ;;
    esac
}

_image_prefetcher_system_await() {
    case "$CI_JOB_NAME" in
    # ROX-24818: GKE is excluded from system image prefetch as it causes
    # flakes in test.
    *-operator-e2e-tests|*ocp*qa-e2e-tests*)
        image_prefetcher_await_set stackrox-images
        ;;
    # Enabling scanner V4 installation tests as well, even though they also run on GKE,
    # for gathering some more data points for CI reliability.
    *-scanner-v4-install-tests)
        image_prefetcher_await_set stackrox-images
        ;;
    *)
        info "No system image prefetching is performed for: ${CI_JOB_NAME}. Nothing to wait for."
        ;;
    esac
}

image_prefetcher_await_set() {
    local ns="prefetch-images"
    local name="$1"
    local extra_fields='{"build_id": "'"${BUILD_ID:-}"'", "job_name": "'"${JOB_NAME:-}"'", "orchestrator": "'"${ORCHESTRATOR_FLAVOR:-}"'", "build_tag": "'"${STACKROX_BUILD_TAG:-}"'"}'

    info "Waiting for image prefetcher set ${name} to complete..."
    if kubectl rollout status daemonset "$name" -n "$ns" --timeout 15m; then
        info "All images in the set are now pre-fetched."
    else
        info "WARNING: Pre-fetching failed to complete in time."
        info "To investigate closer, go to https://console.cloud.google.com/bigquery and run a query such as:"
        local query
        query=$(mktemp)
        cat > "${query}" <<- EOM

            SELECT started_at, duration_ms, image, error
            FROM \`acs-san-stackroxci.ci_metrics.stackrox_image_prefetches\`
            WHERE error IS NOT NULL AND
            $(echo "${extra_fields}" | jq -r '[to_entries | .[] | select(.value != "") | (.key + "=\"" + .value + "\"")] | join(" AND ")')
            ORDER BY started_at DESC LIMIT 1000

EOM
        cat "${query}"
        info "Note: The data is imported into the table periodically: https://github.com/stackrox/stackrox/actions/workflows/batch-load-test-metrics.yml"

        if [[ -n ${ARTIFACT_DIR:-} ]]; then
            local prefetcher_help="$ARTIFACT_DIR/image-pre-fetcher-${name}-failure-summary.html"
            cat > "${prefetcher_help}" <<- EOM
                <html>
                <head>
                <title>Image pre-fetcher ${name} failure</title>
                <style>
                  body { color: #e8e8e8; background-color: #424242; font-family: "Roboto", "Helvetica", "Arial", sans-serif }
                  a { color: #ff8caa }
                  a:visited { color: #ff8caa }
                </style>
                </head>
                <body>

                Waiting for image prefetcher set ${name} to complete timed out.<br>
                To investigate closer, go to <a target="_blank" href="https://console.cloud.google.com/bigquery">BigQuery</a> and run a query such as the following:
                <br>
                <pre>
EOM
            cat >> "${prefetcher_help}" "${query}"
            cat >> "${prefetcher_help}" <<- EOM
                </pre>
                Note: The data is imported into the table <a target="_blank" href="https://github.com/stackrox/stackrox/actions/workflows/batch-load-test-metrics.yml">periodically</a>.
                <br><br>
                </body>
                </html>
EOM
        fi
        rm -f "${query}"
    fi
    info "Now retrieving prefetcher metrics..."
    make image-prefetcher-deploy-bin
    local image_prefetcher_deploy_bin
    image_prefetcher_deploy_bin="$(make print-image-prefetcher-deploy-bin)"
    local fetcher_metrics
    fetcher_metrics="$(mktemp --suffix=.csv)"
    local fetcher_metrics_json
    fetcher_metrics_json="$(mktemp --suffix=.json)"
    if ! "${image_prefetcher_deploy_bin}" --fetch-metrics --namespace="${ns}" "${name}" > "${fetcher_metrics_json}"; then
        die "Failed to fetch prefetcher metrics for set ${name}"
    fi
    # See the stackrox_image_prefetches table definition in https://github.com/stackrox/automation-iac/blob/main/resources/testing/stackrox-ci/metrics.tf
    # for the order of columns.
    if ! jq --raw-output \
      --argjson cols '["attempt_id", "started_at", "image", "duration_ms", "node", "size_bytes", "error", "build_id", "job_name", "orchestrator", "build_tag"]' \
      --argjson extra "${extra_fields}" \
      'map(.started_at = (.started_at | todate) | ($extra+.) as $row | $cols | map($row[.])) as $rows | $cols, $rows[] | @csv' \
      "${fetcher_metrics_json}" > "${fetcher_metrics}"; then
        info "WARNING: Failed to convert image prefetcher metrics to CSV with extra fields ${extra_fields}"
        info "Dumping the input JSON file:"
        jq . < "${fetcher_metrics_json}"
        die "Failed to convert image prefetcher metrics to CSV, aborting."
    fi
    rm -f "${fetcher_metrics_json}"

    setup_gcp
    if save_image_prefetches_metrics "${fetcher_metrics}"; then
        info "Image pre-fetcher metrics retrieved and saved."
    else
        info "WARNING: failed to save image pre-fetcher metrics."
    fi
    rm -f "${fetcher_metrics}"
}

service_get_endpoint() {
    jq -r '.status.loadBalancer.ingress // error("List of ingress points of LB " + .metadata.name + " is empty.") | .[0] | .hostname // .ip'
}

populate_prefetcher_image_list() {
    local name="$1"
    local image_list="$2"

    case "$name" in
    stackrox-images)
        local image_tag_list
        image_tag_list=$(mktemp)
        populate_stackrox_image_list "${image_tag_list}"
        # convert format from "basename tag" to "quay.io/.../basename:tag" expected by pre-fetcher
        awk '{print "quay.io/rhacs-eng/" $1 ":" $2}' "$image_tag_list" > "$image_list"
        rm -f "$image_tag_list"
        ;;
    operator-e2e)
        # shellcheck disable=SC2046
        grep PREFETCH-THIS-IMAGE -h -A 1 $(find operator/tests/ -type f) | awk '$1 == "image:" {print $2}' | sort -u > "$image_list"
        ;;
    qa-e2e)
        cp "$SCRIPTS_ROOT/qa-tests-backend/scripts/images-to-prefetch.txt" "$image_list"
        ;;
    qa-nongroovy-e2e)
        cp "$SCRIPTS_ROOT/tests/images-to-prefetch.txt" "$image_list"
        ;;
    nongroovy-compatibility)
        cp "$SCRIPTS_ROOT/tests/images-to-prefetch.txt" "$image_list"
        ;;
    compatibility)
        cp "$SCRIPTS_ROOT/qa-tests-backend/scripts/images-to-prefetch.txt" "$image_list"
        ;;
    *)
        die "ERROR: An unsupported image prefetcher target was requested: $name"
        ;;
    esac
}

populate_stackrox_image_list() {
    local image_list="$1"

    local tag
    tag="${MAIN_IMAGE_TAG:-"$(make --quiet --no-print-directory tag)"}"

    local operator_controller_tag
    operator_controller_tag="$(BUILD_TAG="${tag}" make -C operator --quiet --no-print-directory tag)"

    local operator_metadata_tag
    operator_metadata_tag="v${operator_controller_tag}"

    # Require images based on the job
    case "$CI_JOB_NAME" in
        *-operator-e2e-tests)
            cat >> "${image_list}" << END
stackrox-operator ${operator_controller_tag}
stackrox-operator-bundle ${operator_metadata_tag}
stackrox-operator-index ${operator_metadata_tag}
main ${tag}
central-db ${tag}
collector ${tag}
scanner-v4 ${tag}
scanner-v4-db ${tag}
END
            ;;
        *-race-condition-qa-e2e-tests)
            local base_tag="${tag%-rcd}"
            local rcd_tag="${base_tag}-rcd"
            cat >> "${image_list}" << END
central-db ${base_tag}
main ${rcd_tag}
roxctl ${base_tag}
END
            if is_in_PR_context && ! pr_has_label "ci-build-race-condition-debug"; then
                echo "ERROR: Your PR is missing the \"ci-build-race-condition-debug\" label."
                echo "ERROR: This label is required to build the images for $CI_JOB_NAME."
                # Quietly continue to allow labels added after tests start.
                # Otherwise this message will surface in the Prow log when
                # images timeout out below.
            fi
            ;;
        *-scanner-v4-install-tests)
            cat >> "${image_list}" << END
stackrox-operator ${operator_controller_tag}
stackrox-operator-bundle ${operator_metadata_tag}
stackrox-operator-index ${operator_metadata_tag}
main ${tag}
central-db ${tag}
collector ${tag}
scanner-v4 ${tag}
scanner-v4-db ${tag}
roxctl ${tag}
END
            ;;
        *nongroovy-e2e-tests*|*qa-e2e-tests*|*ui-e2e-tests*)
            if [[ "${USE_KONFLUX_IMAGES:-false}" == "true" ]]; then
                cat >> "${image_list}" << END
release-operator ${operator_controller_tag}
release-operator-bundle ${operator_metadata_tag}
release-main ${operator_controller_tag}
release-central-db ${operator_controller_tag}
release-collector ${operator_controller_tag}
release-fact ${operator_controller_tag}
release-scanner-v4 ${operator_controller_tag}
release-scanner-v4-db ${operator_controller_tag}
release-roxctl ${operator_controller_tag}
END
            else
                cat >> "${image_list}" << END
stackrox-operator ${operator_controller_tag}
stackrox-operator-bundle ${operator_metadata_tag}
main ${tag}
central-db ${tag}
collector ${tag}
fact ${tag}
scanner-v4 ${tag}
scanner-v4-db ${tag}
roxctl ${tag}
END
            fi
            ;;
        *)
            if [[ "${USE_KONFLUX_IMAGES:-false}" == "true" ]]; then
                cat >> "${image_list}" << END
release-central-db ${tag}
release-main ${tag}
release-roxctl ${tag}
END
            else
                cat >> "${image_list}" << END
central-db ${tag}
main ${tag}
roxctl ${tag}
END
            fi
            ;;
    esac

    if [[ "${DEPLOY_STACKROX_VIA_OPERATOR:-}" == "true" ]]; then
        cat >> "${image_list}" << END
stackrox-operator ${operator_controller_tag}
stackrox-operator-bundle ${operator_metadata_tag}
stackrox-operator-index ${operator_metadata_tag}
END
    fi

    # Remove duplicates.
    unique="$(mktemp)"
    sort -u "${image_list}" > "${unique}"
    cat "${unique}" > "${image_list}"
    rm -f "${unique}"
}

check_rhacs_eng_image_exists() {
    local name="$1"
    local tag="$2"

    local url="https://quay.io/api/v1/repository/rhacs-eng/$name/tag/?onlyActiveTags=true&specificTag=$tag"
    info "Checking for $name using $url"
    local check
    local extra_args=()
    local public_images=("stackrox-operator-index")
    if [[ -n "${QUAY_RHACS_ENG_BEARER_TOKEN:-}" ]]; then
        extra_args+=("-H" "Authorization: Bearer ${QUAY_RHACS_ENG_BEARER_TOKEN}")
    else
        # shellcheck disable=SC2076
        if [[ ! " ${public_images[*]} " =~ " ${name} " ]]; then
            info "Warning: Checking for image existence without QUAY_RHACS_ENG_BEARER_TOKEN is not supported for image ${name}:${tag}"
            info "Warning: It is only supported for the following public image repositories: ${public_images[*]}"
        fi
    fi
    # Expand empty array safely: Bash < 4.4 treats "${arr[@]}" as unbound under set -u.
    check=$(curl --location -sS ${extra_args[@]+"${extra_args[@]}"} "$url")
    echo "$check"
    [[ "$(jq -r '.tags | first | .name' <<<"$check")" == "$tag" ]]
}

check_collector_version() {
    if ! is_release_version "$(make --quiet --no-print-directory collector-tag)"; then
        echo "::error::Collector tag does not look like a release tag. Please update COLLECTOR_VERSION file before releasing."
        exit 1
    fi
}

check_fact_version() {
    if ! is_release_version "$(make --quiet --no-print-directory fact-tag)"; then
        echo "::error::Fact tag does not look like a release tag. Please update FACT_VERSION file before releasing."
        exit 1
    fi
}

publish_cli() {
    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: publish_cli <tag>"
    fi

    local tag="$1"

    echo "Push roxctl to gs://sr-roxc & gs://rhacs-openshift-mirror-src/assets" >> "${GITHUB_STEP_SUMMARY}"

    local temp_dir
    temp_dir="$(mktemp -d)"
    "${SCRIPTS_ROOT}/scripts/ci/artifacts-publish/prepare-cli.sh" . "${temp_dir}"
    "${SCRIPTS_ROOT}/scripts/ci/artifacts-publish/publish.sh" "${temp_dir}" "${tag}" "gs://sr-roxc"
    "${SCRIPTS_ROOT}/scripts/ci/artifacts-publish/publish.sh" "${temp_dir}" "${tag}" "gs://rhacs-openshift-mirror-src/assets"
}

publish_openapispec() {
    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: publish_openapispec <tag>"
    fi

    local tag="$1"

    echo "Push OpenAPI spec to gs://rhacs-openshift-mirror-src/assets" >> "${GITHUB_STEP_SUMMARY}"

    local temp_dir
    temp_dir="$(mktemp -d)"
    "${SCRIPTS_ROOT}/scripts/ci/artifacts-publish/prepare-openapispec.sh" "${temp_dir}" "${tag}"
    "${SCRIPTS_ROOT}/scripts/ci/artifacts-publish/publish.sh" "${temp_dir}" "${tag}" "gs://rhacs-openshift-mirror-src/openapi-spec"
}

push_helm_charts() {
    if [[ "$#" -ne 1 ]]; then
        die "missing arg. usage: push_helm_charts <tag>"
    fi

    local tag="$1"

    echo "Publish operator Helm charts to github repository stackrox/release-artifacts and create a PR" >> "${GITHUB_STEP_SUMMARY}"

    local operator_chart_dir
    operator_chart_dir="$(mktemp -d)"

    ROX_OPERATOR_SKIP_PROTO_GENERATED_SRCS=true ./operator/hack/generate-chart.sh opensource "${tag}"
    mv operator/dist/chart "${operator_chart_dir}/opensource"
    # TODO(ROX-33131): Consider moving the downstream chart build/publishing to konflux.
    ROX_OPERATOR_SKIP_PROTO_GENERATED_SRCS=true ./operator/hack/generate-chart.sh rhacs "${tag}"
    mv operator/dist/chart "${operator_chart_dir}/rhacs"
    "${SCRIPTS_ROOT}/scripts/ci/publish-helm-charts.sh" "${tag}" "${operator_chart_dir}"
}

gitbot() {
    git -c "user.name=${GITHUB_USERNAME}" \
        -c "user.email=${GITHUB_EMAIL}" \
        -c "url.https://${GITHUB_TOKEN}:x-oauth-basic@github.com/.insteadOf=https://github.com/" \
        "${@}"
}

is_tagged() {
    local tags
    tags="$(git tag --contains)"
    [[ -n "$tags" ]]
}

is_nightly_run() {
    [[ "${BUILD_TAG:-}" =~ -nightly- ]] || [[ "${GITHUB_REF:-}" =~ nightly- ]]
}

is_in_PR_context() {
    if is_GITHUB_ACTIONS && [[ -n "${GITHUB_BASE_REF:-}" ]]; then
        return 0
    elif is_OPENSHIFT_CI && [[ -n "${PULL_NUMBER:-}" ]]; then
        return 0
    elif is_OPENSHIFT_CI && [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
        # bin, test-bin, images
        local pull_request
        pull_request=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].pulls[0].number' 2>&1) || return 1
        [[ "$pull_request" =~ ^[0-9]+$ ]] && return 0
    fi

    return 1
}

# Returns 0 when the current PR only changes files under the given path prefix.
# Returns 1 for non-PR contexts (postsubmit, periodic) so callers always run.
changes_limited_to() {
    local prefix="${1:?usage: changes_limited_to <path-prefix>}"

    is_in_PR_context || return 1

    local base_ref
    if is_OPENSHIFT_CI; then
        base_ref="${PULL_BASE_SHA:-}"
    elif is_GITHUB_ACTIONS; then
        if [[ -n "${GITHUB_BASE_REF:-}" ]]; then
            git fetch --depth=1 origin "${GITHUB_BASE_REF}" 2>/dev/null || return 1
            base_ref="origin/${GITHUB_BASE_REF}"
        fi
    fi
    if [[ -z "${base_ref:-}" ]]; then
        return 1
    fi

    local changed
    changed="$(git diff --name-only "${base_ref}...HEAD" 2>/dev/null)" || return 1
    if [[ -z "$changed" ]]; then
        return 1
    fi

    ! grep -qv "^${prefix}" <<< "$changed"
}

get_PR_number() {
    if is_OPENSHIFT_CI && [[ -n "${PULL_NUMBER:-}" ]]; then
        echo "${PULL_NUMBER}"
        return 0
    elif is_OPENSHIFT_CI && [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
        # bin, test-bin, images
        local pull_request
        pull_request=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].pulls[0].number' 2>&1) || {
            echo 2>&1 "ERROR: Could not determine a PR number"
            return 1
        }
        if [[ "$pull_request" =~ ^[0-9]+$ ]]; then
            echo "$pull_request"
            return 0
        fi
    elif is_GITHUB_ACTIONS; then
        local pull_request
        pull_request=$(jq --raw-output .pull_request.number "$GITHUB_EVENT_PATH") || {
            echo 2>&1 "ERROR: Could not determine a PR number"
            return 1
        }
        if [[ "$pull_request" =~ ^[0-9]+$ ]]; then
            echo "$pull_request"
            return 0
        fi
    fi

    echo 2>&1 "ERROR: Could not determine a PR number"

    return 1
}

is_openshift_CI_rehearse_PR() {
    [[ "$(get_repo_full_name)" == "openshift/release" ]]
}

get_branch_name() {
    # Returns the PR branch name (sometimes that's called PR source branch), e.g. 'johndoe/ROX-23456-fix-branch-name'.
    # For non-PRs, returns branch name where the commit happened, e.g. 'master'.
    if is_OPENSHIFT_CI; then
        # Prow variables doc: https://docs.prow.k8s.io/docs/jobs/#job-environment-variables
        if [[ -n "${PULL_HEAD_REF:-}" ]]; then
            # presubmit runs
            echo "${PULL_HEAD_REF}"
        elif [[ -n "${PULL_BASE_REF:-}" ]]; then
            # postsubmit and batch runs
            echo "${PULL_BASE_REF}"
        elif [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
            # periodics - CLONEREFS_OPTIONS exists in binary_build_commands and images.
            local base_ref
            base_ref="$(jq -r <<<"${CLONEREFS_OPTIONS}" '.refs[0].base_ref')" || die "invalid CLONEREFS_OPTIONS yaml"
            if [[ "$base_ref" == "null" ]]; then
                die "expect: base_ref in CLONEREFS_OPTIONS.refs[0]"
            fi
            echo "${base_ref}"
        else
            die "Expected PULL_HEAD_REF or PULL_BASE_REF or CLONEREFS_OPTIONS"
        fi
    elif is_GITHUB_ACTIONS; then
        # GHA doc: https://docs.github.com/en/actions/writing-workflows/choosing-what-your-workflow-does/store-information-in-variables#default-environment-variables
        local ref="${GITHUB_HEAD_REF:-${GITHUB_REF_NAME:-}}"
        if [[ -z "${ref}" ]]; then
            die "Expected GITHUB_HEAD_REF or GITHUB_REF_NAME"
        fi
        echo "${ref}"
    else
        die "unsupported"
    fi
}

get_repo_full_name() {
    if is_GITHUB_ACTIONS; then
        [[ -n "${GITHUB_REPOSITORY:-}" ]] || die "expect: GITHUB_REPOSITORY"
        echo "${GITHUB_REPOSITORY}"
    elif is_OPENSHIFT_CI; then
        if [[ -n "${REPO_OWNER:-}" ]]; then
            # presubmit, postsubmit and batch runs
            # (ref: https://github.com/kubernetes/test-infra/blob/master/prow/jobs.md#job-environment-variables)
            [[ -n "${REPO_NAME:-}" ]] || die "expect: REPO_NAME"
            echo "${REPO_OWNER}/${REPO_NAME}"
        elif [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
            # periodics - CLONEREFS_OPTIONS exists in binary_build_commands and images.
            local org
            local repo
            org="$(jq -r <<<"${CLONEREFS_OPTIONS}" '.refs[0].org')" || die "invalid CLONEREFS_OPTIONS yaml"
            repo="$(jq -r <<<"${CLONEREFS_OPTIONS}" '.refs[0].repo')" || die "invalid CLONEREFS_OPTIONS yaml"
            if [[ "$org" == "null" ]] || [[ "$repo" == "null" ]]; then
                die "expect: org and repo in CLONEREFS_OPTIONS.refs[0]"
            fi
            echo "${org}/${repo}"
        else
            die "Expect REPO_OWNER/NAME or CLONEREFS_OPTIONS"
        fi
    else
        die "unsupported"
    fi
}

get_commit_sha() {
    if is_OPENSHIFT_CI; then
        echo "${PULL_PULL_SHA:-${PULL_BASE_SHA}}"
    elif is_GITHUB_ACTIONS; then
        git rev-parse --verify HEAD
    else
        die "unsupported"
    fi
}

pr_has_label() {
    if [[ -z "${1:-}" ]]; then
        die "usage: pr_has_label <expected label> [<pr details>]"
    fi

    local expected_label="$1"
    local pr_details
    local exitstatus=0
    pr_details="${2:-$(get_pr_details)}" || exitstatus="$?"
    if [[ "$exitstatus" != "0" ]]; then
        info "Warning: checking for a label in a non PR context: details: ${pr_details}, exitstatus: ${exitstatus}"
        return 1
    fi

    if is_openshift_CI_rehearse_PR; then
        pr_has_label_in_body "${expected_label}" "$pr_details"
    else
        jq '([.labels | .[].name]  // []) | .[]' -r <<<"$pr_details" | grep -qx "${expected_label}"
    fi
}

pr_has_label_in_body() {
    if [[ "$#" -ne 2 ]]; then
        die "usage: pr_has_label_in_body <expected label> <pr details>"
    fi

    local expected_label="$1"
    local pr_details="$2"

    [[ "$(jq -r '.body' <<<"$pr_details")" =~ \/label:[[:space:]]*$expected_label ]]
}

# pr_has_pragma() - returns true if a pragma exists. A pragma is a key with
# value in the description body of a PR that influences how CI behaves.
# e.g. /pragma gk_release_channel:rapid.
pr_has_pragma() {
    if [[ "$#" -ne 1 ]]; then
        die "usage: pr_has_pragma <key>"
    fi

    local pr_details
    if ! pr_details="$(get_pr_details)"; then
        info "Warning: checking for a pragma in a non PR context"
        return 0
    fi

    local key_to_check="$1"
    [[ "$(jq -r '.body' <<<"$pr_details")" =~ \/pragma:[[:space:]]*$key_to_check: ]]
}

# pr_get_pragma() - outputs the pragma key value if it exists.
pr_get_pragma() {
    if [[ "$#" -ne 1 ]]; then
        die "usage: pr_get_pragma <key>"
    fi

    local pr_details
    if ! pr_details="$(get_pr_details)"; then
        echo ''
        return 0
    fi

    local key_to_check="$1"
    while IFS= read -r line; do
        if [[ "$line" =~ \/pragma:[[:space:]]*$key_to_check:[[:space:]]*(.+) ]]; then
            # shellcheck disable=SC2001
            echo "${BASH_REMATCH[1]}" | sed -e 's/[[:space:]]*$//'
        fi
    done <<< "$(jq -r '.body' <<<"$pr_details")"
}

# get_pr_details() from GitHub and display the result. Exits 1 if not run in CI in a PR context.
_PR_DETAILS=""
_PR_DETAILS_CACHE_FILE="/tmp/PR_DETAILS_CACHE.json"
get_pr_details() {
    local pull_request
    local org
    local repo

    if [[ -n "${_PR_DETAILS}" ]]; then
        echo "${_PR_DETAILS}"
        return 0
    fi
    if [[ -e "${_PR_DETAILS_CACHE_FILE}" ]]; then
        _PR_DETAILS="$(cat "${_PR_DETAILS_CACHE_FILE}")"
        echo "${_PR_DETAILS}"
        return 0
    fi

    _not_a_PR() {
        echo "This does not appear to be a PR context" >&2
        echo '{ "msg": "this is not a PR" }'
        exit 1
    }

    if is_OPENSHIFT_CI; then
        if [[ -n "${JOB_SPEC:-}" ]]; then
            pull_request=$(jq -r <<<"$JOB_SPEC" '.refs.pulls[0].number')
            org=$(jq -r <<<"$JOB_SPEC" '.refs.org')
            repo=$(jq -r <<<"$JOB_SPEC" '.refs.repo')
        elif [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
            pull_request=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].pulls[0].number')
            org=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].org')
            repo=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].repo')
        else
            echo "Expect a JOB_SPEC or CLONEREFS_OPTIONS" >&2
            exit 2
        fi
        [[ "${pull_request}" == "null" ]] && _not_a_PR
    elif is_GITHUB_ACTIONS; then
        pull_request="$(jq -r .pull_request.number "${GITHUB_EVENT_PATH}")" || _not_a_PR
        [[ "${pull_request}" == "null" ]] && _not_a_PR
        org="${GITHUB_REPOSITORY_OWNER}"
        repo="${GITHUB_REPOSITORY#*/}"
    else
        echo "Unsupported CI" >&2
        exit 2
    fi

    local headers url pr_details

    headers=()
    if [[ -n "${GITHUB_TOKEN:-}" ]]; then
        headers+=(-H "Authorization: token ${GITHUB_TOKEN}")
    fi

    url="https://api.github.com/repos/${org}/${repo}/pulls/${pull_request}"

    if ! pr_details=$(curl --retry 5 --retry-connrefused -sS "${headers[@]}" "${url}"); then
        echo "Github API error: $pr_details, exit code: $?" >&2
        exit 2
    fi

    if [[ "$(jq .id <<<"$pr_details")" == "null" ]]; then
        # A valid PR response is expected at this point
        echo "Invalid response from GitHub: $pr_details" >&2
        exit 2
    fi
    _PR_DETAILS="$pr_details"
    echo "$pr_details" | tee "${_PR_DETAILS_CACHE_FILE}"
}

openshift_ci_mods() {
    info "BEGIN OpenShift CI mods"

    ensure_writable_bash_env

    openshift_ci_debug

    info "Current Status:"
    "$ROOT/status.sh" || true

    # These are not set in the binary_build_commands or image build envs.
    export CI=true
    export OPENSHIFT_CI=true

    if is_in_PR_context && ! is_openshift_CI_rehearse_PR; then
        local sha
        if [[ -n "${PULL_PULL_SHA:-}" ]]; then
            sha="${PULL_PULL_SHA}"
        else
            sha=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].pulls[0].sha') || echo "WARNING: Cannot find pull sha"
        fi
        if [[ -n "${sha:-}" ]] && [[ "$sha" != "null" ]]; then
            info "Will checkout SHA to match PR: $sha"
            git checkout "$sha"
            git submodule update
        else
            echo "WARNING: Could not determine a SHA for this PR, ${sha:-}"
        fi
    fi

    # Target a tag if HEAD is tagged.
    BUILD_TAG="$(git describe --exact-match --tags HEAD)" || echo "Warning: Cannot get tag"
    export BUILD_TAG

    # For gradle
    export GRADLE_USER_HOME="${HOME}"

    handle_nightly_runs

    info "Status after mods:"
    "$ROOT/status.sh" || true

    STACKROX_BUILD_TAG=$(make --quiet --no-print-directory tag)
    export STACKROX_BUILD_TAG

    info "END OpenShift CI mods"
}

# openshift_ci_debug() - store useful state (env & git) to help debug CI.
# NOTE: only run before any creds are imported to the environment.
openshift_ci_debug() {
    local debug="${ARTIFACT_DIR:-/tmp}/debug.txt"

    echo "Env A-Z dump:" > "${debug}"
    env | sort | grep -E '^[A-Z]' >> "${debug}" || true

    ensure_writable_home_dir

    # Prevent fatal error "detected dubious ownership in repository" from recent git.
    git config --global --add safe.directory "$(pwd)"

    echo "Git log:" >> "${debug}"
    git log --oneline --decorate -n 20 >> "${debug}" || true

    echo "Recent git refs:" >> "${debug}"
    git for-each-ref --format='%(creatordate) %(refname)' --sort=creatordate | tail -20 >> "${debug}"
}

ensure_writable_home_dir() {
    # Single step test jobs do not have HOME
    if [[ -z "${HOME:-}" ]] || ! touch "${HOME}/openshift-ci-write-test"; then
        info "HOME (${HOME:-unset}) is not set or not writeable, using mktemp dir"
        HOME=$( mktemp -d )
        export HOME
        info "HOME is now $HOME"
    fi
}

openshift_ci_import_creds() {
    shopt -s nullglob
    for cred in /tmp/vault/**/[A-Z]*; do
        export "$(basename "$cred")"="$(cat "$cred")"
    done
}

unset_namespace_env_var() {
    # NAMESPACE is injected by OpenShift CI for the cluster that is running the
    # tests but this can have side effects for stackrox tests due to its use as
    # the default namespace e.g. with helm.
    if [[ -n "${NAMESPACE:-}" ]]; then
        export OPENSHIFT_CI_NAMESPACE="$NAMESPACE"
        unset NAMESPACE
    fi
}

openshift_ci_e2e_mods() {
    unset_namespace_env_var

    # The incoming KUBECONFIG is for the openshift/release cluster and not the
    # e2e test cluster.
    if [[ -n "${KUBECONFIG:-}" ]]; then
        info "There is an incoming KUBECONFIG in ${KUBECONFIG}"
        export OPENSHIFT_CI_KUBECONFIG="$KUBECONFIG"
    fi
    KUBECONFIG="$(mktemp)"
    info "KUBECONFIG set: ${KUBECONFIG}"
    export KUBECONFIG

    # KUBERNETES_{PORT,SERVICE} env values interact with commandline kubectl tests
    if env | grep -e ^KUBERNETES_; then
        local envfile
        envfile="$(mktemp)"
        info "Will clear ^KUBERNETES_ env"
        env | grep -e ^KUBERNETES_ | cut -d= -f1 | awk '{ print "unset", $1 }' > "$envfile"
        # shellcheck disable=SC1090
        source "$envfile"
    fi

    if [[ "${JOB_NAME:-}" =~ -eks- ]]; then
        # Explicitly set AWS creds from the stackrox-stackrox-e2e-tests vault to
        # override any from other vaults e.g. automation-flavors.
        AWS_ACCESS_KEY_ID="$(cat /tmp/vault/stackrox-stackrox-e2e-tests/AWS_ACCESS_KEY_ID)"
        AWS_SECRET_ACCESS_KEY="$(cat /tmp/vault/stackrox-stackrox-e2e-tests/AWS_SECRET_ACCESS_KEY)"
        export AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
        aws sts get-caller-identity | jq -r '.Arn'
    fi
}

operator_e2e_test_setup() {
    # TODO(ROX-11901): pass the brand explicitly from the CI config file rather than hardcode here
    registry_ro_login "quay.io/rhacs-eng"
    export ROX_PRODUCT_BRANDING="RHACS_BRANDING"

    # $NAMESPACE is set by OpenShift CI, but confuses `operator-sdk scorecard` which runs against
    # a completely different cluster, where this namespace does not even exist.
    # Note that even though unsetting the variable turns out not to be sufficient for `operator-sdk scorecard`
    # (still gets the namespace from *somewhere*), we're keeping this here as it might affect other tools.
    unset_namespace_env_var
}

handle_nightly_runs() {
    if ! is_OPENSHIFT_CI; then
        die "Only for OpenShift CI"
    fi

    local nightly_tag_prefix
    nightly_tag_prefix="$(git describe --tags --abbrev=0 --exclude '*-nightly-*')-nightly-"
    if ! is_in_PR_context && [[ "${JOB_NAME_SAFE:-}" =~ ^nightly- ]]; then
        ci_export BUILD_TAG "${nightly_tag_prefix}$(date '+%Y%m%d')"
    fi
}

handle_nightly_binary_version_mismatch() {
    if ! is_OPENSHIFT_CI; then
        die "Only for OpenShift CI"
    fi

    if is_in_PR_context || ! [[ "${JOB_NAME_SAFE:-}" =~ ^nightly- ]]; then
        return 0
    fi

    # JOB_NAME_SAFE is not set in test_binary_build_commands context for
    # periodics, so the roxctl produced in that step will cause deploy.sh to
    # fail.

    if ! is_in_PR_context; then
        info "Debug:"
        echo "JOB_NAME: ${JOB_NAME:-}"
        echo "JOB_NAME_SAFE: ${JOB_NAME_SAFE:-}"
    fi

    info "Correcting binary versions for nightly e2e tests"
    echo "Current roxctl is: $(command -v roxctl || true), version: $(roxctl version || true)"

    if ! [[ "$(roxctl version || true)" =~ nightly-$(date '+%Y%m%d') ]]; then
        make cli_host-arch
        make cli-install
        echo "Replacement roxctl is: $(command -v roxctl || true), version: $(roxctl version || true)"
    fi
}

store_qa_test_results() {
    if ! is_CI; then
        return
    fi

    local to="${1:-qa-tests}"

    info "Copying qa-tests-backend results to $to"

    for test_results in qa-tests-backend/build/test-results/*; do
        store_test_results "$test_results" "$to"
    done
}

remove_qa_test_results() {
    rm -rf qa-tests-backend/build/test-results
}

stored_test_results() {
    echo "${ARTIFACT_DIR}/junit-$1"
}

store_test_results() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: store_test_results <from> <to>"
    fi

    if ! is_CI; then
        return
    fi
    if [[ -z "${ARTIFACT_DIR:-}" ]]; then
        warn "ARTIFACT_DIR is not set, skipping store_test_results"
        return
    fi

    local from="$1"
    local to="$2"

    info "Copying test results from $from to $to"

    local dest
    dest="$(stored_test_results "$to")"

    mkdir -p "$dest"
    cp -a "$from" "$dest" || true # (best effort)
}

post_process_test_results() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: post_process_test_results <slack attachments file.json> <summary output.json>"
    fi

    if ! is_OPENSHIFT_CI; then
        return 0
    fi

    if [[ -z "${ARTIFACT_DIR:-}" ]]; then
        info "ERROR: ARTIFACT_DIR is not set which is expected in openshift CI"
        return 0
    fi

    local slack_attachments_file="$1"
    local summary_file="$2"
    local csv_output
    local extra_args=()
    local base_link
    local create_jiras
    local jira_project="ROX"
    local prow_job_link

    set +u
    {
        info "Post processing junit records to JIRA issues, BigQuery metrics and Slack attachments as appropriate"

        prow_job_link="$(make_prow_job_link)"

        if is_in_PR_context; then
            if pr_has_label "ci-test-junit-processing"; then
                create_jiras="true"
            else
                create_jiras="false"
            fi
            jira_project="RS"
        else
            if [[ "${PULL_BASE_REF:-unknown}" =~ ^release ]]; then
                create_jiras="false"
            elif [[ "${JOB_NAME:-unknown}" =~ interop ]]; then
                create_jiras="false"
            else
                create_jiras="true"
            fi
        fi

        if [[ "${create_jiras}" == "false" ]]; then
            extra_args=(--dry-run)
            info "Will use junit2jira to create CSV for BigQuery input"
        else
            info "Will create JIRA issues for junit failures found in ${ARTIFACT_DIR}"
        fi

        csv_output="$(mktemp --suffix=.csv)"
        base_link="$(get_base_link)"
        curl --retry 5 --retry-connrefused -SsfL https://github.com/stackrox/junit2jira/releases/download/v0.0.31/junit2jira-linux-amd64 -o junit2jira && \
        chmod +x junit2jira && \
        ./junit2jira \
            --enable-auto-priority \
            -base-link "${base_link}" \
            -build-id "${BUILD_ID}" \
            -build-link "${prow_job_link}" \
            -build-tag "${STACKROX_BUILD_TAG}" \
            -csv-output "${csv_output}" \
            -jira-project "${jira_project}" \
            -jira-url "https://redhat.atlassian.net/" \
            -job-name "${JOB_NAME}" \
            -junit-reports-dir "${ARTIFACT_DIR}" \
            -orchestrator "${ORCHESTRATOR_FLAVOR:-PROW}" \
            -threshold 10 \
            -html-output "$ARTIFACT_DIR/junit2jira-summary.html" \
            -slack-output "${slack_attachments_file}" \
            -summary-output "${summary_file}" \
            "${extra_args[@]}"

        save_test_metrics "${csv_output}"
    } || true
    set -u
}

get_base_link() {
    # We need a link to repository. In case it's not part of job spec (e.g., periodic`s)
    # we will fallback to short commit
    local base_link=""
    if [[ "${JOB_SPEC:-}" ]]; then
        base_link="$(echo "$JOB_SPEC" | jq ".refs.base_link | select( . != null )" -r)"
    fi
    if [[ -z "${base_link}" ]]; then
        base_link="https://github.com/stackrox/stackrox/commit/$(make --quiet --no-print-directory shortcommit)"
    fi
    echo "${base_link}"
}

gate_flaky_tests() {
    local exit_code="$1"

    if [[ "${exit_code}" == "0" ]]; then
        exit "${exit_code}"
    fi

    # Gating flaky tests is enabled only on PRs.
    if ! is_in_PR_context; then
        exit "${exit_code}"
    fi

    # Prepare flakechecker
    curl --retry 5 --retry-connrefused -SsfL https://github.com/stackrox/junit2jira/releases/download/v0.0.31/flakechecker-linux-amd64 -o /tmp/flakechecker || exit "${exit_code}"
    chmod +x /tmp/flakechecker
    setup_gcp || echo "setup_gcp called"

    # Run flakechecker for failed test
    local config_file="${SCRIPTS_ROOT}/scripts/ci/flakechecker/flake-config.yml"
    if /tmp/flakechecker -config-file "${config_file}" -job-name "${JOB_NAME}" -junit-reports-dir "${ARTIFACT_DIR}"; then
      # Flakechecker exits successfully IF AND ONLY IF it finds a NON-EMPTY set of test failures in the
      # JUnit report, AND ALL these test failures are found to be known flaky tests defined in flake-config.yml file.
      # And the recent failure ratio for found failed tests is below threshold defined in flake-config.yml.
      #
      # In this case, we change the overall exit code of the job to success, hoping that the failure was only
      # due to the tests flaky behavior (and not some other issue in the test job).
      exit 0
    else
      # Flakechecker fails in case it identified test failures which do not qualify for suppression, OR
      # in case there were no test failures at all in the JUnit report (a sign of problems elsewhere in the test job).
      #
      # In this case we keep the exit code as it was.
      exit "${exit_code}"
    fi
}

make_prow_job_link() {
    local prow_job_link="https://prow.ci.openshift.org/view/gs/origin-ci-test/"
    if is_in_PR_context; then
        prow_job_link+="pr-logs/pull/stackrox_stackrox/${PULL_NUMBER}/"
    else
        prow_job_link+="logs/"
    fi
    prow_job_link+="$JOB_NAME/$BUILD_ID"
    echo "${prow_job_link}"
}

# There are currently two openshift-ci steps where junit failures are summarized for slack.
JOB_SLACK_FAILURE_ATTACHMENTS="${SHARED_DIR:-/tmp}/job-slack-failure-attachments.json"
END_SLACK_FAILURE_ATTACHMENTS="/tmp/end-slack-failure-attachments.json"
JOB_JUNIT2JIRA_SUMMARY_FILE="${SHARED_DIR:-/tmp}/job-junit2jira-summary.json"
END_JUNIT2JIRA_SUMMARY_FILE="/tmp/end-junit2jira-summary.json"

send_slack_failure_summary() {
    if ! is_OPENSHIFT_CI || is_nightly_run; then
        return 0
    fi

    if [[ "${PULL_BASE_REF:-unknown}" =~ ^release ]]; then
        info "Skipping slack message for release branches"
        return 0
    fi

    if [[ "${JOB_TYPE:-unknown}" == "periodic" ]]; then
        info "Skipping slack message for periodics (scheduled prow jobs)"
        return 0
    fi

    if is_system_test_without_images; then
        # Avoid multiple slack messages from the e2e tests waiting for images.
        info "Skipping slack message for a system test failure when images were not found"
        return 0
    fi

    # Check env required for the job link and slack an error message when
    # undefined.
    _slack_check_env "BUILD_ID"
    _slack_check_env "JOB_NAME"
    local prow_job_link
    prow_job_link="$(make_prow_job_link)"

    local webhook_url="${TEST_FAILURES_NOTIFY_WEBHOOK}"

    _slack_check_env "PULL_BASE_SHA"
    local commit_sha="${PULL_BASE_SHA}"

    if is_in_PR_context; then
        if pr_has_label "ci-test-junit-processing"; then
            # Send to #acs-slack-ci-integration-testing when testing the
            # JUNIT -> Jira, BigQuery, Slack pipeline.
            webhook_url="${SLACK_CI_INTEGRATION_TESTING_WEBHOOK}"
            commit_sha="${PULL_PULL_SHA}"
        else
            info "Skipping slack message for PRs"
            return 0
        fi
    fi

    local org repo

    if [[ -n "${JOB_SPEC:-}" ]]; then
        org=$(jq -r <<<"$JOB_SPEC" '.refs.org')
        repo=$(jq -r <<<"$JOB_SPEC" '.refs.repo')
    elif [[ -n "${CLONEREFS_OPTIONS:-}" ]]; then
        org=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].org')
        repo=$(jq -r <<<"$CLONEREFS_OPTIONS" '.refs[0].repo')
    else
        _send_slack_error "Expect a JOB_SPEC or CLONEREFS_OPTIONS"
        return 1
    fi

    if [[ "$org" == "null" ]] || [[ "$repo" == "null" ]]; then
        _send_slack_error "Could not determine org and/or repo"
        return 1
    fi

    local commit_details_url="https://api.github.com/repos/${org}/${repo}/commits/${commit_sha}"
    local exitstatus=0
    local commit_details
    commit_details=$(curl --retry 5 --retry-connrefused -sS "${commit_details_url}") || exitstatus="$?"
    if [[ "$exitstatus" != "0" ]]; then
        _send_slack_error "Cannot get commit details: ${commit_details}"
        return 1
    fi

    _slack_check_env "JOB_NAME_SAFE"
    local job_name="${JOB_NAME_SAFE#merge-}"

    local commit_msg
    commit_msg=$(jq -r <<<"$commit_details" '.commit.message') || exitstatus="$?"
    commit_msg="${commit_msg%%$'\n'*}" # use first line of commit msg
    local commit_url
    commit_url=$(jq -r <<<"$commit_details" '.html_url') || exitstatus="$?"
    local author_name
    author_name=$(jq -r <<<"$commit_details" '.commit.author.name') || exitstatus="$?"
    local author_login
    author_login=$(jq -r <<<"$commit_details" '.author.login') || exitstatus="$?"
    if [[ "$exitstatus" != "0" ]]; then
        _send_slack_error "Error parsing the commit details: ${commit_details}"
        return 1
    fi

    local mention_author=""
    _set_mention_author

    local slack_attachments=""
    _make_slack_failure_attachments

    local slack_mention=""
    _make_slack_mention

    # shellcheck disable=SC2016
    local body='
{
    "text": "Prow job failure: \($job_name)",
    "blocks": [
        {
            "type": "header",
            "text": {
                "type": "plain_text",
                "text": "Prow job failure: \($job_name)"
            }
        },
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": "*Commit:* <\($commit_url)|\($commit_msg)>\n*Repo:* \($repo)\n*Author:* \($author_name)\($slack_mention)\n*Log:* \($prow_job_link)"
            }
        },
        {
            "type": "context",
            "elements": [
                {
                    "type": "mrkdwn",
                    "text": "You got tagged but have no idea why or what to do? Check <https://docs.google.com/document/d/1d5ga073jkv4CO1kAJqp8MPGpC6E1bwyrCGZ7S5wKg3w/edit#heading=h.li2pdsxtk1hu|this document>."
                }
            ]
        },
        {
            "type": "divider"
        }
    ],
    "attachments": $slack_attachments
}
'

    local payload
    if ! payload="$(jq --null-input \
                       --arg job_name "$job_name" \
                       --arg commit_url "$commit_url" \
                       --arg commit_msg "$commit_msg" \
                       --arg repo "$repo" \
                       --arg author_name "$author_name" \
                       --arg slack_mention "$slack_mention" \
                       --arg prow_job_link "$prow_job_link" \
                       --argjson slack_attachments "$slack_attachments" \
                       "$body")"; then
        _send_slack_error "Error formatting slack message: [${slack_attachments}/${payload}/$?]"
        return 1
    fi

    echo -e "About to post:\n$payload"

    local post_output
    if ! post_output="$(echo "$payload" | \
                        curl --location --silent --show-error --fail \
                             --data @- --header 'Content-Type: application/json' \
                             "$webhook_url")"; then
        _send_slack_error "Error posting to Slack: [${post_output}/$?]"
        return 1
    fi
}

_set_mention_author() {
    mention_author="false"

    # Mention the commit author if new JIRA issues were created
    if [[ -f "${JOB_JUNIT2JIRA_SUMMARY_FILE}" && \
        "$(jq -r '.newJIRAs' "${JOB_JUNIT2JIRA_SUMMARY_FILE}")" != "0" ]]; then
        mention_author="true"
    fi
    if [[ -f "${END_JUNIT2JIRA_SUMMARY_FILE}" && \
        "$(jq -r '.newJIRAs' "${END_JUNIT2JIRA_SUMMARY_FILE}")" != "0" ]]; then
        mention_author="true"
    fi
}

_make_slack_mention() {
    if [[ "${mention_author}" == "true" && "${author_login}" != "dependabot[bot]" ]]; then
        slack_mention="$("$SCRIPTS_ROOT"/scripts/ci/get-slack-user-id.sh "$author_login")"
        if [[ -n "$slack_mention" ]]; then
            slack_mention=", <@${slack_mention}>"
        else
            slack_mention=", _unable to resolve Slack user for GitHub login ${author_login}_"
        fi
    fi
}

_make_slack_failure_attachments() {
    info "Converting junit failures to slack attachments"

    slack_attachments=""
    if [[ ! -f "${JOB_SLACK_FAILURE_ATTACHMENTS}" ]]; then
        if [[ "${CREATE_CLUSTER_OUTCOME:-}" == "${OUTCOME_PASSED}" ]]; then
            slack_attachments+="$(_make_slack_failure_plain_text_block \
                "Could not parse junit in main test step. Check build logs for more information.")"
        fi
    else
        slack_attachments+="$(cat "${JOB_SLACK_FAILURE_ATTACHMENTS}")"
    fi
    if [[ ! -f "${END_SLACK_FAILURE_ATTACHMENTS}" ]]; then
        slack_attachments+="$(_make_slack_failure_plain_text_block \
            "Could not parse junit in final test step. Check build logs for more information.")"
    else
        slack_attachments+="$(cat "${END_SLACK_FAILURE_ATTACHMENTS}")"
    fi

    slack_attachments="$(echo "${slack_attachments}" | jq '.[]' | jq -s '.')"

    if [[ "$(echo "${slack_attachments}" | jq 'length')" == "0" ]]; then
        msg="No junit records were found for this failure. Check build logs \
and artifacts for more information. Consider adding an \
issue to improve CI to detect this failure pattern. (Add a CI_Fail_Better label)."
        slack_attachments="$(_make_slack_failure_plain_text_block "${msg}")"

        # Mention the commit author when the job failed with no JUNIT records
        mention_author="true"
    fi
}

_make_slack_failure_block() {
    # shellcheck disable=SC2016
    local body='
[
  {
    "color": "#bb2124",
    "blocks": [
      {
        "type": "section",
        "text": {
          "type": "\($section_type)",
          "text": "\($content)"
        }
      }
    ]
  }
]
'
    jq --null-input \
       --arg section_type "$1" \
       --arg content "$2" \
       "$body"
}

_make_slack_failure_plain_text_block() {
    _make_slack_failure_block "plain_text" "$1"
}

_make_slack_failure_markdown_block() {
    _make_slack_failure_block "mrkdwn" "$1"
}

_send_slack_error() {
    echo "ERROR: $1"
    curl -XPOST -d @- -H 'Content-Type: application/json' "${webhook_url}" << __EOM__
{ "text": "*An error occurred dealing with a job failure:*\n\t- Job: ${prow_job_link}.\n\t- $1." }
__EOM__
}

_slack_check_env() {
    (
        set +u
        if [[ -z "$(eval echo "\$$1")" ]]; then
            _send_slack_error "An expected environment variable is unset/empty: $1"
            return 1
        fi
    )
}

slack_workflow_failure() {
    # shellcheck disable=SC2153
    local github_context="${GITHUB_CONTEXT}"
    local webhook_url="${TEST_FAILURES_NOTIFY_WEBHOOK}"

    if is_in_PR_context; then
        if pr_has_label "ci-test-github-action-slack-messages"; then
            # Send to #acs-slack-ci-integration-testing when testing.
            webhook_url="${SLACK_CI_INTEGRATION_TESTING_WEBHOOK}"
        else
            info "Skipping slack message for PRs"
            return 0
        fi
    fi

    local workflow_name commit_msg commit_url repo author_name author_login repo_url run_id
    workflow_name=$(jq -r <<<"${github_context}" '.workflow')
    event_name=$(jq -r <<<"${github_context}" '.event_name')
    if [[ "${event_name}" == "push" ]]; then
        commit_msg=$(jq -r <<<"${github_context}" '.event.head_commit.message')
        commit_msg="${commit_msg%%$'\n'*}" # use first line of commit msg
        commit_url=$(jq -r <<<"${github_context}" '.event.head_commit.url')
        author_name=$(jq -r <<<"${github_context}" '.event.head_commit.author.name')
        author_login=$(jq -r <<<"${github_context}" '.event.head_commit.author.username')
        repo_url=$(jq -r <<<"${github_context}" '.event.repository.url')
    else
        commit_msg="This is a test slack message"
        commit_url=$(jq -r <<<"${github_context}" '.event.pull_request.diff_url')
        author_name=$(jq -r <<<"${github_context}" '.actor')
        author_login=$(jq -r <<<"${github_context}" '.actor')
        repo_url=$(jq -r <<<"${github_context}" '.event.pull_request.base.repo.html_url')
    fi
    repo=$(jq -r <<<"${github_context}" '.repository')
    run_id=$(jq -r <<<"${github_context}" '.run_id')

    # If global "mention_author" is set use that value.
    local mention_author="${mention_author:-true}"
    local slack_mention=""
    _make_slack_mention

    local attachments=""
    local job_name job_url
    IFS=$'\n'
    for job in $(gh run view --jq '.jobs[] | select(.conclusion == "failure")' --json 'jobs' -R "${repo}" "${run_id}" | jq -sc '.[]')
    do
        job_name=$(jq -r <<<"${job}" '.name')
        job_url=$(jq -r <<<"${job}" '.url')
        attachments+="$(_make_slack_failure_markdown_block "Job: <${job_url}|${job_name}>")"
    done
    attachments="$(echo "${attachments}" | jq '.[]' | jq -s '.')"

    # shellcheck disable=SC2016
    local body='
{
    "text": "\($workflow_name) failed.
Commit: \($commit_msg).
Author: \($author_name)\($slack_mention).",
    "blocks": [
        {
            "type": "header",
            "text": {
                "type": "plain_text",
                "text": "\($workflow_name) failed."
            }
        },
        {
            "type": "section",
            "text": {
                "type": "mrkdwn",
                "text": "
*Commit:* <\($commit_url)|\($commit_msg)>.
*Repo:* \($repo).
*Author:* \($author_name)\($slack_mention).
*Workflow:* \($repo_url)/actions/runs/\($run_id)"
            }
        },
        {
            "type": "divider"
        }
    ],
    "attachments": $attachments
}
'

    local payload
    payload="$(jq --null-input \
        --arg workflow_name "${workflow_name}" \
        --arg commit_url "$commit_url" \
        --arg commit_msg "$commit_msg" \
        --arg repo "$repo" \
        --arg author_name "$author_name" \
        --arg slack_mention "$slack_mention" \
        --arg repo_url "$repo_url" \
        --arg run_id "$run_id" \
        --argjson attachments "$attachments" \
       "$body")"

    echo -e "About to post:\n$payload"

    echo "$payload" | curl --location --silent --show-error --fail \
         --data @- --header 'Content-Type: application/json' \
         "${webhook_url}"
}

# junit_wrap() - runs a command and creates a JUNIT record if the command
# succeeds or fails. Some output of the command is included in the failure
# JUNIT.
#
# WARNING: If this is used to wrap a bash function and not a separate binary
# or script file there are two side effects that may not be expected:
#
# 1. errexit is not propagated to the function context and the function will
#    continue on error. This is contrary to the typical approach from `set -e`
#    used throughout this repo.
# 2. exports are not propagated back to the calling context because the command
#    runs in a subshell.

junit_wrap() {
    if [[ "$#" -lt 4 ]]; then
        die "missing args. usage: junit_wrap <class> <description> <failure_message> <command> [ args ]"
    fi

    local class="$1"; shift
    local description="$1"; shift
    local failure_message="$1"; shift
    local command_output_file
    command_output_file="$(mktemp)"

    if "$@" 2>&1 | tee "${command_output_file}"; then
        save_junit_success "${class}" "${description}"
        rm -f "${command_output_file}"
    else
        local ret_code="$?"
        local failure_body=""
        if [[ -n "$failure_message" ]]; then
            failure_body="${failure_message}
"
        fi
        failure_body="${failure_body}Command output: $(tail --bytes=512 "${command_output_file}")"

        save_junit_failure "${class}" "${description}" "${failure_body}"
        rm -f "${command_output_file}"

        return ${ret_code}
    fi
}

junit_contains_failure() {
    local dir="$1"
    if [[ ! -d $dir ]]; then
        return 1
    fi
    # There should be few files in such dir, and they should have well-behaved names,
    # and "return" does not mix with piping to "while read", so we use a "for" over find.
    # shellcheck disable=SC2044
    for f in $(find "$dir" -type f -iname '*.xml' ! -name 'junit-node-monitor.xml'); do
        # Match both <failure> and <failure ...> formats
        if grep -q '<failure[ >]' "$f"; then
            return 0
        fi
    done
    return 1
}

get_junit_misc_dir() {
    echo "${ARTIFACT_DIR}/junit-misc"
}

_JUNIT_RESULT_SUCCESS="SUCCESS"
_JUNIT_RESULT_FAILURE="FAILURE"
_JUNIT_RESULT_SKIPPED="SKIPPED"

save_junit_success() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: save_junit_success <class> <description>"
    fi

    _save_junit_record "${_JUNIT_RESULT_SUCCESS}" "$@"
}

save_junit_failure() {
    if [[ "$#" -ne 3 ]]; then
        die "missing args. usage: save_junit_failure <class> <description> <details>"
    fi

    _save_junit_record "${_JUNIT_RESULT_FAILURE}" "$@"
}

save_junit_skipped() {
    if [[ "$#" -ne 2 ]]; then
        die "missing args. usage: save_junit_skipped <class> <description>"
    fi

    _save_junit_record "${_JUNIT_RESULT_SKIPPED}" "$@"
}

remove_junit_record() {
    local class="$1"
    local junit_dir
    junit_dir="$(get_junit_misc_dir)"
    local junit_file="${junit_dir}/junit-${class}.xml"
    rm -f "${junit_file}"
}

_save_junit_record() {
    local disposition="$1"
    local class="$2"
    local description="$3"
    local details="${4:-}"

    if [[ -z "${ARTIFACT_DIR:-}" ]]; then
        info "Warning: save_junit_success() requires the \$ARTIFACT_DIR variable to be set"
        return
    fi

    local junit_dir
    junit_dir="$(get_junit_misc_dir)"
    mkdir -p "${junit_dir}/db"

    # base64 encode failure details to condense multilines
    if [[ $details != "SUCCESS" ]]; then
        details="$(base64 -w0 <<< "$details")"
    fi

    # record this instance
    local record_length=3
    local record="${junit_dir}/db/${class}.txt"
    {
        echo "${description}"
        echo "${disposition}"
        echo "${details}"
     } >> "${record}"

    local tests
    tests=$(( "$(wc -l < "${record}")" / "${record_length}" ))

    local failures=0
    local skipped=0
    local lines
    readarray -t lines < "${record}"
    while (( ${#lines[@]} ))
    do
        local result="${lines[1]}"
        if [[ "${result}" == "${_JUNIT_RESULT_FAILURE}" ]]; then
            failures=$(( failures+1 ))
        fi
        if [[ "${result}" == "${_JUNIT_RESULT_SKIPPED}" ]]; then
            skipped=$(( skipped+1 ))
        fi
        lines=( "${lines[@]:${record_length}}" )
    done

    local junit_file="${junit_dir}/junit-${class}.xml"

    cat << _EO_SUITE_HEADER_ > "${junit_file}"
<testsuite name="${class}" tests="${tests}" skipped="${skipped}" failures="${failures}" errors="0">
_EO_SUITE_HEADER_

    readarray -t lines < "${record}"
    while (( ${#lines[@]} ))
    do
        local description="${lines[0]}"
        local result="${lines[1]}"
        local details="${lines[2]}"

        # XML escape description.
        # \& is required: bash 5.2+ treats & in ${var//pat/repl} as the
        # matched text (like sed), so without \& the & is replaced by the
        # match itself. \& works on all bash versions (4.4–5.3 verified).
        # CI container had bash 5.1 (UBI9); ubuntu-latest has bash 5.2+.
        description="${description//&/\&amp;}"
        description="${description//\"/\&quot;}"
        description="${description//\'/\&#39;}"
        description="${description//</\&lt;}"
        description="${description//>/\&gt;}"

        cat << _EO_CASE_HEADER_ >> "${junit_file}"
        <testcase name="${description}" classname="${class}">
_EO_CASE_HEADER_

        if [[ "$result" == "${_JUNIT_RESULT_FAILURE}" ]]; then
            details="$(base64 --decode <<< "$details")"
        cat << _EO_FAILURE_ >> "${junit_file}"
            <failure><![CDATA[${details}]]></failure>
_EO_FAILURE_
        fi
        if [[ "$result" == "${_JUNIT_RESULT_SKIPPED}" ]]; then
        cat << _EO_SKIPPED_ >> "${junit_file}"
            <skipped/>
_EO_SKIPPED_
        fi

        echo "        </testcase>" >> "${junit_file}"

        lines=( "${lines[@]:3}" )
    done

    echo "</testsuite>" >> "${junit_file}"
}

# capture_job_failure_as_junit() - generates a JUnit failure record when a job
# fails without producing JUnit test failures. This captures infrastructure
# failures (e.g., docker login, setup steps) that occur before tests run.
#
# Usage: capture_job_failure_as_junit <directory> <job_name> <job_status> <steps_json> <workflow_run_url>
#
# Arguments:
#   directory        - Directory where JUnit XML files are stored
#   job_name         - Name of the current GitHub Actions job
#   job_status       - Status of the job (success, failure, cancelled)
#   steps_json       - JSON output from toJSON(steps) context
#   workflow_run_url - URL to the workflow run for debugging
#
# Returns:
#   0 if no action was needed or if failure record was created successfully
#   1 if there was an error
capture_job_failure_as_junit() {
    if [[ "$#" -ne 5 ]]; then
        die "missing args. usage: capture_job_failure_as_junit <directory> <job_name> <job_status> <steps_json> <workflow_run_url>"
    fi

    local directory="$1"
    local job_name="$2"
    local job_status="$3"
    local steps_json="$4"
    local workflow_run_url="$5"

    # Only process failures
    if [[ "$job_status" != "failure" ]]; then
        info "Job status: ${job_status} - no failure record needed"
        return 0
    fi

    # Check if JUnit test failures already exist
    if junit_contains_failure "$directory"; then
        info "JUnit test failures already exist - skipping failure record"
        return 0
    fi

    info "Job failed but no JUnit test failures found - looking for failed step"

    # Try to find a specific failed step from steps context (only includes steps with id)
    local failed_step
    failed_step=$(echo "$steps_json" | jq -r 'to_entries[] | select(.value.outcome == "failure") | .key' | head -1)

    if [[ -n "$failed_step" ]]; then
        # Found a specific failed step - use its details
        local step_outcome step_conclusion
        step_outcome=$(echo "$steps_json" | jq -r ".[\"$failed_step\"].outcome")
        step_conclusion=$(echo "$steps_json" | jq -r ".[\"$failed_step\"].conclusion")

        local failure_details
        failure_details=$(cat <<EOF
Step failed during workflow execution.
Outcome: ${step_outcome}
Conclusion: ${step_conclusion}

Check workflow logs for details: ${workflow_run_url}
EOF
        )

        save_junit_failure "$job_name" "$failed_step" "$failure_details"
        info "Created JUnit failure record for step: $failed_step"
        return 0
    fi

    # Fallback for steps without id (e.g., docker login, built-in setup steps)
    local generic_failure
    generic_failure=$(cat <<EOF
Job failed without producing JUnit test failures. This typically indicates an infrastructure failure in a step without an id (e.g., docker login, setup step, artifact download).
Check workflow logs: ${workflow_run_url}
EOF
    )

    save_junit_failure "$job_name" "error" "$generic_failure"
    info "Created generic JUnit failure record for job: $job_name"
    return 0
}

add_build_comment_to_pr() {
    info "Adding a comment with the build tag to the PR"

    local pr_details
    local exitstatus=0
    pr_details="$(get_pr_details)" || exitstatus="$?"
    if [[ "$exitstatus" != "0" ]]; then
        echo "DEBUG: Unable to get the PR details from GitHub: $exitstatus"
        echo "DEBUG: PR details: ${pr_details}"
        info "Will continue without commenting on the PR"
        return
    fi

    # hub-comment is tied to Circle CI env
    local url
    url=$(jq -r '.html_url' <<<"$pr_details")
    export CIRCLE_PULL_REQUEST="$url"

    local sha
    sha=$(jq -r '.head.sha' <<<"$pr_details")
    sha=${sha:0:7}
    export _SHA="$sha"

    local tag
    tag=$(make tag)
    export _TAG="$tag"

    local tmpfile
    tmpfile=$(mktemp)
    cat > "$tmpfile" <<- EOT
Images are ready for the commit at {{.Env._SHA}}.

To use with deploy scripts, first \`export MAIN_IMAGE_TAG={{.Env._TAG}}\`.
EOT

    hub-comment -type build -template-file "$tmpfile"
}

is_system_test_without_images() {
    case "${JOB_NAME:-missing}" in
        *-e2e-tests|*-upgrade-tests|*-version-compatibility-tests)
            [[ ! -f "${STATE_IMAGES_AVAILABLE}" ]]
            ;;
        *)
            false
            ;;
    esac
}

handle_gha_tagged_build() {
    if [[ -z "${GITHUB_REF:-}" ]]; then
        echo "No GITHUB_REF in env"
        exit 0
    fi
    echo "GITHUB_REF: ${GITHUB_REF}"
    if [[ "${GITHUB_REF:-}" =~ ^refs/tags/ ]]; then
        tag="${GITHUB_REF#refs/tags/*}"
        echo "This is a tagged build: $tag"
        echo "BUILD_TAG=$tag" >> "$GITHUB_ENV"
    else
        echo "This is not a tagged build"
    fi
}

slack_prow_notice() {
    info "Slack a notice that prow tests have started"

    if [[ "$#" -lt 1 ]]; then
        die "missing arg. usage: slack_prow_notice <tag>"
    fi

    local tag="$1"

    [[ "$tag" =~ $RELEASE_RC_TAG_BASH_REGEX ]] || is_nightly_run || {
        info "Skipping step as this is not a release, RC or nightly build"
        return 0
    }

    local build_url
    local webhook_url
    if [[ "$tag" =~ $RELEASE_RC_TAG_BASH_REGEX ]]; then
        local release
        release="$(get_release_stream "$tag")"
        build_url="https://prow.ci.openshift.org/?repo=stackrox%2Fstackrox&job=*release-$release*"
        if is_release_test_stream "$tag"; then
            # send to #acs-slack-integration-testing when testing the release process
            webhook_url="${SLACK_MAIN_WEBHOOK}"
        else
            # send to #acs-release-notifications
            webhook_url="${RELEASE_WORKFLOW_NOTIFY_WEBHOOK}"
        fi
    else
        die "unexpected"
    fi

    local github_url="https://github.com/stackrox/stackrox/releases/tag/$tag"

    jq -n \
    --arg build_url "$build_url" \
    --arg tag "$tag" \
    --arg github_url "$github_url" \
    '{"text": ":prow: Prow CI for tag <\($github_url)|\($tag)> started! Check the status of the tests under the following URL: \($build_url)"}' \
| curl -XPOST -d @- -H 'Content-Type: application/json' "$webhook_url"
}

gather_debug_for_cluster_under_test() {
    highlight_cluster_versions
    record_cluster_info
}

highlight_cluster_versions() {
    if [[ -z "${ARTIFACT_DIR:-}" ]]; then
        info "No place for artifacts, skipping cluster version dump"
        return
    fi

    artifact_file="$ARTIFACT_DIR/cluster-version.html"

    cat > "$artifact_file" <<- HEAD
<html>
    <head>
        <title>Cluster Versions</title>
        <style>
          body { color: #e8e8e8; background-color: #424242; font-family: "Roboto", "Helvetica", "Arial", sans-serif }
          a { color: #ff8caa }
          a:visited { color: #ff8caa }
        </style>
    </head>
    <body>
HEAD

    local nodes
    nodes="$(kubectl get nodes -o wide 2>&1 || true)"
    local kubectl_version
    kubectl_version="$(kubectl version -o json 2>&1 || true)"
    local oc_version
    oc_version="$(oc version -o json 2>&1 || true)"

    cat >> "$artifact_file" << DETAILS
      <h3>Nodes:</h3>
      kubectl get nodes -o wide
      <pre>$nodes</pre>
      <h3>Versions:</h3>
      kubectl version -o json
      <pre>$kubectl_version</pre>
      oc version -o json
      <pre>$oc_version</pre>
DETAILS

    cat >> "$artifact_file" <<- FOOT
    <br />
    <br />
  </body>
</html>
FOOT
}

record_cluster_info() {
    _record_cluster_info || {
        # Failure to gather metrics is not a test failure
        info "WARNING: Recording cluster info failed"
    }
}

_record_cluster_info() {
    info "Record some cluster info"

    # Assumes (a) there is a single cluster under test (cut_*) and (b) all nodes
    # in the cluster are homogeneous.

    # Product version. Currently used for OpenShift version.
    if command -v oc &>/dev/null; then
        local oc_version
        oc_version="$(oc version -o json 2>/dev/null || true)"
        local openshiftVersion
        openshiftVersion=$(jq -r <<<"$oc_version" '.openshiftVersion // empty')
        set_ci_shared_export "cut_product_version" "$openshiftVersion"
    fi

    # K8s version.
    local kubectl_version
    kubectl_version="$(kubectl version -o json 2>/dev/null || true)"
    local serverGitVersion
    serverGitVersion=$(jq -r <<<"$kubectl_version" '.serverVersion.gitVersion // empty')
    set_ci_shared_export "cut_k8s_version" "$serverGitVersion"

    # Node info: OS, Kernel & Container Runtime.
    local nodes
    nodes="$(kubectl get nodes -o json 2>&1 || true)"
    local osImage
    osImage=$(jq -r <<<"$nodes" '.items[0].status.nodeInfo.osImage')
    set_ci_shared_export "cut_os_image" "$osImage"

    local kernelVersion
    kernelVersion=$(jq -r <<<"$nodes" '.items[0].status.nodeInfo.kernelVersion')
    set_ci_shared_export "cut_kernel_version" "$kernelVersion"

    local containerRuntimeVersion
    containerRuntimeVersion=$(jq -r <<<"$nodes" '.items[0].status.nodeInfo.containerRuntimeVersion')
    set_ci_shared_export "cut_container_runtime_version" "$containerRuntimeVersion"
}

# list_vm_scan_namespaces prints VM-scanning e2e namespace names, one per line.
# Returns 1 when kubectl cannot list namespaces, distinct from zero matches.
list_vm_scan_namespaces() {
    local prefix="${VM_SCAN_NAMESPACE_PREFIX:-vm-scan-e2e}"
    local out err
    out="$(mktemp)"
    err="$(mktemp)"
    if ! kubectl --request-timeout=30s get ns \
        -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' \
        > "$out" 2>"$err"; then
        info "kubectl get ns failed: $(<"$err")" >&2
        rm -f "$out" "$err"
        return 1
    fi
    rm -f "$err"
    grep -E "^${prefix}(-|$)" "$out" || true
    rm -f "$out"
    return 0
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    if [[ "$#" -lt 1 ]]; then
        die "When invoked at the command line a method is required."
    fi
    fn="$1"
    shift
    "$fn" "$@"
fi

# OLM version detection for operator e2e tests

get_ocp_version() {
  # Returns OCP version as X.Y.Z to stdout
  # Returns 1 on error (not an OpenShift cluster or version cannot be retrieved)
  local version
  if ! version=$("${SCRIPTS_ROOT}/operator/hack/retry-kubectl.sh" < /dev/null get clusterversion -o jsonpath='{.items[0].status.desired.version}' 2>/dev/null); then
    echo "Failed to get OpenShift version - cluster may not be OpenShift or clusterversion resource is unavailable" >&2
    return 1
  fi
  if [[ -z "$version" ]]; then
    echo "OpenShift version is empty - clusterversion resource may be misconfigured" >&2
    return 1
  fi
  echo "$version"
}

get_olm_version() {
  # Returns "v1" to stdout if OLMv1 should be used (OCP >= 4.20.1), "v0" otherwise
  # Returns 1 on error (OCP version cannot be determined)
  local ocp_version
  if ! ocp_version="$(get_ocp_version)"; then
    return 1
  fi

  if [[ ! "$ocp_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+ ]]; then
    echo "Could not parse OCP version '$ocp_version' - expected format X.Y.Z" >&2
    return 1
  fi

  local -r min_version="4.20.1"
  # sort -CV succeeds iff the two lines are already in version order, i.e. ocp_version >= min_version.
  if printf '%s\n%s\n' "$min_version" "$ocp_version" | sort -CV; then
    info "OCP version $ocp_version >= $min_version, using OLMv1" >&2
    echo "v1"  # Function return value (captured by caller)
  else
    info "OCP version $ocp_version < $min_version, using OLMv0" >&2
    echo "v0"  # Function return value (captured by caller)
  fi
}
