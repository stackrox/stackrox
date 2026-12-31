#!/usr/bin/env bats

setup() {
    root="$BATS_TEST_DIRNAME/../../.."
    parser="$root/.github/workflows/scripts/redhat-key-inventory.py"
}

@test "inventory retains new keys, download links and revocation notices without site chrome" {
    run python3 "$parser" <<'HTML'
<nav>menu</nav><article><script>site code</script>
<div id="release-package"><h3>Release key 3</h3>
<p>Signed <em>container</em>
images.</p><p><a href="/key4">New key 4</a></p></div>
<div id="certificates"><div>unrelated certificate</div></div>
<div id="withdrawn"><p>Release key 3 is revoked.</p></div>
<footer>site footer</footer></article>
HTML
    [ "$status" -eq 0 ]
    [ "$output" = $'Release key 3\nSigned container images.\n</key4> New key 4\nRelease key 3 is revoked.' ]
}

@test "a successful HTTP response without the release inventory is not a successful check" {
    run python3 "$parser" <<< '<article><p>Sign in</p></article>'
    [ "$status" -ne 0 ]
    [[ "$output" == *"Release Package Signing section is missing"* ]]
}

@test "a replacement PEM at the same URL fails the download check" {
    export PEM="$root/pkg/signatures/testdata/rekor_pub.pem"
    cat > "$BATS_TEST_TMPDIR/curl" <<'SH'
#!/bin/sh
cat "$PEM"
SH
    chmod +x "$BATS_TEST_TMPDIR/curl"
    PATH="$BATS_TEST_TMPDIR:$PATH" run bash "$root/.github/workflows/scripts/check-redhat-key-downloads.sh" "$root/pkg/signatures/bundle.json"
    [ "$status" -ne 0 ]
    [[ "$output" == *"download fingerprint is"* ]]
}
