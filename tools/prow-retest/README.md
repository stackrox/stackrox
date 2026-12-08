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
