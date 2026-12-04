# Minimal Scanner CI bundle

The generator filters a production dev archive using the Scanner image fixtures,
backend QA identifiers, and the package selectors in `qa-packages.json`. It reads a
local ZIP and writes the result atomically. Before publication, the fixture test
checks required findings and enrichment and imports the candidate into PostgreSQL.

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
epoch-1 `nodejs-full-i18n` binary. The fixture test checks all other
package/advisory expectations at their installed versions.

## How the bundle moves through CI

The numbered interactions show one candidate moving through CI. Steps 1 and 6 access different objects in the same definitions bucket.

```mermaid
sequenceDiagram
    participant CI as GitHub Actions
    participant Source as GCS / dev feed
    participant Gen as Go generator
    participant Test as Scanner matcher test / PostgreSQL
    participant Art as Actions artifact storage
    participant Pub as GCS / CI bundles
    participant E2E as GKE QA or Jenkins
    CI->>Source: 1. Download production ZIP at a pinned generation
    CI->>Gen: 2. Read local ZIP and fixture selectors
    Gen->>Gen: 3. Select advisories and enrichment
    Gen-->>CI: 4. Write candidate ZIP
    CI->>Test: 5. Check coverage, import ZIP, scan fixtures
    alt Validation fails
        Test-->>CI: Fail the job
    else Validation passes and publication was requested
        CI->>Art: 6. Store validated ZIP and provenance
        Art-->>CI: Publisher downloads that artifact
        alt Labeled PR
            CI->>Pub: Create preview for PR number and head SHA
        else Eligible master build
            CI->>Pub: Update rolling ci-minimal
        end
        Pub-->>CI: Download published ZIP and verify digest
    end
    E2E->>Pub: 7. Fetch the preview SHA pinned in the trial config
```

### Inside the Go generator

The writer drives the per-member loop. Its callback selects records and passes each retained record back to the writer.

```mermaid
flowchart TD
    subgraph mainGo["main.go"]
        run["run()"] --> stage["stageArchive()"]
    end
    subgraph selectionGo["selection.go"]
        load["loadSelection()"]
        build["buildBundle()"]
        filter["filterMember()"] --> keep["keepRecord()"]
    end
    subgraph writerGo["writer.go"]
        archive["writeArchive()"] --> member["writeMember()"]
        member --> operation["writeOperation()"]
    end
    run --> load
    stage --> build
    build --> archive
    member -->|visit callback| filter
    filter -->|emit retained record| member
```

<details>
<summary>1. Pin and download</summary>

CI reads the production dev generation and downloads that revision as a local ZIP. [Validation job](../../../.github/workflows/scanner-db-integration-tests.yaml)

</details>

<details>
<summary>2. Load selection rules</summary>

`run()` calls `loadSelection()` to read Scanner fixture identifiers, backend QA identifiers, and package selectors. [main.go](generate/main.go) · [selection.go](generate/selection.go) · [qa-packages.json](qa-packages.json)

</details>

<details>
<summary>3. Filter records</summary>

`buildBundle()` first collects RHEL IDs to retain affected and unaffected ranges. For each member, `filterMember()` uses `keepRecord()` to select vulnerabilities or enrichment. [selection.go](generate/selection.go)

</details>

<details>
<summary>4. Write the candidate</summary>

`stageArchive()` creates a temporary file. `writeArchive()`, `writeMember()`, and `writeOperation()` serialize retained records. After generation succeeds, `run()` renames the staged file to the output path. [writer.go](generate/writer.go) · [main.go](generate/main.go)

</details>

<details>
<summary>5. Validate</summary>

`TestFixtureMatching()` checks archive coverage with `validateBundle()`, imports the ZIP into disposable PostgreSQL with `updater.Load()`, and calls `checkMatching()`. A failure stops publication. [Fixture coverage](generate/fixture_coverage_test.go) · [Matcher test](generate/matching_test.go)

</details>

<details>
<summary>6. Publish</summary>

`record()` saves the digest and provenance alongside the ZIP in an Actions artifact. The publication job downloads that artifact. `publish()` verifies it and calls `publish_preview()` or `publish_stable()`. Both call `verify_public()` to verify the downloaded bytes. [Publication script](../../../.github/workflows/scripts/scanner-ci-bundle-publication.sh)

</details>

<details>
<summary>7. Consume the pinned preview</summary>

`config_part_1()` supplies the URL to the GKE QA deployment. Jenkins pins its own URL. Both can use a previously published SHA while a new candidate is built. [GKE QA](../../../qa-tests-backend/scripts/run-part-1.sh) · [Jenkins trial workflow](https://github.com/stackrox/jenkins-plugin/blob/0de4e30d7fa75906213f8c3a5352a68abcf0a879/.github/workflows/tests.yaml)

</details>

## Trial and rollout

The merge guard blocks the temporary preview URL in the GKE QA deployment script.

1. Merge the generator, publisher, and merge guard in the publication PR.
   Verify the publisher has validated and successfully written the rolling
   `ci-minimal` bundle.
2. Merge the deployment change in a separate adoption PR that consumes the
   rolling URL. Run the affected CI deployment tests against that URL.

### Publishing credentials

Apply `ci-scanner-preview` to a same-repository PR to publish its validated
head and each subsequent push. The PR job publishes the validated preview directly.
The master workflow publishes the rolling object. Both jobs authenticate with
`GOOGLE_SA_STACKROX_HUB_VULN_DUMP_UPLOADER`.
The source dev ZIP and published bundles are read over public HTTPS.

### Preview expiration

Before publishing the trial preview, have the `definitions.stackrox.io`
bucket owner add [the three-day rule](preview-lifecycle-rule.json) to the
existing lifecycle configuration. Its prefix and suffix scope deletion to
`v4/vulnerability-bundles/ci-preview-pr-<number>-<head SHA>/vulnerabilities.zip`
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
