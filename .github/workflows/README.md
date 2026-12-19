# GitHub Actions

## Upstream Release Automation

### General Rules

* **Ensure reentrancy**: expect a workflow to be re-run from failed state;
* **Suggest the next step** if it is not automated: print `:arrow_right:` emoji
  with the suggested action to `$GITHUB_STEP_SUMMARY` or post a message to Slack;
* **Highlight major things**: print to stdout with `::error::`, `::warning::` or
  `::notice::` prefix to higlight important status. Markdown is not supported;
* **Log minor things**: print to `$GITHUB_STEP_SUMMARY` with markdown to describe
  the executed actions and suggest the next step;
* **Support dry-run**: use the `DRY_RUN` environment variable to check for dry-run,
  it holds `true` or `false` values;
* **Extract large scripts**: look in the `scripts` folder for examples;

## CI-Failure Auto Backport

`ci-failure-backport.yml` runs on every push to `master`. It finds the merged PR,
reads the ROX Jira keys from the PR title, and if a referenced issue carries the
`CI_Failure` Jira label, it adds a `backport release-X.Y` label for every
supported release branch (Full/Maintenance Support per the Product Lifecycle API,
plus any newer pre-GA branch, minus branches already handled). The existing
`backport-pr.yaml` then cherry-picks, opens backport PRs assigned to the original
author, and - for CI-failure backports only - sets the Fix Version on the original
ROX issue (or comments there when the cherry-pick conflicts). Backport PRs of
CI-failure fixes carry the `ci-failure-backport` label for filtering.

* **Opt out**: remove the `backport release-X.Y` labels from the original PR
  before the backport run starts, or close the bot-created backport PR.
* **Re-run / retro-apply**: use `workflow_dispatch` on `ci-failure-backport.yml`
  (`pr_number` + `dry_run` inputs; `dry_run: true` only prints what would happen).
* **Re-runs do not duplicate Jira work**: every handled ROX issue is labeled
  `CI_Backport_Commented_<branch>` (fork PRs: `CI_Backport_Manual_Requested`);
  remove that label to re-trigger the Jira handling.
* **Fork PRs** cannot be backported automatically; the workflow comments on the
  ROX issue asking for a manual backport instead.

See `scripts/ci/ci_failure_backport/README.md` for how the scripts work and how
to run and test them locally.
