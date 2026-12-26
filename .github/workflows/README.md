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

## Scanner updater job metrics

The updater records metrics after the final checkout and before post-job cleanup.
The recorded status and duration exclude post-job hooks. Metrics use the same
`GCP_WORKLOAD_IDENTITY_PROVIDER` used for storage. Both steps run as the same
workflow identity. Scope the BigQuery grant to an attribute matching the
`scanner-updater-schedule.yaml` caller and `scanner-updater-export.yaml` job
with the intended repository, events and refs. The production storage
attribute also matches other workflows.

The federated principal needs permission to create BigQuery jobs in
`acs-san-stackroxci` and the `ciMetricsTableInserter` role on
`ci_metrics.stackrox_jobs`. Verify a completed run by looking up its
`RUN_ID.ATTEMPT.update.` prefix in the table after the batch query finishes.
Authentication and recording failures are nonfatal.
