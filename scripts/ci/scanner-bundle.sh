#!/usr/bin/env bash

# Empty means keep the deployment's existing feed and settings.
scanner_ci_bundle_stream() (
    local compare="${SCANNER_CI_BUNDLE_COMPARE:-}" number head base details
    case "$compare" in
        production) echo production; return ;;
        preview | '') ;;
        *) echo "Unknown Scanner CI comparison: $compare" >&2; return 1 ;;
    esac
    if [[ "${SCANNER_V4_FULL_BUNDLE:-false}" == true || "${BUILD_TAG:-}" == *-nightly-* ||
          "${GITHUB_REF:-}" == refs/tags/*-nightly-* ]]; then
        [[ "$compare" != preview ]] || echo production
        return
    fi

    if [[ "${GITHUB_EVENT_NAME:-}" == pull_request && -r "${GITHUB_EVENT_PATH:-}" ]]; then
        number="$(jq -r '.number // empty' "$GITHUB_EVENT_PATH")" || return 1
        [[ "$number" =~ ^[1-9][0-9]*$ ]] || return 0
        details="$(jq -ce '.pull_request' "$GITHUB_EVENT_PATH")" || return 1
        head="$(jq -er '.head.sha' <<< "$details")" || return 1
        base="$(jq -er '.base.sha' <<< "$details")" || return 1
    elif [[ -n "${PULL_NUMBER:-}" || -n "${JOB_SPEC:-}${CLONEREFS_OPTIONS:-}" ]]; then
        number="${PULL_NUMBER:-}"
        head="${PULL_PULL_SHA:-}"
        base="${PULL_BASE_SHA:-}"
        if [[ -z "$number" && -n "${JOB_SPEC:-}" ]]; then
            number="$(jq -r '.refs.pulls[0].number // empty' <<< "$JOB_SPEC")"
            head="$(jq -r '.refs.pulls[0].sha // empty' <<< "$JOB_SPEC")"
            base="$(jq -r '.refs.base_sha // empty' <<< "$JOB_SPEC")"
        fi
        if [[ -z "$number" && -n "${CLONEREFS_OPTIONS:-}" ]]; then
            number="$(jq -r '.refs[0].pulls[0].number // empty' <<< "$CLONEREFS_OPTIONS")"
            head="$(jq -r '.refs[0].pulls[0].sha // empty' <<< "$CLONEREFS_OPTIONS")"
            base="$(jq -r '.refs[0].base_sha // empty' <<< "$CLONEREFS_OPTIONS")"
        fi
        [[ "$number" =~ ^[1-9][0-9]*$ ]] || return 0
        if ! declare -F get_pr_details >/dev/null; then
            # Roxie already sources this library. Avoid analyzing it twice in callers.
            # shellcheck source=/dev/null
            source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
        fi
        details="$(get_pr_details)" || return 1
    else
        [[ "$compare" != preview ]] || echo "Scanner preview requires PR metadata" >&2
        [[ "$compare" != preview ]]
        return
    fi

    [[ "$number" =~ ^[1-9][0-9]*$ ]] || return 0
    if [[ ! "$head" =~ ^[0-9a-f]{40}$ ]] || ! jq -e --arg head "$head" '
        .head.sha == $head and .base.repo.full_name == "stackrox/stackrox"
        and .head.repo.full_name == .base.repo.full_name and .state == "open"
        and (.user.login | type == "string" and length > 0 and . != "dependabot[bot]")
    ' <<< "$details" >/dev/null; then
        [[ "$compare" != preview ]] || echo "Scanner preview requires the current trusted head of the labeled PR" >&2
        [[ "$compare" != preview ]]
        return
    fi
    jq -e 'any(.labels[]?; .name == "ci-scanner-preview")' <<< "$details" >/dev/null || return 0
    if jq -e 'any(.labels[]?; .name == "ci-scanner-full-bundle")' <<< "$details" >/dev/null; then
        [[ "$compare" != preview ]] || echo production
        return
    fi
    if [[ "$compare" != preview ]]; then
        if jq -e 'any(.labels[]?; .name == "ci-scanner-ingestion")' <<< "$details" >/dev/null; then
            return 0
        fi
        local diff_status=0
        scanner_ci_ingestion_changed "$base" "$head" || diff_status=$?
        # An ingestion change or uninspectable diff keeps the production feed.
        [[ "$diff_status" == 1 ]] || return 0
    fi
    printf 'ci-preview-pr-%s-%s\n' "$number" "$head"
)

# Keep these paths aligned with ci-scanner-ingestion in .github/labeler.yml.
scanner_ci_ingestion_changed() {
    local base="$1" head="$2" status=0
    [[ "$base" =~ ^[0-9a-f]{40}$ && "$head" =~ ^[0-9a-f]{40}$ ]] || return 2
    git diff --quiet --no-renames "$base...$head" -- \
        ':(top)central/scannerdefinitions' \
        ':(top)sensor/common/scannerdefinitions' \
        ':(top)scanner/config' \
        ':(top)scanner/datastore' \
        ':(top)scanner/matcher' \
        ':(top,glob)scanner/updater/*.go' \
        ':(top)scanner/updater/jsonblob' \
        ':(top)roxctl/scanner/uploaddb' || status=$?
    case "$status" in
        0) return 1 ;;
        1) return 0 ;;
        *) return 2 ;;
    esac
}

# Verify the exact published bytes and provenance before installing a preview.
scanner_ci_prepare_stream() (
    set -o pipefail
    local stream="${1:?expected stream}"
    [[ "$stream" != production && -n "$stream" ]] || return 0
    local head="" number=""
    if [[ "$stream" != ci-minimal ]]; then
        [[ "$stream" =~ ^ci-preview-pr-([1-9][0-9]*)-([0-9a-f]{40})$ ]] || return 1
        number="${BASH_REMATCH[1]}"
        head="${BASH_REMATCH[2]}"
    fi
    local url="https://definitions.stackrox.io/v4/vulnerability-bundles/$stream/vulnerabilities.zip"
    local wait="${SCANNER_CI_BUNDLE_WAIT_SECONDS:-300}"
    [[ "$wait" =~ ^[1-9][0-9]{0,4}$ ]] || return 1
    local workdir status declared digest expires now remaining deadline=$((SECONDS + wait))
    workdir="$(mktemp -d)" || return 1
    trap 'rm -rf "$workdir"' EXIT
    echo "Waiting for published Scanner V4 bundle $stream" >&2
    while (( (remaining = deadline - SECONDS) > 0 )); do
        status="$(curl --silent --show-error --location --max-time "$remaining" \
            --header 'Cache-Control: no-cache' --dump-header "$workdir/headers" \
            --output "$workdir/bundle.zip" --write-out '%{http_code}' \
            "$url?ci-check=$(date +%s)")" || status=000
        if [[ "$status" == 200 ]]; then
            declared="$(_scanner_ci_header x-goog-meta-bundle-sha256 "$workdir/headers")"
            if [[ ! "$declared" =~ ^[0-9a-f]{64}$ ]]; then
                echo "Scanner V4 bundle $stream is missing a valid SHA-256" >&2
                return 1
            fi
            if [[ -n "$head" ]]; then
                if [[ "$(_scanner_ci_header x-goog-meta-pr-number "$workdir/headers")" != "$number" ||
                      "$(_scanner_ci_header x-goog-meta-pr-head-sha "$workdir/headers")" != "$head" ]]; then
                    echo "Scanner V4 bundle $stream has mismatched PR provenance" >&2
                    return 1
                fi
                expires="$(_scanner_ci_header x-goog-meta-expires-at "$workdir/headers")"
                if [[ ! "$expires" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
                    echo "Scanner V4 bundle $stream is missing a UTC expiry" >&2
                    return 1
                fi
                expires="$(date -u -d "$expires" +%s 2>/dev/null)" || return 1
                now="$(date +%s)"
                if (( expires <= now )); then
                    echo "Scanner V4 preview $stream expired. Push a new PR head to publish a fresh preview." >&2
                    return 1
                fi
                if (( expires > now + 3 * 86400 )); then
                    echo "Scanner V4 bundle $stream exceeds its three-day expiry" >&2
                    return 1
                fi
            fi
            digest="$(sha256sum "$workdir/bundle.zip")" || return 1
            digest="${digest%% *}"
            if [[ "$digest" != "$declared" ]]; then
                echo "Scanner V4 bundle $stream does not match its published SHA-256" >&2
                return 1
            fi
            printf '%s\n' "$digest"
            return
        fi
        case "$status" in
            000 | 404 | 429 | 5??) _scanner_ci_sleep_until "$deadline" 5 ;;
            *) echo "Scanner V4 bundle $stream returned HTTP $status" >&2; return 1 ;;
        esac
    done
    echo "Scanner V4 bundle $stream is unavailable. Verify that publication completed for this head and rerun the comparison." >&2
    return 1
)

scanner_ci_configure_roxie() {
    local config="$1" stream="$2"
    [[ -n "$stream" ]] || return 0
    if yq eval -o=json '.central.spec.customize.envVars // []' "$config" | jq -e '
        any(.[]; .name == "SCANNER_V4_MATCHER_VULNERABILITIES_URL" or .name == "SCANNER_V4_MATCHER_VULNERABILITY_VERSION")
    ' >/dev/null; then
        echo "Scanner V4 comparison cannot replace a custom Matcher vulnerability URL or version" >&2
        return 1
    fi
    # A single Matcher owns the initial import, so one log can prove completion.
    yq eval -i '
        .central.spec.scannerV4.matcher.scaling.autoScaling = "Disabled" |
        .central.spec.scannerV4.matcher.scaling.replicas = 1 |
        del(.central.spec.customize.envVars[] | select(.name == "SCANNER_V4_MATCHER_VULN_BUNDLE_ALLOWLIST"))
    ' "$config" || return 1
    if [[ "$stream" != production ]]; then
        set_custom_env "$config" central SCANNER_V4_MATCHER_VULNERABILITY_VERSION "$stream"
    fi
}

scanner_ci_verify_central() (
    set -o pipefail
    local namespace="$1" stream="$2" expected_digest="$3"
    [[ -n "$stream" ]] || return 0
    if [[ "$stream" != production && ! "$expected_digest" =~ ^[0-9a-f]{64}$ ]]; then
        echo "Missing verified SHA-256 for Scanner V4 bundle $stream" >&2
        return 1
    fi
    local digest version="$stream"
    local endpoint="https://${API_ENDPOINT:?missing Central API endpoint}"
    local auth
    auth="${ROX_USERNAME:-admin}:${ROX_ADMIN_PASSWORD:?missing Central admin password}"
    local curl_args=(--fail --silent --show-error --insecure --max-time 180)
    if [[ "$stream" == production ]]; then
        local release
        release="$(curl "${curl_args[@]}" --config <(curl_cfg user "$auth") "$endpoint/v1/metadata" |
            jq -er '.releaseBuild | if type == "boolean" then tostring else error("missing releaseBuild") end')" || return 1
        version=dev
        if [[ "$release" == true ]]; then
            local versions
            versions="$(kubectl --request-timeout=30s -n "$namespace" exec deployment/scanner-v4-matcher -c matcher -- scanner -version)" || return 1
            read -r _ version _ <<< "$versions"
            [[ "$version" =~ ^v[0-9]+$ ]] || return 1
        fi
    fi

    local request="/api/extensions/scannerdefinitions?version=$version"
    local import_wait="${SCANNER_CI_IMPORT_WAIT_SECONDS:-900}"
    if [[ "$stream" == production ]]; then
        import_wait="${SCANNER_CI_IMPORT_WAIT_SECONDS:-7200}"
    fi
    SCANNER_CI_IMPORT_WAIT_SECONDS="$import_wait" \
        scanner_ci_verify_import "$namespace" scanner-v4-matcher "https://central.$namespace.svc$request" || return 1
    digest="$(curl "${curl_args[@]}" --config <(curl_cfg user "$auth") \
        --header 'X-Scanner-V4-Accept: application/vnd.stackrox.scanner-v4.multi-bundle+zip' \
        "$endpoint$request" | sha256sum)" || return 1
    digest="${digest%% *}"
    if [[ -n "$expected_digest" && "$digest" != "$expected_digest" ]]; then
        echo "Central served SHA-256 $digest for $version; expected $expected_digest" >&2
        return 1
    fi
    printf 'Central served Scanner V4 bundle %s with SHA-256 %s\n' "$version" "$digest"
)

scanner_ci_verify_import() (
    local namespace="$1" deployment="$2" expected_url="$3"
    local wait="${SCANNER_CI_IMPORT_WAIT_SECONDS:-900}"
    [[ "$wait" =~ ^[1-9][0-9]{0,4}$ ]] || return 1
    local deadline=$((SECONDS + wait)) remaining logs evidence
    while (( (remaining = deadline - SECONDS) > 0 )); do
        if logs="$(kubectl --request-timeout="${remaining}s" -n "$namespace" logs "deployment/$deployment")" &&
            evidence="$(awk -v expected="$expected_url" '
                /starting update/ { running = 1; selected = failed = 0; imported = "" }
                running && /fetching vuln update/ {
                    imported = ""
                    selected = 0
                    if (match($0, /(^|[[:space:],{])"?url"?[=:][[:space:]]*"?/)) {
                        url = substr($0, RSTART + RLENGTH)
                        sub(/["[:space:],}].*$/, "", url)
                        selected = (url == expected)
                        source = $0
                    }
                }
                running && /updating bundle failed|errors encountered during updater run|skipping: did not obtain lock/ { failed = 1 }
                running && selected && /update imported/ && /"?kind"?[=:][[:space:]]*"?vulnerability/ && !imported { imported = $0 }
                running && /completed update/ {
                    running = 0
                    if (selected && !failed && imported) {
                        print source
                        print imported
                        print
                        found = 1
                        exit
                    }
                }
                END { if (!found) exit 1 }
            ' <<< "$logs")"; then
            printf '%s\n' "$evidence"
            return 0
        fi
        _scanner_ci_sleep_until "$deadline" 5
    done
    echo "No completed Scanner V4 import observed for $expected_url" >&2
    return 1
)

_scanner_ci_header() {
    awk -v key="$1:" '/^HTTP\// { value = "" }
        tolower($1) == tolower(key) {
            sub(/^[^:]*:[[:space:]]*/, "")
            sub(/\r$/, "")
            value = $0
        }
        END { print value }' "$2"
}

_scanner_ci_sleep_until() {
    local remaining=$(($1 - SECONDS)) interval="$2"
    if ((remaining > interval)); then
        sleep "$interval"
    elif ((remaining > 0)); then
        sleep "$remaining"
    fi
}
