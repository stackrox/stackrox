# CI-failure backporter

Automatically backports CI-failure fixes in `stackrox/stackrox` to the supported
release branches, using the existing backport workflow (`backport-pr.yaml`,
[tibdex/backport](https://github.com/tibdex/backport)) for the cherry-picking.

Two commands, both invoked via `scripts/ci/ci-failure-backport.py`:

* **`label`** (run by `.github/workflows/ci-failure-backport.yml` on every push
  to `master`): finds the merged PR, reads the ROX Jira keys from the PR title,
  and — if a referenced issue carries the `CI_Failure` Jira label — adds a
  `backport release-X.Y` label per supported release branch (Full/Maintenance
  Support per the Red Hat [Product Lifecycle API], plus any newer pre-GA branch
  that exists in the repo). Adding the labels is what triggers the backport
  workflow, so they MUST be added with the RHACS bot token: events caused by the
  default `GITHUB_TOKEN` do not start other workflows.
* **`jira`** (run as a step in `backport-pr.yaml` after tibdex/backport, on the
  `labeled` event): for CI-failure backports only, adds the branch's Fix Version
  to the original ROX issue and comments there with the backport PR link; on
  cherry-pick conflicts, comments the manual steps instead. Backport PRs of
  CI-failure fixes are labeled `ci-failure-backport` for filtering.

No new Jira issues are created — the original issue accumulates the Fix Versions
so the backport audit (`audit-backport-prs.yml`) passes as-is.

## Idempotency

Re-runs never duplicate Jira work:

* GitHub label adds are idempotent (adding an existing label fires no event).
* A branch whose `backport-<PR>-to-<branch>` bot branch already exists is
  skipped by `label`.
* Every Jira comment the workflow posts starts with the stable marker
  `[ci-failure-backport] <branch>` (`[ci-failure-backport] manual-request` for
  the fork-PR comment). The marker is the idempotency API: comments are
  matched by this exact string — the human-readable text below it can change
  freely — and a branch whose marker exists on an issue is skipped entirely,
  including its Fix Version (so a deliberately removed version is not
  re-added). Deleting the marker comment re-triggers the handling.

## Running the tests

The code is stdlib-only; only the test tooling needs installing. With
[uv](https://docs.astral.sh/uv/) (isolated interpreter and environment, nothing
touches your system Python):

```console
$ uv run --python 3.12 --with pytest pytest scripts/ci/ci_failure_backport/tests/ -v
```

Lint and format ([ruff](https://docs.astral.sh/uv/), same checks as the CI job):

```console
$ uv run --python 3.12 --with ruff ruff check scripts/ci/ci_failure_backport/
$ uv run --python 3.12 --with ruff ruff format --check scripts/ci/ci_failure_backport/
```

## Running the commands manually

```console
$ GH_TOKEN=<PAT> JIRA_USER=<email> JIRA_TOKEN=<token> \
  PR_NUMBER=24588 DRY_RUN=true \
  python3 scripts/ci/ci-failure-backport.py label
```

Environment variables:

| Variable     | Command | Meaning |
| :----------- | :------ | :------ |
| `GH_TOKEN`   | both    | GitHub token; `RHACS_BOT_GITHUB_TOKEN` in CI. For local dry runs a read-only PAT is enough (the repo is public; labels are only added when `DRY_RUN` is false) |
| `JIRA_USER`  | both    | Jira user (email) for Basic auth |
| `JIRA_TOKEN` | both    | Jira API token |
| `SHA`        | `label` | Commit SHA pushed to master (used to find the merged PR) |
| `PR_NUMBER`  | `label` | PR number to label; takes precedence over `SHA` |
| `DRY_RUN`    | both    | `true` prints what would happen and changes nothing |
| `LABEL`      | `jira`  | The `backport release-X.Y` label that triggered the run |
| `ORIGINAL_PR`| `jira`  | Number of the merged original PR |
| `CREATED_PRS`| `jira`  | tibdex/backport's `created_pull_requests` output (JSON object mapping branch → backport PR number; `{}` on conflict) |
| `JIRA_PROJECT`| `jira` | Jira project key, defaults to `ROX` |

`DRY_RUN=true` never writes — not to GitHub and not to Jira — so it is safe to
run against any merged PR.

[Product Lifecycle API]: https://access.redhat.com/product-life-cycles/api/v1/products?name=Red%20Hat%20Advanced%20Cluster%20Security%20for%20Kubernetes
