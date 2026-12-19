#!/usr/bin/env bats

@test "test targets enable CGO only when required by race flags" {
    cd "$BATS_TEST_DIRNAME/../tests"
    check_cgo() {
        local expected="$1"
        shift
        local actual
        actual=$(make -s --no-print-directory -f Makefile -f - "$@" test-common test-integration 2>/dev/null <<'MAKE'
test-common test-integration: ; @echo $(CGO_ENABLED)
MAKE
        )
        [[ "$actual" == "$expected" ]]
    }

    check_cgo $'1\n0' UNAME_S=Linux GOFLAGS=-race=false TESTFLAGS=--race
    check_cgo $'0\n1' UNAME_S=Linux GOFLAGS=--race=true TESTFLAGS='-race --race=false'
    check_cgo $'0\n0' UNAME_S=Darwin GOFLAGS=-race TESTFLAGS=-race
    check_cgo $'1\n1' UNAME_S=Darwin GOFLAGS=-race=false TESTFLAGS= CGO_ENABLED=1
}
