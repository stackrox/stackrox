#!/usr/bin/env bash

# A collection of GKE related reusable bash functions for CI

SCRIPTS_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)"
# shellcheck source=../../scripts/ci/lib.sh
source "$SCRIPTS_ROOT/scripts/ci/lib.sh"
# shellcheck source=../../scripts/ci/gcp.sh
source "$SCRIPTS_ROOT/scripts/ci/gcp.sh"

set -euo pipefail

provision_gke_cluster() {
    info "Provisioning a GKE cluster"

    setup_gcp
    assign_env_variables "$@"
    create_cluster
}

assign_env_variables() {
    info "Assigning environment variables for later steps"

    if [[ "$#" -ne 1 ]]; then
        die "missing args. usage: assign_env_variables <cluster-id>"
    fi

    local cluster_id="$1"

    ensure_CI

    local build_num
    if is_OPENSHIFT_CI; then
        require_environment "BUILD_ID"
        build_num="${BUILD_ID}"
    elif is_GITHUB_ACTIONS; then
        require_environment "GITHUB_RUN_ID"
        build_num="${GITHUB_RUN_ID}"
    else
        die "Support is missing for this CI environment"
    fi

    local cluster_name="rox-ci-${cluster_id}-${build_num}"
    cluster_name="${cluster_name:0:40}" # (for GKE name limit)
    ci_export CLUSTER_NAME "$cluster_name"
    echo "Assigned cluster name is $cluster_name"

    choose_release_channel
    choose_cluster_version
}

choose_release_channel() {
    if ! is_in_PR_context; then
        GKE_RELEASE_CHANNEL="${GKE_RELEASE_CHANNEL:-stable}"
    elif pr_has_label ci-gke-use-rapid-channel; then
        GKE_RELEASE_CHANNEL="rapid"
    elif pr_has_label ci-gke-use-regular-channel; then
        GKE_RELEASE_CHANNEL="regular"
    elif pr_has_label ci-gke-use-stable-channel; then
        GKE_RELEASE_CHANNEL="stable"
    elif pr_has_pragma gke_release_channel; then
        GKE_RELEASE_CHANNEL="$(pr_get_pragma gke_release_channel)"
    fi
}

choose_cluster_version() {
    if is_in_PR_context && pr_has_pragma gke_cluster_version; then
        GKE_CLUSTER_VERSION="$(pr_get_pragma gke_cluster_version)"
    fi
    if [[ "${GKE_CLUSTER_VERSION:-}" == "latest" ]]; then
        GKE_CLUSTER_VERSION="$(gcloud container get-server-config --format json | jq -r ".validMasterVersions[0]")"
    elif [[ "${GKE_CLUSTER_VERSION:-}" == "oldest" ]]; then
        GKE_CLUSTER_VERSION="$(gcloud container get-server-config --format json | jq -r ".validMasterVersions[-1]")"
    fi
    if [[ "${GKE_CLUSTER_VERSION:-}" == "null" ]]; then
        echo "WARNING: Unable to extract version from gcloud config."
        echo "Valid versions are:"
        gcloud container get-server-config --format json | jq .validMasterVersions
        unset GKE_CLUSTER_VERSION
    fi
}

create_cluster() {
    info "Creating a GKE cluster"
    # Store requested timestamp to create log query link with time range.
    date -u +"%Y-%m-%dT%H:%M:%SZ" > /tmp/GKE_CLUSTER_REQUESTED_TIMESTAMP

    ensure_CI

    require_environment "CLUSTER_NAME"

    local tags="stackrox-ci"
    local labels="stackrox-ci=true"
    if is_OPENSHIFT_CI; then
        require_environment "JOB_NAME"
        require_environment "BUILD_ID"
        build_num="${BUILD_ID}"
        job_name="${JOB_NAME}"
    elif is_GITHUB_ACTIONS; then
        require_environment "GITHUB_JOB"
        require_environment "GITHUB_RUN_ID"
        build_num="${GITHUB_RUN_ID}"
        job_name="${GITHUB_JOB}"
    else
        die "Support is missing for this CI environment"
    fi

    # Refresher on bash shell parameter expansion:
    # https://www.gnu.org/software/bash/manual/bash.html#Shell-Parameter-Expansion
    # ${VAR//./-} : Replaces all "." with a "-"
    # ${VAR/%-/}  : Deletes the last "-"
    # ${VAR,,}    : Converts all alphabetic to their lowercase form
    tags="${tags},stackrox-ci-${job_name:0:50}"
    tags="${tags//./-}"
    tags="${tags/%-/}"
    labels="${labels},stackrox-ci-job=${job_name:0:63}"
    labels="${labels//./-}"
    labels="${labels/%-/}"
    labels="${labels},stackrox-ci-build-id=${build_num:0:63}"
    labels="${labels//./-}"
    labels="${labels/%-/}"

    if is_in_PR_context; then
        labels="${labels},pr=$(get_PR_number)"
    fi

    # lowercase
    tags="${tags,,}"
    labels="${labels,,}"

    ### Network Sizing ###
    # The overall subnetwork ("--create-subnetwork") is used for nodes.
    # The "cluster" secondary range is for pods ("--cluster-ipv4-cidr").
    # The "services" secondary range is for ClusterIP services ("--services-ipv4-cidr").
    # See https://cloud.google.com/kubernetes-engine/docs/how-to/alias-ips#cluster_sizing.

    REGION=us-east4
    NUM_NODES="${NUM_NODES:-3}"
    GCP_IMAGE_TYPE="${GCP_IMAGE_TYPE:-UBUNTU_CONTAINERD}"
    POD_SECURITY_POLICIES="${POD_SECURITY_POLICIES:-false}"
    GKE_RELEASE_CHANNEL="${GKE_RELEASE_CHANNEL:-stable}"
    MACHINE_TYPE="${MACHINE_TYPE:-e2-standard-4}"
    DISK_SIZE_GB=${DISK_SIZE_GB:-200}

    echo "Creating ${NUM_NODES} node cluster with image type \"${GCP_IMAGE_TYPE}\" and ${DISK_SIZE_GB}GB disks."

    if [[ -n "${GKE_CLUSTER_VERSION:-}" ]]; then
        ensure_supported_cluster_version
        echo "Using GKE cluster version: ${GKE_CLUSTER_VERSION} (which overrides release channel ${GKE_RELEASE_CHANNEL})"
        VERSION_ARGS=(--cluster-version "${GKE_CLUSTER_VERSION}" --no-enable-autoupgrade)
    else
        echo "Using GKE release channel: $GKE_RELEASE_CHANNEL"
        VERSION_ARGS=(--release-channel "${GKE_RELEASE_CHANNEL}")
    fi

    PSP_ARG=
    if [[ "${POD_SECURITY_POLICIES}" == "true" ]]; then
        PSP_ARG="--enable-pod-security-policy"
    fi
    SPOT_ARG=
    if [[ "${GKE_SPOT:-false}" == "true" ]]; then
        SPOT_ARG="--spot"
        echo "Using spot (preemptible) VMs for cost savings"
    fi
    zones=$(gcloud compute zones list --format="value(name,region.basename(),status)" | awk "/${REGION}\tUP\$/{print \$1}" | shuf)
    success=0
    for zone in $zones; do
        echo "Trying zone $zone"
        ci_export ZONE "$zone"
        gcloud config set compute/zone "${zone}"
        status=0
        # shellcheck disable=SC2153
        timeout 830 gcloud beta container clusters create \
            --machine-type "${MACHINE_TYPE}" \
            --num-nodes "${NUM_NODES}" \
            --disk-type=pd-ssd \
            --disk-size="${DISK_SIZE_GB}GB" \
            --create-subnetwork range=/28 \
            --cluster-ipv4-cidr=/20 \
            --services-ipv4-cidr=/24 \
            --enable-ip-alias \
            --enable-network-policy \
            --no-enable-autorepair \
            "${VERSION_ARGS[@]}" \
            --image-type "${GCP_IMAGE_TYPE}" \
            --tags="${tags}" \
            --labels="${labels}" \
            ${PSP_ARG} \
            ${SPOT_ARG} \
            "${CLUSTER_NAME}" || status="$?"
        if [[ "${status}" == 0 ]]; then
            success=1
            break
        elif [[ "${status}" == 124 ]]; then
            info "gcloud command timed out. Checking to see if cluster is still creating"
            if ! gcloud container clusters describe "${CLUSTER_NAME}" --zone "${zone}" >/dev/null; then
                info "Create cluster did not create the cluster in Google. Trying a different zone..."
            else
                for i in {1..60}; do
                    if [[ "$(gcloud container clusters describe "${CLUSTER_NAME}" --zone "${zone}" --format json | jq -r .status)" == "RUNNING" ]]; then
                        success=1
                        break
                    fi
                    sleep 20
                    info "Waiting for cluster ${CLUSTER_NAME} in ${zone} to move to running state (wait $i of 60)"
                done
            fi

            if [[ "${success}" == 1 ]]; then
                info "Successfully launched cluster ${CLUSTER_NAME}"
                local kubeconfig="${KUBECONFIG:-${HOME}/.kube/config}"
                ls -l "${kubeconfig}" || true
                gcloud container clusters get-credentials "$CLUSTER_NAME"
                ls -l "${kubeconfig}" || true
                break
            fi
            info "Timed out"
        fi

        info "Cluster creation failed with status ${status}; cleaning up ${CLUSTER_NAME} in ${zone}"
        delete_ci_cluster_in_location "${zone}" ||
            info "Could not clean up ${CLUSTER_NAME} in ${zone}; final teardown will retry"
    done

    if [[ "${success}" == "0" ]]; then
        info "Cluster creation failed"
        return 1
    fi

    add_a_maintenance_exclusion
}

ci_build_id() {
    if [[ -n "${BUILD_ID:-}" ]]; then
        echo "${BUILD_ID}"
    elif [[ -n "${GITHUB_RUN_ID:-}" ]]; then
        echo "${GITHUB_RUN_ID}"
    else
        info "Cannot identify the CI build that owns ${CLUSTER_NAME}" >&2
        return 1
    fi
}

list_ci_cluster_locations() {
    local build_id
    build_id="$(ci_build_id)" || return 1

    gcloud container clusters list \
        --filter="name=${CLUSTER_NAME}" \
        --format=json |
        jq -r --arg name "${CLUSTER_NAME}" --arg build_id "${build_id}" '
            .[] |
            select(.name == $name) |
            select(.resourceLabels["stackrox-ci"] == "true") |
            select(.resourceLabels["stackrox-ci-build-id"] == $build_id) |
            .location
        '
}

ci_cluster_exists_in_location() {
    local location="$1"
    local locations
    locations="$(list_ci_cluster_locations)" || return 2
    grep -Fxq "${location}" <<< "${locations}"
}

delete_ci_cluster_in_location() {
    local location="$1"
    local async="${2:-false}"

    local exists_status=0
    ci_cluster_exists_in_location "${location}" || exists_status="$?"
    case "${exists_status}" in
        0)
            ;;
        1)
            info "No cluster owned by this build found for ${CLUSTER_NAME} in ${location}"
            return 0
            ;;
        *)
            info "Could not list clusters while looking for ${CLUSTER_NAME} in ${location}"
            return 1
            ;;
    esac

    local args=(container clusters delete "${CLUSTER_NAME}" --location "${location}")
    if [[ "${async}" == "true" ]]; then
        args+=(--async)
    fi

    info "Deleting cluster ${CLUSTER_NAME} in ${location}"
    gcloud "${args[@]}"
}

wait_for_ci_cluster_to_leave_active_state() {
    local location="$1"

    local i
    for i in {1..10}; do
        local status
        if ! status="$(gcloud container clusters describe "${CLUSTER_NAME}" \
            --location "${location}" --format 'get(status)')"
        then
            info "Could not get the status of ${CLUSTER_NAME} in ${location}; attempting deletion"
            return 0
        fi
        if [[ ! "${status}" =~ PROVISIONING|RECONCILING ]]; then
            return 0
        fi
        info "Before deleting, waiting for cluster ${CLUSTER_NAME} in ${location} to leave ${status} state (wait $i of 10)"
        sleep 60
    done
}

add_a_maintenance_exclusion() {
    from_now="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
    plus_five_epoch=$(($(date -u '+%s') + 5*3600))
    plus_five="$(date -u --date=@${plus_five_epoch} +"%Y-%m-%dT%H:%M:%SZ")"

    gcloud container clusters update "${CLUSTER_NAME}" \
        --add-maintenance-exclusion-name leave-these-clusters-alone \
        --add-maintenance-exclusion-start "${from_now}" \
        --add-maintenance-exclusion-end "${plus_five}" \
        --add-maintenance-exclusion-scope no_upgrades
}

wait_for_cluster() {
    info "Waiting for a GKE cluster to stabilize"

    while [[ $(kubectl -n kube-system get pod | tail -n +2 | wc -l) -lt 2 ]]; do
        echo "Still waiting for kubernetes to create initial kube-system pods"
        sleep 1
    done

    local grace_period=30
    while true; do
        kubectl -n kube-system get pod
        local numstarting
        numstarting=$(kubectl -n kube-system get pod -o json | jq '[(.items[].status.containerStatuses // [])[].ready | select(. | not)] | length')
        if ((numstarting == 0)); then
            local last_start_ts
            last_start_ts="$(kubectl -n kube-system get pod -o json | jq '[(.items[].status.containerStatuses // [])[] | (.state.running.startedAt // (now | todate)) | fromdate] | max')"
            local curr_ts
            curr_ts="$(date '+%s')"
            local remaining_grace_period
            remaining_grace_period=$((last_start_ts + grace_period - curr_ts))
            if ((remaining_grace_period <= 0)); then
                break
            fi
            echo "Waiting for another $remaining_grace_period seconds for kube-system pods to stabilize"
            sleep "$remaining_grace_period"
        fi

        echo "Waiting for ${numstarting} kube-system containers to be initialized"
        sleep 10
    done
}

ensure_supported_cluster_version() {
    local match
    match=$(gcloud container get-server-config --format json | jq "[.validMasterVersions | .[] | select(.|test(\"^${GKE_CLUSTER_VERSION}\"))][0]")
    if [[ -z "${match}" || "${match}" == "null" ]]; then
        echo "ERROR: A supported version cannot be found that matches ${GKE_CLUSTER_VERSION}."
        echo "Valid master versions are:"
        gcloud container get-server-config --format json | jq .validMasterVersions
        exit 1
    fi
    GKE_CLUSTER_VERSION=$(sed -e 's/^"//' -e 's/"$//' <<<"${match}")
}

refresh_gke_token() {
    info "Starting a GKE token refresh loop"

    require_environment "ZONE"
    require_environment "CLUSTER_NAME"

    local real_kubeconfig="${KUBECONFIG:-${HOME}/.kube/config}"

    # refresh token every 15m
    local pid
    while true; do
        sleep 900 &
        pid="$!"
        kill_sleep() {
            # shellcheck disable=SC2317
            echo "refresh_gke_token() terminated, killing the background sleep ($pid)"
            # shellcheck disable=SC2317
            kill "$pid"
        }
        trap kill_sleep SIGINT SIGTERM
        wait "$pid"

        info "Refreshing the GKE auth token"
        gcloud config config-helper --force-auth-refresh >/dev/null
        echo >/tmp/kubeconfig-new
        chmod 0600 /tmp/kubeconfig-new
        # shellcheck disable=SC2153
        KUBECONFIG=/tmp/kubeconfig-new gcloud container clusters get-credentials --project acs-san-stackroxci --zone "$ZONE" "$CLUSTER_NAME"
        KUBECONFIG=/tmp/kubeconfig-new kubectl get ns >/dev/null
        mv /tmp/kubeconfig-new "$real_kubeconfig"
    done
}

teardown_gke_cluster() {
    local canceled="${1:-false}"

    info "Tearing down the GKE cluster: ${CLUSTER_NAME:-}, canceled: ${canceled}"

    setup_gcp

    require_environment "CLUSTER_NAME"
    require_executable "gcloud"

    if [[ "${canceled}" == "false" ]]; then
        local cleanup_status=0
        if [[ "${BYODB_TEST:-false}" == "true" ]]; then
            # BYODB cleanup used to be skipped because it could exceed the teardown timeout.
            # Keep cleanup bounded so cluster deletion still has time to run. See ROX-29816 and
            # https://github.com/stackrox/stackrox/pull/15824.
            local cleanup_timeout="${GKE_DEPLOYMENT_CLEANUP_TIMEOUT_SECONDS:-120}"
            timeout "${cleanup_timeout}" "$SCRIPTS_ROOT/scripts/ci/cleanup-deployment.sh" 2>&1 |
                sed -e 's/^/out: /' || cleanup_status="${PIPESTATUS[0]}"
        else
            # Preserve normal cleanup's existing unbounded behavior so PVC/PV
            # deletion can finish before cluster deletion.
            "$SCRIPTS_ROOT/scripts/ci/cleanup-deployment.sh" 2>&1 |
                sed -e 's/^/out: /' || cleanup_status="${PIPESTATUS[0]}"
        fi
        if [[ "${cleanup_status}" != 0 ]]; then
            info "Deployment cleanup failed with status ${cleanup_status}; continuing with cluster deletion"
        fi
    else
        # OpenShift CI allows only a few seconds for the SIGINT handler. Cleanup here can
        # prevent the asynchronous cluster deletion request from being submitted. See ROX-16325
        # and https://github.com/stackrox/stackrox/pull/5569.
        info "Skipping deployment cleanup for canceled job"
    fi

    local locations
    locations="$(list_ci_cluster_locations)"
    if [[ -z "${locations}" ]]; then
        info "No clusters owned by this build found for ${CLUSTER_NAME}"
    else
        local location
        local delete_status=0
        while read -r location; do
            if [[ "${canceled}" == "false" ]]; then
                wait_for_ci_cluster_to_leave_active_state "${location}"
            fi
            if ! delete_ci_cluster_in_location "${location}" true; then
                info "Could not delete ${CLUSTER_NAME} in ${location}"
                delete_status=1
            fi
        done <<< "${locations}"
        info "Clusters deleting asynchronously"
        if [[ "${delete_status}" != 0 ]]; then
            return "${delete_status}"
        fi
    fi

    create_log_explorer_links
}

create_log_explorer_links() {
    if [[ -z "${ARTIFACT_DIR:-}" ]]; then
        info "No place for artifacts, skipping generation of links to logs explorer"
        return
    fi

    artifact_file="$ARTIFACT_DIR/gke-logs.html"

    cat > "$artifact_file" <<- HEAD
<html>
    <head>
        <title>GKE Logs Explorer</title>
        <style>
          body { color: #e8e8e8; background-color: #424242; font-family: "Roboto", "Helvetica", "Arial", sans-serif }
          a { color: #ff8caa }
          a:visited { color: #ff8caa }
        </style>
    </head>
    <body>

    <p>These links require a 'right-click -> open in new tab'.
    The authUser is the number for your @redhat.com account.
    You can check this by clicking on the user avatar in the top right corner of Google Cloud Console page
    after following the link.</p>

    <ul style="padding-bottom: 28px; padding-left: 30px; font-family: Roboto,Helvetica,Arial,sans-serif;">
HEAD

    local start_ts
    start_ts="$(cat /tmp/GKE_CLUSTER_REQUESTED_TIMESTAMP)"
    local end_ts
    end_ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
    local project
    project="$(gcloud config get project --quiet)"

    for authUser in {0..2}; do
    cat << LINK |
      <li>
        <a target="_blank" href="https://console.cloud.google.com/logs/query
;query=
resource.type%3D%22k8s_container%22%0A
resource.labels.cluster_name%3D%22${CLUSTER_NAME}%22%0A
resource.labels.namespace_name%3D%22stackrox%22%0A
;timeRange=${start_ts}%2F${end_ts}
;cursorTimestamp=${start_ts}
?authuser=${authUser}
&amp;project=${project}
&amp;orgonly=true
&amp;supportedpurview=organizationId">authUser $authUser</a>
      </li>
LINK
tr -d '\n' >> "$artifact_file"
    done

    cat >> "$artifact_file" <<- FOOT
    </ul>
  </body>
</html>
FOOT
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    if [[ "$#" -lt 1 ]]; then
        die "When invoked at the command line a method is required."
    fi
    fn="$1"
    shift
    "$fn" "$@"
fi
