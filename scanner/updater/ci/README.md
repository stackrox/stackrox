# Minimal Scanner CI bundle

The generator filters a production dev archive using the Scanner image fixtures,
backend QA identifiers, and the package selectors in `qa-packages.json`. It
checks fixture advisories against their package and distribution or repository,
and validates required feed members and enrichment before replacing the local output.

RHEL fixture packages can declare their indexed repository as `RepositoryCPE`
to validate it with the RHEL matcher. Legacy fixtures with only a RHEL
distribution are checked for distribution, version, and package architecture where applicable.
Their repository applicability remains unverified.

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

## Trial and rollout

PR #23544 is the combined publication and deployment trial. Keep its tracked
`scanner/updater/ci/temporary-adoption` marker on the trial branch. The
required `misc-checks` job fails while the marker is present. It also blocks
literal preview or GCS generation pins in deployment inputs and tracked
generated bundle ZIPs.

1. Merge the generator, publisher, and merge guard in the publication PR.
   Verify the publisher has validated and successfully written the rolling
   `ci-minimal` bundle.
2. Merge the deployment change in a separate adoption PR that consumes the
   rolling URL. Run the affected CI deployment tests against that URL.

### Publishing credentials

Install the publisher workflow on `master` before starting the trial. GitHub
runs it from the default branch after the Scanner DB workflow succeeds.
Restrict both publisher environments to `master`. Require approval for the
exact trial head in `scanner-ci-preview-publisher`. Its environment secret
`GOOGLE_SA_STACKROX_CI_PREVIEW_UPLOADER` needs object creation only under
the trial prefix. Scope `GOOGLE_SA_STACKROX_CI_STABLE_UPLOADER` in
`scanner-ci-stable-publisher` to replacing the single `ci-minimal` ZIP.
The source dev ZIP and published bundles are read over public HTTPS.

### Preview expiration

Before publishing the trial preview, have the `definitions.stackrox.io`
bucket owner add [the seven-day rule](preview-lifecycle-rule.json) to the
existing lifecycle configuration. Its prefix and suffix scope deletion to
`v4/vulnerability-bundles/ci-preview-pr-23544-<head SHA>/vulnerabilities.zip`
trial objects. Keep the existing bucket rules when adding the new rule.
[Cloud Storage lifecycle management](https://docs.cloud.google.com/storage/docs/managing-lifecycles)

Confirm the rule from the repository root using read-only bucket metadata:

```bash
set -o pipefail
gcloud storage buckets describe gs://definitions.stackrox.io --raw --format=json |
  jq -e --slurpfile expected scanner/updater/ci/preview-lifecycle-rule.json \
    'any(.lifecycle.rule[]?; . == $expected[0])'
```

This check requires `storage.buckets.get`. Cloud Storage applies the rule based
on object age. Bucket policy changes belong in the bucket owner's configuration
process.
