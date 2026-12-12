#!/usr/bin/env bats

setup() {
    SCRIPT="$BATS_TEST_DIRNAME/../check-changelog-placement.sh"
    cd "$BATS_TEST_TMPDIR" || return
    git init -q -b main repo
    cd repo || return
    git config user.name test
    git config user.email test@example.com
    cat >CHANGELOG.md <<'EOF'
# Changelog

Entries in this file should be limited to user-facing changes.

## [NEXT RELEASE]

### Added Features

- ROX-1: first entry
- ROX-2: second entry

## [5.0.0]

### Added Features

- ROX-3: released entry

## [4.9.0]

- ROX-4: older entry
EOF
    git add CHANGELOG.md
    git commit -q -m base
    BASE="$(git rev-parse HEAD)"
}

# Inserts $2 as a new line after the line equal to $1.
insert_after() {
    awk -v after="$1" -v text="$2" '{ print } $0 == after { print text }' CHANGELOG.md >CHANGELOG.tmp
    mv CHANGELOG.tmp CHANGELOG.md
}

commit_change() {
    git commit -q -am change
}

line_of() {
    grep -nxF -- "$1" CHANGELOG.md | cut -d: -f1
}

@test "entry added under NEXT RELEASE passes" {
    insert_after '- ROX-2: second entry' '- ROX-5: new entry'
    commit_change
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 0 ]
    [ -z "$output" ]
}

@test "entry added under an old release fails" {
    insert_after '- ROX-3: released entry' '- ROX-5: misplaced entry'
    commit_change
    line="$(line_of '- ROX-5: misplaced entry')"
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 1 ]
    [[ "$output" == *"::error file=CHANGELOG.md,line=${line}::"* ]]
    [[ "$output" == *"found additions under ## [5.0.0] at line ${line}."* ]]
}

@test "entry added in the preamble fails" {
    insert_after '# Changelog' '- ROX-5: preamble entry'
    commit_change
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 1 ]
    [[ "$output" == *"found additions above the first release heading at line 2."* ]]
}

@test "edit of an existing old release line passes" {
    awk '{ sub(/released entry$/, "released entry, reworded") } { print }' CHANGELOG.md >CHANGELOG.tmp
    mv CHANGELOG.tmp CHANGELOG.md
    commit_change
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 0 ]
    [ -z "$output" ]
}

@test "deletion only passes" {
    grep -vxF -- '- ROX-4: older entry' CHANGELOG.md >CHANGELOG.tmp
    mv CHANGELOG.tmp CHANGELOG.md
    commit_change
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 0 ]
    [ -z "$output" ]
}

@test "no CHANGELOG.md change passes" {
    git commit -q --allow-empty -m empty
    run "$SCRIPT" "$BASE" master
    [ "$status" -eq 0 ]
    [ -z "$output" ]
}

@test "misplaced entry on a release branch warns and passes" {
    insert_after '- ROX-3: released entry' '- ROX-5: misplaced entry'
    commit_change
    run "$SCRIPT" "$BASE" release-5.0
    [ "$status" -eq 0 ]
    [[ "$output" == *"::warning file=CHANGELOG.md,line="* ]]
    [[ "$output" != *"::error"* ]]
}

@test "wrong argument count is a usage error" {
    run "$SCRIPT" "$BASE"
    [ "$status" -eq 2 ]
    [[ "$output" == *"Usage:"* ]]
}

@test "base without a merge base asks for full history" {
    git checkout -q --orphan unrelated
    git commit -q -m unrelated
    unrelated="$(git rev-parse HEAD)"
    git checkout -q main
    insert_after '- ROX-3: released entry' '- ROX-5: misplaced entry'
    commit_change
    run "$SCRIPT" "$unrelated" master
    [ "$status" -eq 2 ]
    [[ "$output" == *"needs full history (fetch-depth: 0): no merge base between ${unrelated} and HEAD"* ]]
}
