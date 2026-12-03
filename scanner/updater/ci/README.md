# Minimal Scanner CI bundle

The generator filters a production dev archive using the Scanner image fixtures,
backend QA identifiers, and the package selectors in `qa-packages.json`. It
checks fixture advisories against their package and distribution or repository,
and validates required feed members and enrichment before replacing the local output.

The shell entry point runs the Go command in `generate/`. It reads operations
using Scanner’s bundle reader and writes selected records using ClairCore’s
production serializer. The CI writer supplies reproducible operation metadata.

The Scanner DB integration workflow runs the generator against the public dev
archive and verifies fixture matches in disposable PostgreSQL.

From the repository root, generate a candidate and check it with a disposable
PostgreSQL instance:

```sh
export CI_MINIMAL_BUNDLE_PATH=/tmp/ci-minimal.zip
SOURCE_BUNDLE_ZIP=/path/to/production.zip CI_MINIMAL_OUTPUT_PATH="$CI_MINIMAL_BUNDLE_PATH" \
  scanner/updater/ci/generate-ci-minimal-bundle.sh
SCANNER_CI_TEST_DB=postgresql://localhost/postgres?sslmode=disable \
  go test ./scanner/updater/ci/generate -run '^TestFixtureMatching$' -count=1
```

The database user needs permission to create temporary databases. Add
`--check-reproducible` to generate twice and compare bytes.

The `apache-server-scannerci` fixture also describes historical Ubuntu 14.04
data. Its four `cron` findings for `3.0pl1-124ubuntu2` (CVE-2017-9525 and
CVE-2019-9704 through CVE-2019-9706) require that historical feed. The current
dev bundle can validate the remaining findings for this image.

Two expectations for the RHEL 8 `sandbox-nodejs-10` image also require
historical data. The dev snapshot lists RHSA-2021:0548 and RHSA-2021:0735 for
the epoch-0 `nodejs` binary. It has no applicable record for the fixture's
epoch-1 `nodejs-full-i18n` binary. The generator checks all other
package/advisory expectations at their installed versions.
