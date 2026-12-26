#!/usr/bin/env bats
# shellcheck disable=SC1091

load "../../test_helpers.bats"

setup() {
    source "${BATS_TEST_DIRNAME}/../lib.sh"
}

@test "accepts valid Docker image tags" {
    for tag in latest 4.12.x-123-gabc _dev 4.12.0-fast; do
        run validate_image_tag "$tag"
        assert_success
    done
}

@test "rejects tags that can alter Make recipes or image references" {
    local injection="bad\$(touch /tmp/injected)"
    for tag in 'bad;command' "$injection" '-bad' '.bad' 'bad!' \
        $'line\nbreak' "$(printf 'x%.0s' {1..129})"; do
        run validate_image_tag "$tag"
        assert_failure
    done
}
