#!/usr/bin/env bats

# Unit tests for the StackRox additions to the scanner-v4-db entrypoint,
# scanner/image/db/scripts/docker-entrypoint.sh.
#
# Run with:
#
#   bats scanner/image/db/bats/docker_entrypoint.bats

load "../../../../scripts/test_helpers.bats"
load helpers

function setup() {
    source "${BATS_TEST_DIRNAME}/../scripts/docker-entrypoint.sh"

    export PGDATA="${BATS_TEST_TMPDIR}/pgdata"
    mkdir -p "$PGDATA"

    # In place of /usr/lib64/pgsql in the image.
    prev_dir="${BATS_TEST_TMPDIR}/pgsql"

    image_bin="${BATS_TEST_TMPDIR}/bin"
    mkdir -p "$image_bin"
    export PATH="${image_bin}:${PATH}"
}


# Calls rox_use_matching_binaries and gathers results.
function use_matching_binaries() {
    local status=0

    rox_use_matching_binaries "$prev_dir" || status=$?
    printf 'first-path=%s\n' "${PATH%%:*}"
    printf 'path=%s\n' "$PATH"
    return "$status"
}

prepare_main_server_stubs() {
    given_data_version "$PGDATA" 16
    mock_executable "$image_bin/id" 'echo 1000'
    given_binary_version "$image_bin" 16
    mock_executable "$image_bin/flock" 'printf "<%s>\n" "$@"'
}

# == rox_use_matching_binaries ==
#
# The function must always return 0: under `set -e` a non-zero return takes the
# container down.

@test "rox_use_matching_binaries - fresh install, no PG_VERSION yet" {
    run use_matching_binaries
    assert_success
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - normal boot" {
    given_binary_version "$image_bin" 16
    given_data_version "$PGDATA" 16
    run use_matching_binaries
    assert_success
    refute_output --partial "no executable"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - data are newer than the image" {
    # Unsupported. The image has no newer binaries.
    given_binary_version "$image_bin" 16
    given_data_version "$PGDATA" 17
    run use_matching_binaries
    assert_success
    refute_output --partial "no executable"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - data match the previous binaries" {
    local data_major=15
    local matching_bin_dir="${prev_dir}/postgresql-${data_major}/bin"
    given_binary_version "$image_bin" 17
    given_data_version "$PGDATA" "$data_major"
    given_prev_binaries "$prev_dir" "$data_major"
    local before="$PATH"
    run use_matching_binaries
    assert_success
    assert_output --partial \
        "Data are still in PostgreSQL ${data_major}, starting the binaries in ${matching_bin_dir}"
    assert_line "path=${matching_bin_dir}:${before}"
}

@test "rox_use_matching_binaries - data do not match the previous binaries" {
    local data_major=14
    local matching_bin_dir="${prev_dir}/postgresql-${data_major}/bin"
    given_binary_version "$image_bin" 16
    given_prev_binaries "$prev_dir" 15
    given_data_version "$PGDATA" "$data_major"
    run use_matching_binaries
    assert_success
    assert_output --partial \
        "Data are in PostgreSQL ${data_major}, but there is no executable ${matching_bin_dir}/postgres"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - matching postgres is not executable" {
    local data_major=15
    local matching_bin_dir="${prev_dir}/postgresql-${data_major}/bin"
    given_binary_version "$image_bin" 16
    given_data_version "$PGDATA" "$data_major"
    given_prev_binaries "$prev_dir" "$data_major"
    chmod -x "${matching_bin_dir}/postgres"
    run use_matching_binaries
    assert_success
    assert_output --partial "no executable"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - corrupted PG_VERSION" {
    given_data_version "$PGDATA" "not-a-version"
    run use_matching_binaries
    assert_success
    assert_output --partial "Cannot read a valid major version from ${PGDATA}/PG_VERSION"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - unparsable binary version" {
    mock_executable "${image_bin}/postgres" "echo 'something else entirely'"
    given_data_version "$PGDATA" 15
    run use_matching_binaries
    assert_success
    assert_output --partial "Cannot read a valid major version from postgres -V"
    assert_line "first-path=${image_bin}"
}

@test "rox_use_matching_binaries - postgres -V failure does not crash the container" {
    mock_executable "${image_bin}/postgres" "exit 127"
    given_data_version "$PGDATA" 15
    # Called without `run`, which would swallow an abort.
    rox_use_matching_binaries "$prev_dir"
    assert_equal "${PATH%%:*}" "$image_bin"
}

# == rox_ssl_groups ==

@test "rox_ssl_groups - previous-major binaries ignore configured groups" {
    # Any postgres other than /usr/bin/postgres counts as previous-major binaries.
    given_binary_version "$image_bin" 15
    ROX_OPENSSL_TLS_GROUPS="X25519MLKEM768:secp256r1" run rox_ssl_groups
    assert_success
    assert_line "prime256v1"
    assert_output --partial "Ignoring ROX_OPENSSL_TLS_GROUPS"
}

@test "rox_ssl_groups - previous-major binaries ignore FIPS-approved P-curves" {
    # On a FIPS node the Operator sends only P-curves; the old server must still
    # get a single curve it understands.
    given_binary_version "$image_bin" 15
    ROX_OPENSSL_TLS_GROUPS="secp384r1:secp521r1" run rox_ssl_groups
    assert_success
    assert_line "prime256v1"
    refute_line "secp384r1:secp521r1"
}

@test "rox_ssl_groups - previous-major binaries without configured groups" {
    given_binary_version "$image_bin" 15
    run rox_ssl_groups
    assert_success
    assert_output "prime256v1"
}

@test "database durability remains enabled by default" {
    prepare_main_server_stubs
    unset SCANNER_CI_DISPOSABLE_DB

    run _main postgres -c config_file=test.conf

    assert_success
    refute_output --partial "<fsync=off>"
    refute_output --partial "<synchronous_commit=off>"
}

@test "disposable CI database disables fsync and synchronous commits" {
    prepare_main_server_stubs
    export SCANNER_CI_DISPOSABLE_DB=true

    run _main postgres -c config_file=test.conf

    assert_success
    assert_output --partial "<fsync=off>"
    assert_output --partial "<synchronous_commit=off>"
}
