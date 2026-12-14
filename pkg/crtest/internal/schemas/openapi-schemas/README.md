## Schema sources

These schemas were copied from helmtest v0.0.9. Schemas not used by any test suite were dropped.

- OpenShift 4.12 and 4.18 schema source:
  - Install openshift
  - `oc get --raw /openapi/v2 | jq --sort-keys 'del(.parameters, .paths[], .security, .securityDefinitions)'  > openshift-${version}.json`
  - You might need to pipe the `oc` output through `sed -Ee 's/(Authorization: Bearer sha256)~[^ ]*/\1~REDACTED/;'` to satisfy
    checks against credential leaking, because the in-line documentation might contain example tokens.
  - Update the `.info` in the resulting file
  - `gzip -9 openshift-${version}.json`

## Adhoc generation

If there are no JSON schemas available the CRD can be used to fill the
gap. e.g. see com.coreos.json.gz, the definition can be largely derived from:

```
oc get crd servicemonitors.monitoring.coreos.com -o json | jq '.spec.versions[0].schema.openAPIV3Schema'
```

with an addition of a "x-kubernetes-group-version-kind" to map to the API ref:

```
"x-kubernetes-group-version-kind": [
  {
    "group": "monitoring.coreos.com",
    "kind": "ServiceMonitor",
    "version": "v1"
  }
]
```
