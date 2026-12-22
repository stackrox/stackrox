# Conversion from helmtest

These crtest suites were converted from the helmtest suites in
`pkg/helm/charts/tests/centralservices/testdata/helmtest`. Inputs were rewritten from Helm values to CR fields
and cluster settings. Expectations were kept unchanged, except where listed below. This file records every
deviation, so that coverage changes are reviewable.

## Converted files

| File | Leaf cases (helmtest → crtest) | Notes |
|---|---|---|
| `central-worker.test.yaml` | 2 → 2 | `network.enableNetworkPolicies` → `spec.network.policies: Enabled` |
| `default-labels.test.yaml` | 2 → 2 | |
| `host-aliases.test.yaml` | 7 → 7 | |
| `injected-cabundle-cm.test.yaml` | 3 → 3 | `server` → `cluster` |
| `istio-sidecar-inject.test.yaml` | 1 → 1 | Scanner V4 is enabled by default in the operator |
| `node-selector.test.yaml` | 5 → 3 | 2 dropped, see below |
| `persistence.test.yaml` | 3 → 2 | 1 dropped, see below |
| `psp-autosense.test.yaml` | 2 → 2 | `meta.apiServer.overrideAPIResources` → `cluster.apiVersions` |
| `resources.test.yaml` | 2 → 2 | |
| `signing-key-bundle.test.yaml` | 2 → 2 | |
| `telemetry.test.yaml` | 3 → 3 | 1 expectation changed, see below |
| `tls-generates.test.yaml` | 1 → 1 | Expectations changed, see below |
| `tolerations.test.yaml` | 4 → 3 | 1 dropped, see below |

## Dropped cases

| File | Case | Reason |
|---|---|---|
| `tolerations.test.yaml` | with empty string settings | Unreachable: CR tolerations are a typed list. |
| `node-selector.test.yaml` | with empty string settings | Unreachable: CR node selectors are a typed map. |
| `node-selector.test.yaml` | with populated settings / via strings | Unreachable: CR node selectors are a typed map. |
| `persistence.test.yaml` | Should create stackrox-gke-ssd StorageClass when it is referenced | Unreachable: the operator creates PVCs in a pre-extension and never lets the chart create the `stackrox-gke-ssd` StorageClass. The chart's StorageClass handling is a candidate for deletion. |

## Changed expectations

| File | Case | Reason |
|---|---|---|
| `telemetry.test.yaml` | default | The chart configures no key by default, but the operator disables telemetry in development builds (`DISABLED` key, see `isTelemetryEnabled`). |
| `tls-generates.test.yaml` | central should generate certificates | The operator generates certificates in a pre-extension and stores them in `data`; the original assertions on `stringData` would hold vacuously. |

## Weak assertions carried over

- `tolerations.test.yaml`, `node-selector.test.yaml` ("with empty dict settings"): `length == 0` also holds for
  `null` in jq, so these cases do not distinguish an empty list/map from an absent one.
