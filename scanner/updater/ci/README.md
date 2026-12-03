# Minimal Scanner CI bundle

The generator filters a production dev archive using the Scanner image fixtures,
backend QA identifiers, and the package selectors in `qa-packages.json`. It
checks fixture advisories against their package and distribution or repository,
and validates required feed members and enrichment before replacing the local output.

The shell entry point runs the Go command in `generate/`. It reads operations
using Scanner’s bundle reader and writes selected records using ClairCore’s
production serializer. The CI writer supplies reproducible operation metadata.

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
