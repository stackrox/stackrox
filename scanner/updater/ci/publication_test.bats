#!/usr/bin/env bats

@test "publisher rejects changed bytes before contacting cloud storage" {
  local publisher="$BATS_TEST_DIRNAME/../../../.github/workflows/scripts/scanner-ci-bundle-publication.sh"
  export GITHUB_REPOSITORY=stackrox/stackrox GITHUB_REF=refs/heads/master GITHUB_EVENT_NAME=workflow_run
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
