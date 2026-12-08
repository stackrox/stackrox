# Prow retest

This is a utility tool to trigger re-runs of Prow (periodic and postsubmit) jobs, because it is not possible through the Prow UI.

## Usage

In this directory, run the CLI:

```
go run . \
--job-name <job name> \
--base-ref <branch name> \
--base-sha <40-digit SHA>
```

The tool will prompt you to login to the app.ci cluster. A browser will open for you to complete the login with your RHSSO. The auth token is then obtained automatically via `oc whoami -t`.
Optionally, you can provide `--org` (default: `stackrox`) and --repo (default: `stackrox`) arguments.

## Testing

The tool implements a small test suite to tie down the Gateway API contract.

## References

- [Triggering ProwJobs via the REST](https://docs.ci.openshift.org/how-tos/triggering-prowjobs-via-rest/)
- [gangway.proto](https://github.com/kubernetes-sigs/prow/blob/main/pkg/gangway/gangway.proto)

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
