#!/usr/bin/env bash
set -euo pipefail

bucket=definitions.stackrox.io
prefix=v4/vulnerability-bundles
origin="https://storage.googleapis.com/$bucket/$prefix"
public="https://$bucket/$prefix"
archive=vulnerabilities.zip
stable=ci-minimal
probe="ci-run=${GITHUB_RUN_ID:?}-${GITHUB_RUN_ATTEMPT:?}"
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT

main() {
    case "${1:?expected prepare, record, locate, or publish}" in
        prepare) prepare ;;
        record) record ;;
        locate) require_publisher; locate ;;
        publish) require_publisher; publish ;;
        *) echo "Unknown command: $1" >&2; exit 2 ;;
    esac
}

prepare() {
    local generation previous_revision
    curl --fail --silent --show-error --retry 3 --head \
        --output "$workdir/source.headers" "$origin/dev/$archive?$probe"
    generation=$(header X-Goog-Generation "$workdir/source.headers")
    [[ "$generation" =~ ^[1-9][0-9]*$ ]] || { echo "Missing dev bundle generation" >&2; exit 1; }
    read_stable
    previous_revision="$stable_revision"
    {
        echo "PRODUCTION_GENERATION=$generation"
        echo "SOURCE_BUNDLE_URL=$origin/dev/$archive?generation=$generation"
        echo "CI_MINIMAL_PREVIOUS_MEMBER_REVISION=$previous_revision"
    } >> "$GITHUB_ENV"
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

locate() {
    local event head run attempt kind number=0 count
    jq -er '
        .workflow_run | select(.conclusion == "success")
        | select((.path | split("@")[0]) == ".github/workflows/scanner-db-integration-tests.yaml")
        | select(.head_repository.full_name == "stackrox/stackrox")
        | [.event, .head_sha, .id, .run_attempt, (.pull_requests[0].number // 0)]
        | @tsv
    ' "$GITHUB_EVENT_PATH" > "$workdir/source-run"
    IFS=$'\t' read -r event head run attempt number < "$workdir/source-run"
    [[ "$head" =~ ^[0-9a-f]{40}$ && "$run" =~ ^[1-9][0-9]*$ && "$attempt" =~ ^[1-9][0-9]*$ ]]
    case "$event" in
        pull_request)
            [[ "$number" == 23544 ]] || return 0
            pr_is_current "$number" "$head" || return 0
            kind=preview
            ;;
        push|schedule|workflow_dispatch)
            [[ "$head" == "$(master_head)" ]] || return 0
            kind=stable
            ;;
        *) return 0 ;;
    esac

    count=$(gh api --method GET "repos/$GITHUB_REPOSITORY/actions/runs/$run/artifacts" \
        -f name="scanner-ci-bundle-$attempt" --jq '.total_count')
    case "$count" in
        0) echo "No validated bundle from source attempt."; return 0 ;;
        1) ;;
        *) echo "Unexpected number of validated artifacts ($count)" >&2; exit 1 ;;
    esac
    {
        echo "kind=$kind"
        echo "commit=$head"
        echo "run=$run"
        echo "attempt=$attempt"
        echo "pr=$number"
    } >> "$GITHUB_OUTPUT"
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
    [[ "$digest" == "$(jq -er .sha256 "$provenance")" ]]
    revision=$(jq -er .filter_revision "$provenance")
    generation=$(jq -er .production_generation "$provenance")
    [[ "$revision" =~ ^[0-9a-f]{64}$ && "$generation" =~ ^[1-9][0-9]*$ ]]

    if [[ "$kind" == preview ]]; then
        publish_preview "$candidate" "$digest" "$revision" "$generation"
    elif [[ "$kind" == stable ]]; then
        publish_stable "$candidate" "$digest" "$revision" "$generation"
    else
        echo "Unexpected publication kind $kind" >&2
        exit 1
    fi
}

publish_preview() {
    local candidate="$1" digest="$2" revision="$3" generation="$4" stream expiry status
    [[ "${SOURCE_PR:?}" == 23544 ]]
    pr_is_current "$SOURCE_PR" "$SOURCE_COMMIT" || { echo "Source PR head changed."; return; }
    git fetch --no-tags --depth=1 origin "refs/pull/$SOURCE_PR/head"
    [[ "$(git rev-parse FETCH_HEAD)" == "$SOURCE_COMMIT" && "$(filter_revision FETCH_HEAD)" == "$revision" ]]
    stream="ci-preview-pr-$SOURCE_PR-$SOURCE_COMMIT"
    status=$(read_headers "$stream" "$workdir/preview.headers")
    case "$status" in
        200)
            validate_preview_headers "$SOURCE_PR" "$SOURCE_COMMIT" "$revision" "$workdir/preview.headers"
            digest=$(header X-Goog-Meta-Bundle-SHA256 "$workdir/preview.headers")
            ;;
        404)
            local committed now
            committed=$(git show -s --format=%ct FETCH_HEAD)
            now=$(date -u +%s)
            if (( now - committed >= 7 * 24 * 3600 )); then
                echo "The PR head is already seven days old; skipping preview creation."
                return
            fi
            expiry=$(date -u -d '+7 days' +%FT%TZ)
            gcloud storage cp "$candidate" "gs://$bucket/$prefix/$stream/$archive" \
                --if-generation-match=0 --content-type=application/zip --cache-control=no-cache \
                --custom-metadata="bundle-sha256=$digest,filter-revision=$revision,production-generation=$generation,pr-number=$SOURCE_PR,pr-head-sha=$SOURCE_COMMIT,expires-at=$expiry"
            ;;
        *) echo "Unable to check preview (HTTP $status)" >&2; exit 1 ;;
    esac
    verify_public "$stream" "$digest" "$revision"
}

publish_stable() {
    local candidate="$1" digest="$2" revision="$3" generation="$4" member_revision source_event
    [[ "$SOURCE_COMMIT" == "$(master_head)" ]] || { echo "Master advanced; leaving the current bundle in place."; return; }
    [[ "$(git rev-parse HEAD)" == "$SOURCE_COMMIT" && "$(filter_revision HEAD)" == "$revision" ]]
    read_stable
    source_event=$(jq -er '.workflow_run.event' "$GITHUB_EVENT_PATH")
    if [[ "$source_event" == push ]] && find_trial_preview "$revision" "$generation" "$digest"; then
        candidate="$workdir/promotion.zip"
        digest=$(digest_file "$candidate")
        generation="$promotion_generation"
        echo "Reusing the validated PR preview $promotion_stream."
    fi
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

find_trial_preview() {
    local revision="$1" generation="$2" validated_digest="$3" number=23544 head status digest member_revision
    head=$(gh api "repos/$GITHUB_REPOSITORY/pulls/$number" --jq '.head.sha') || return 1
    [[ "$head" =~ ^[0-9a-f]{40}$ ]] || return 1
    promotion_stream="ci-preview-pr-$number-$head"
    status=$(read_headers "$promotion_stream" "$workdir/promotion.headers") || return 1
    [[ "$status" == 200 ]] || return 1
    validate_preview_headers "$number" "$head" "$revision" "$workdir/promotion.headers" || return 1
    promotion_generation=$(header X-Goog-Meta-Production-Generation "$workdir/promotion.headers")
    [[ "$promotion_generation" =~ ^[1-9][0-9]*$ ]] || return 1
    [[ "$promotion_generation" == "$generation" ]] || return 1
    digest=$(header X-Goog-Meta-Bundle-SHA256 "$workdir/promotion.headers")
    # Only promote bytes independently tested on master.
    [[ "$digest" == "$validated_digest" ]] || return 1
    curl --fail --silent --show-error --retry 3 --location --output "$workdir/promotion.zip" \
        "$public/$promotion_stream/$archive?$probe" || return 1
    [[ "$(digest_file "$workdir/promotion.zip")" == "$digest" ]] || return 1
    member_revision=$(archive_revision "$workdir/promotion.zip") || return 1
    (( member_revision > stable_revision ))
}

read_stable() {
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
       "$(header X-Goog-Meta-Bundle-SHA256 "$headers")" =~ ^[0-9a-f]{64}$ ]] || return 1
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
        validate_preview_headers "$SOURCE_PR" "$SOURCE_COMMIT" "${3:?}" "$workdir/public.headers" || {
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
        and .user.login != "dependabot[bot]"
    ' >/dev/null
}

master_head() {
    gh api "repos/$GITHUB_REPOSITORY/git/ref/heads/master" --jq '.object.sha'
}

filter_revision() {
    git ls-tree "$1" -- go.mod go.sum pkg/utils scanner/updater/jsonblob \
        scanner/updater/ci/generate scanner/updater/ci/generate-ci-minimal-bundle.sh \
        scanner/updater/ci/qa-packages.json scanner/e2etests/testdata/image_tests.json \
        qa-tests-backend/src/test/groovy |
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
    [[ "$GITHUB_REPOSITORY" == stackrox/stackrox && "$GITHUB_REF" == refs/heads/master &&
       "$GITHUB_EVENT_NAME" == workflow_run ]] || { echo "Publication requires the protected master workflow" >&2; exit 1; }
}

main "$@"
