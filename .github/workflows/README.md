# GitHub Actions

## Direct GKE provisioning

The [direct GKE action](../actions/direct-gke-auth/action.yaml) exchanges the
job's GitHub OIDC token for Google Cloud access. The
[trust configuration](https://github.com/stackrox/automation-iac/tree/main/resources/workload-identities/github/gke)
defines the allowed workflows and refs and sets the repository variables
`GCP_WORKLOAD_IDENTITY_PROVIDER` and `DIRECT_GKE_PROVISIONING_GCP_PROJECT_ID`.

Grant `id-token: write` through the direct GKE call chain only. The shared QA
workflow inherits this permission from its caller because the OIDC token
doesn't identify the intermediate GKE or infra wrapper on automatic runs.

[The GKE script](../../scripts/ci/gke.sh) uses a separate gcloud configuration
for cluster creation, Kubernetes authentication and teardown. Keep the
job preamble's credentials available for reporting.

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
