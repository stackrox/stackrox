#!/usr/bin/env bats

@test "publisher rejects changed bytes before contacting cloud storage" {
  local publisher="$BATS_TEST_DIRNAME/../../../.github/workflows/scripts/scanner-ci-bundle-publication.sh"
  export GITHUB_REPOSITORY=stackrox/stackrox GITHUB_REF=refs/heads/master GITHUB_EVENT_NAME=push
  export GITHUB_RUN_ID=1 GITHUB_RUN_ATTEMPT=1 SOURCE_RUN=1 SOURCE_ATTEMPT=1
  export PUBLICATION_KIND=stable CI_BUNDLE_ARTIFACT_DIR="$BATS_TEST_TMPDIR/artifact"
  export CI_MINIMAL_OUTPUT_PATH="$BATS_TEST_TMPDIR/generated.zip" PRODUCTION_GENERATION=1
  cd "$BATS_TEST_DIRNAME/../../.." || return 1
  SOURCE_COMMIT="$(git rev-parse HEAD)"
  export SOURCE_COMMIT
  printf 'validated bytes' > "$CI_MINIMAL_OUTPUT_PATH"
  "$publisher" record
  printf 'different bytes' > "$CI_BUNDLE_ARTIFACT_DIR/vulnerabilities.zip"

  run "$publisher" publish
  [ "$status" -ne 0 ]
  [[ "$output" == *'Bundle checksum differs from validated artifact'* ]]
}

@test "prepare checks dev and release streams for the latest published revision" {
  cd "$BATS_TEST_DIRNAME/../../.." || return 1
  export GITHUB_RUN_ID=1 GITHUB_RUN_ATTEMPT=1 GITHUB_ENV="$BATS_TEST_TMPDIR/env"
  export release_stream
  release_stream=$(cat scanner/VULNERABILITY_VERSION)
  curl() {
    local url="${!#}" revision
    case "$url" in
      */ci-minimal/dev/vulnerabilities.zip\?*) revision=10 ;;
      */ci-minimal/"$release_stream"/vulnerabilities.zip\?*) revision=20 ;;
      *) return 1 ;;
    esac
    while [[ "$1" != --output ]]; do shift; done
    printf 'X-Goog-Generation: 1\nX-Goog-Meta-Member-Revision: %s\n' "$revision" > "$2"
    printf 200
  }
  export -f curl
  run .github/workflows/scripts/scanner-ci-bundle-publication.sh prepare
  [ "$status" -eq 0 ]
  [ "$(cat "$GITHUB_ENV")" = CI_MINIMAL_PREVIOUS_MEMBER_REVISION=20 ]
}
