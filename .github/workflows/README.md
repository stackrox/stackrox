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

## Red Hat signing key alerts

`signing-key-monitor.yaml` checks two independent signals every six hours:

- **Publication:** A diff shows changes to Red Hat's [Product Signing Keys](https://access.redhat.com/security/team/key) page. The reviewed text includes release keys, notices, and download links. RPM-only changes can also appear. The check also downloads each bundled key from its reviewed Red Hat URL and compares SHA-256 fingerprints.
- **Use:** Skopeo verifies the current public `ubi9/ubi-micro:latest` Linux/amd64 digest with a key from `pkg/signatures/bundle.json`. A verification failure can also mean a missing signature or a registry outage. This sample does not cover every Red Hat image or detect an additional signer while a trusted signature still verifies.

When scanner on-call receives an alert:

1. Read the diff or verification error in the workflow run. Confirm whether Red Hat has announced a new **container** signer or explicitly revoked one. Disappearance alone does not establish revocation.
2. Confirm a new key's SHA-256 fingerprint against Red Hat Product Security before proposing a bundle change. For a PEM public key, use `openssl pkey -pubin -in key.pem -outform DER | sha256sum`. Retain still-trusted keys during an overlap. Escalate a confirmed revocation of the last trusted key: Central rejects empty bundles.
3. After reviewing the publication, regenerate the inventory from the repository root and inspect the diff:

   ```bash
   set -o pipefail
   inventory=$(mktemp)
   curl -fsSL --proto '=https' https://access.redhat.com/security/team/key |
     python3 .github/workflows/scripts/redhat-key-inventory.py > "$inventory" &&
     cp "$inventory" .github/static/redhat-key-inventory.txt
   ```

   Include the inventory and any required `pkg/signatures/bundle.json` change in a reviewed PR. When keys change, update the source URLs in `scripts/check-redhat-key-downloads.sh` under this directory. Merging a bundle change to `master` triggers `signing-key-bundle-update.yaml`, which validates and publishes it to GCS.
