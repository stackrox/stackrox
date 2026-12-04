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
        archive["writeArchive()"] --> member["wr