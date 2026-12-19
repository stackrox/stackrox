#!/usr/bin/env bash
set -euo pipefail

bucket=definitions.stackrox.io
prefix=v4/vulnerability-bundles
origin="https://storage.googleapis.com/$bucket/$prefix"
public="https://$bucket/$prefix"
archive=vulnerabilities.zip
stable_streams=(ci-minimal/dev "ci-minimal/$(cat scanner/VULNERABILITY_VERSION)")
probe="ci-run=${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:?}"
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT

main() {
    case "${1:?expected prepare, record, or publish}" in
        prepare) prepare ;;
        record) record ;;
        publish) require_publisher; publish ;;
        *) echo "Unknown command: $1" >&2; exit 2 ;;
    esac
}

prepare() {
    local stable previous=0
    for stable in "${stable_streams[@]}"; do
        read_stable "$stable"
        if (( stable_revision > previous )); then previous=$stable_revision; fi
    done
    echo "CI_MINIMAL_PREVIOUS_MEMBER_REVISION=$previous" >> "$GITHUB_ENV"
}

record() {
    local revision commit digest artifact_dir
    revision=$(filter_revision HEAD)
    commit=$(git rev-parse HEAD)
    digest=$(digest_file "${CI_MINIMAL_OUTPUT_PATH:?}")
    artifact_dir="${CI_BUNDLE_ARTIFACT_DIR:?}"
    mkdir -p "$artifact_dir"
    cp "$CI_MINIMAL_OUTPUT_PATH" "$artifact_dir/$archive"
    jq -n --arg commit "$commit" --arg revision "$revision" --arg sha256 "$digest" \
        --arg production "${PRODUCTION_GENERATION:?}" --arg run "$GITHUB_RUN_ID" --arg attempt "$GITHUB_RUN_ATTEMPT" \
        '{commit:$commit, filter_revision:$revision, sha256:$sha256, production_generation:$production, run:$run, attempt:$attempt}' \
        > "$artifact_dir/provenance.json"
}

publish() {
    local kind="${PUBLICATION_KIND:?}" generation revision digest candidate
    local provenance="${CI_BUNDLE_ARTIFACT_DIR:?}/provenance.json"
    candidate="$CI_BUNDLE_ARTIFACT_DIR/$archive"
    [[ -f "$provenance" && ! -L "$provenance" && -f "$candidate" && ! -L "$candidate" ]]
    jq -e --arg commit "${SOURCE_COMMIT:?}" --arg run "${SOURCE_RUN:?}" --arg attempt "${SOURCE_ATTEMPT:?}" '
        .commit == $commit and .run == $run and .attempt == $attempt
    ' "$provenance" >/dev/null
    digest=$(digest_file "$candidate")
    if [[ "$digest" != "$(jq -er .sha256 "$provenance")" ]]; then
        echo "Bundle checksum differs from validated artifact" >&2
        exit 1
    fi
    revision=$(jq -er .filter_revision "$provenance")
    generation=$(jq -er .production_generation "$provenance")
    [[ "$revision" =~ ^[0-9a-f]{64}$ && "$generation" =~ ^[1-9][0-9]*$ ]]

    if [[ "$kind" == preview ]]; then
        publish_preview "$candidate" "$digest" "$revision" "$generation"
    elif [[ "$kind" == stable ]]; then
        local stable
        for stable in "${stable_streams[@]}"; do
            publish_stable "$candidate" "$digest" "$revision" "$generation" "$stable"
        done
    else
        echo "Unexpected publication kind $kind" >&2
        exit 1
    fi
}

publish_preview() {
    local candidate="$1" digest="$2" revision="$3" generation="$4" stream expiry status
    [[ "${SOURCE_PR:?}" =~ ^[1-9][0-9]*$ ]]
    pr_is_current "$SOURCE_PR" "$SOURCE_COMMIT" || { echo "Source PR head changed."; return; }
    stream="ci-preview-pr-$SOURCE_PR-$SOURCE_COMMIT"
    status=$(read_headers "$stream" "$workdir/preview.headers")
    if [[ "$status" == 404 ]]; then
        expiry=$(date -u -d '+3 days' +%FT%TZ)
        gcloud storage cp "$candidate" "gs://$bucket/$prefix/$stream/$archive" \
            --if-generation-match=0 --content-type=application/zip --cache-control=no-cache \
            --custom-metadata="bundle-sha256=$digest,filter-revision=$revision,production-generation=$generation,pr-number=$SOURCE_PR,pr-head-sha=$SOURCE_COMMIT,expires-at=$expiry"
    elif [[ "$status" != 200 ]]; then
        echo "Unable to check preview (HTTP $status)" >&2
        exit 1
    fi
    verify_public "$stream" "$digest" "$revision"
}

publish_stable() {
    local candidate="$1" digest="$2" revision="$3" generation="$4" stable="$5" member_revision
    [[ "$SOURCE_COMMIT" == "$(master_head)" ]] || { echo "Master advanced; leaving the current bundle in place."; return; }
    [[ "$(git rev-parse HEAD)" == "$SOURCE_COMMIT" && "$(filter_revision HEAD)" == "$revision" ]]
    read_stable "$stable"
    if [[ "$stable_production_generation" =~ ^[1-9][0-9]*$ ]] &&
        (( stable_production_generation > generation )); then
        echo "The stable bundle already uses a newer dev generation."
        return
    fi
    if [[ "$stable_digest" =~ ^[0-9a-f]{64}$ && "$revision" == "$stable_filter_revision" &&
          "$generation" == "$stable_production_generation" ]]; then
        verify_public "$stable" "$stable_digest"
        return
    fi
    member_revision=$(archive_revision "$candidate")
    if (( member_revision <= stable_revision )); then
        echo "Candidate revision is stale; rerun validation on current master." >&2
        exit 1
    fi
    gcloud storage cp "$candidate" "gs://$bucket/$prefix/$stable/$archive" \
        --if-generation-match="$stable_generation" --content-type=application/zip --cache-control=no-cache \
        --custom-metadata="bundle-sha256=$digest,filter-revision=$revision,filter-commit=$SOURCE_COMMIT,production-generation=$generation,member-revision=$member_revision"
    verify_public "$stable" "$digest"
}

read_stable() {
    local stable="$1"
    local status
    stable_generation=0
    stable_revision=0
    stable_digest=""
    stable_filter_revision=""
    stable_production_generation=""
    status=$(read_headers "$stable" "$workdir/stable.headers")
    case "$status" in
        200)
            stable_generation=$(header X-Goog-Generation "$workdir/stable.headers")
            stable_revision=$(header X-Goog-Meta-Member-Revision "$workdir/stable.headers")
            stable_digest=$(header X-Goog-Meta-Bundle-SHA256 "$workdir/stable.headers")
            stable_filter_revision=$(header X-Goog-Meta-Filter-Revision "$workdir/stable.headers")
            stable_production_generation=$(header X-Goog-Meta-Production-Generation "$workdir/stable.headers")
            [[ "$stable_generation" =~ ^[1-9][0-9]*$ ]]
            if [[ -z "$stable_revision" ]]; then
                curl --fail --silent --show-error --retry 3 --output "$workdir/stable.zip" \
                    "$origin/$stable/$archive?generation=$stable_generation"
                stable_revision=$(archive_revision "$workdir/stable.zip")
            fi
            [[ "$stable_revision" =~ ^[1-9][0-9]{0,9}$ ]]
            ;;
        404) ;;
        *) echo "Unable to check stable bundle (HTTP $status)" >&2; exit 1 ;;
    esac
}

validate_preview_headers() {
    local number="$1" head="$2" revision="$3" headers="$4" expiry expiry_date
    [[ "$(header X-Goog-Meta-PR-Number "$headers")" == "$number" &&
       "$(header X-Goog-Meta-PR-Head-SHA "$headers")" == "$head" &&
       "$(header X-Goog-Meta-Filter-Revision "$headers")" == "$revision" &&
       "$(header X-Goog-Meta-Bundle-SHA256 "$headers")" == "${5:?}" ]] || return 1
    expiry_date=$(header X-Goog-Meta-Expires-At "$headers")
    [[ "$expiry_date" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]] || return 1
    expiry=$(date -u -d "$expiry_date" +%s) || return 1
    (( expiry > $(date -u +%s) ))
}

verify_public() {
    local stream="$1" digest="$2" modified status
    local url="$public/$stream/$archive"
    curl --fail --silent --show-error --retry 3 --location \
        --dump-header "$workdir/public.headers" --output "$workdir/public.zip" "$url?$probe"
    [[ "$(digest_file "$workdir/public.zip")" == "$digest" ]] || { echo "Public bundle checksum mismatch" >&2; exit 1; }
    if [[ "$stream" == ci-preview-pr-* ]]; then
        validate_preview_headers "$SOURCE_PR" "$SOURCE_COMMIT" "${3:?}" "$workdir/public.headers" "$digest" || {
            echo "Public preview metadata verification failed" >&2
            exit 1
        }
    fi
    modified=$(header Last-Modified "$workdir/public.headers")
    [[ -n "$modified" ]] && date -u -d "$modified" >/dev/null
    status=$(curl --silent --show-error --retry 3 --location --header "If-Modified-Since: $modified" \
        --output /dev/null --write-out '%{http_code}' "$url?$probe")
    [[ "$status" == 304 ]] || { echo "Public bundle returned HTTP $status instead of 304" >&2; exit 1; }
    printf 'Verified the public [Scanner CI bundle](%s) (SHA256 %s).\n' "$url" "$digest" >> "$GITHUB_STEP_SUMMARY"
}

pr_is_current() {
    gh api "repos/$GITHUB_REPOSITORY/pulls/$1" | jq -e --arg head "$2" '
        .state == "open" and .head.sha == $head
        and .head.repo.full_name == "stackrox/stackrox" and .base.repo.full_name == "stackrox/stackrox"
        and any(.labels[]?; .name == "ci-scanner-preview") and .user.login != "dependabot[bot]"
    ' >/dev/null
}

master_head() {
    gh api "repos/$GITHUB_REPOSITORY/git/ref/heads/master" --jq '.object.sha'
}

filter_revision() {
    git ls-tree "$1" -- go.mod go.sum pkg/utils scanner/updater/jsonblob \
        scanner/updater/ci/generate scanner/updater/ci/generate-ci-minimal-bundle.sh \
        scanner/updater/ci/qa-packages.json scanner/e2etests/testdata/image_tests.json scanner/VULNERABILITY_VERSION |
        sha256sum | cut -d' ' -f1
}

archive_revision() {
    python3 - "$1" <<'PY'
import calendar
import struct
import sys
import zipfile

def modification_time(member):
    extra = member.extra
    while len(extra) >= 4:
        kind, size = struct.unpack_from("<HH", extra)
        field, extra = extra[4:4 + size], extra[4 + size:]
        if kind == 0x5455 and len(field) >= 5 and field[0] & 1:
            return struct.unpack_from("<I", field, 1)[0]
    return calendar.timegm(member.date_time)

with zipfile.ZipFile(sys.argv[1]) as archive:
    print(max(modification_time(member) for member in archive.infolist()
              if member.filename.endswith(".json.zst")))
PY
}

read_headers() {
    curl --silent --show-error --retry 3 --head --write-out '%{http_code}' \
        --output "$2" "$origin/$1/$archive?$probe"
}

header() {
    awk -v key="$1:" '/^HTTP\// { value = "" }
        tolower($1) == tolower(key) {
            sub(/^[^:]*:[[:space:]]*/, "")
            sub(/\r$/, "")
            value = $0
        }
        END { print value }' "$2"
}

digest_file() {
    sha256sum "$1" | cut -d' ' -f1
}

require_publisher() {
    if [[ "${PUBLICATION_KIND:-}" == preview ]]; then
        [[ "$GITHUB_REPOSITORY" == stackrox/stackrox && "$GITHUB_EVENT_NAME" == pull_request ]]
        return
    fi
    [[ "$GITHUB_REPOSITORY" == stackrox/stackrox && "$GITHUB_REF" == refs/heads/master &&
       ( "$GITHUB_EVENT_NAME" == push || "$GITHUB_EVENT_NAME" == schedule || "$GITHUB_EVENT_NAME" == workflow_dispatch ) ]] || { echo "Publication requires the protected master workflow" >&2; exit 1; }
}

main "$@"
