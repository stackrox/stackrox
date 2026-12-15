# Prow retest

This is a utility tool to trigger re-runs of Prow (periodic and postsubmit) jobs, because it is not possible through the Prow UI.

## Prerequisites

The `oc` CLI must be installed and available on your `PATH`.

## Usage

Retest a specific job run by its Prow view URL — the job name, execution type and refs are derived from the run's `prowjob.json` artifact:

```
go run -C tools/prow-retest . --job-url https://prow.ci.openshift.org/view/gs/test-platform-results-public/logs/<job name>/<build ID>
```

Periodic jobs are triggered without refs; presubmit jobs are rejected with an error (use `/retest` comments instead).

Alternatively, specify the job manually (postsubmit only):

```
go run -C tools/prow-retest . \
--job-name <job name> \
--base-ref <branch name> \
--base-sha <40-digit SHA>
```

Optionally, you can provide `--org` (default: `stackrox`) and --repo (default: `stackrox`) arguments.

## Authentication

The tool fetches a fresh auth token via `oc whoami -t` on every run. The kubeconfig used for the `oc` commands is determined in order of preference:

1. the `KUBECONFIG` environment variable, if set
2. the `--kubeconfig <path>` flag
3. if neither is set: the tool prompts you to login to the app.ci cluster (a browser opens for the RHSSO login) and stores the session in a temporary kubeconfig, which is removed after the token has been fetched

Relative `--kubeconfig` paths are resolved against the directory the tool is invoked from (relevant when using `go run -C`).

To log in to the cluster manually — e.g. to reuse an existing session with options 1 or 2 — run:

```
oc login --server=https://api.master.ci.devcluster.openshift.com:6443 --web
```

## Testing

The tool implements a small test suite to tie down the Gateway API contract.

## References

- [Triggering ProwJobs via the REST](https://docs.ci.openshift.org/how-tos/triggering-prowjobs-via-rest/)
- [gangway.proto](https://github.com/kubernetes-sigs/prow/blob/main/pkg/gangway/gangway.proto)

## Next features

- integration with `./tools/retest` and allow more automated retesting.

### Retesting presubmit jobs

Presubmit jobs are intentionally out of scope. They run against open PRs and should
be retriggered via GitHub comments handled by the Prow trigger plugin, e.g.
`/retest` (all failed/not-yet-run jobs), `/retest-required` (required jobs only) or
`/test <job name>` (a single job). The Gangway REST API technically supports
presubmits (`job_execution_type: "3"`), but requires the `pulls` array in `refs`
and is explicitly discouraged for this use case. For merged PRs, rerunning the
postsubmit (this tool) is the equivalent.

Sources:

- [Triggering ProwJobs via the REST](https://docs.ci.openshift.org/how-tos/triggering-prowjobs-via-rest/)
- [Retester](https://docs.ci.openshift.org/architecture/retester/)
- [gangway.proto](https://github.com/kubernetes-sigs/prow/blob/main/pkg/gangway/gangway.proto)
- [Prow trigger plugin](https://github.com/kubernetes-sigs/prow/blob/main/pkg/plugins/trigger/generic-comment.go)
