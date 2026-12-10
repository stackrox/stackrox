# Changing StackRox Helm charts

## Helm Template Coding Style Guidelines

### Whitespace Elimination

Given that the sole purpose of the Helm templating is to render out Kubernetes manifests in YAML format,
it is critical that the rendering process does not mangle with whitespace indentation in an undesired manner.

Helm templating -- just like the underlying Go templating engine -- supports different mechanisms for
whitespace trimming, see [Go templating docs](https://pkg.go.dev/text/template#hdr-Text_and_spaces) for more information on this.

For our Helm charts we have settled on the following coding style:

For in-line interpolation we usually do not require any whitespace trimming. For example, we can write the templating code as follows:
```
metadata:
  namespace: {{ ._rox._namespace }}
```
```
      env:
        - name: ROX_OFFLINE_MODE
          value: {{ ._rox.env.offlineMode | quote }}
```

For line-based flow-control we use the left hand side whitespace trimming (`{{- ... }}`) exclusively. For example:
```
        {{- if ._rox.central.telemetry.storage.endpoint }}
        - name: ROX_TELEMETRY_ENDPOINT
          value: {{ ._rox.central.telemetry.storage.endpoint | quote }}
        {{- end }}
```
```
imagePullSecrets:
{{- range $secretName := ._rox.imagePullSecrets._names }}
- name: {{ quote $secretName }}
{{- end }}
```
This style provides consistency for the templating syntax and it enables us to indent the templating directives
without having any extra whitespace ending up in the rendered output or semantically required whitespace being silently removed.

## Add new values field to StackRox Helm Chart

This section describes how to add a new field to the Helm values, with unit tests.

[Small reference implementation](https://github.com/stackrox/stackrox/commit/98cc6bcd16f6d27170ab190d21e0ce8b835132b4) for the simple clusterLabels field.

## Breaking changes

The charts are no longer installed by users directly; the operator is the only supported installation
method. The public API is the `Central` / `SecuredCluster` custom resources, and Helm values are an internal
interface between the operator's CR-to-values translation and the charts (both ship in the same image).

* Backward compatibility requirements apply to the CRDs (see [operator/EXTENDING_CRDS.md](../../operator/EXTENDING_CRDS.md)), not to the Helm values
* When changing a values field, update the operator translation code in the same change
* Defaults can change when the change is not going to break things

### Notes / Tips

- Look at the [README](README.md) to see how to work with the Helm charts
- `.htpl` files are meta-templates, rendered whenever a Helm chart is instantiated (e.g. by the operator or in chart tests)

### Add a field to CentralServices or SecuredCluster chart:

This section describes how to add a simple field to a StackRox Helm chart and read it in the templates, and later add a unit test.

Suppose we add a field `clusterDescription` to the `SecuredClusterServices` chart and want to write it to as a label to the sensor deployment.

1. Locate the Helm chart you want to extend under `image/templates/helm/stackrox-secured-cluster`
1. Add the field `clusterDescription` to the `internal/config-shape.yaml` at the root level
1. The value is directly translated into the `._rox` variable which happens in the `stackrox-secured-clusters/templates/init.tpl.htpl`
1. If appropriate, add a default value in `internal/defaults.yaml.htpl`
1. The `stackrox-secured-clusters/templates` directory contains the later rendered templates
1. To read the value now add it to the Sensor deployment in `sensor.yaml.htpl`

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: sensor
  namespace: {{ ._rox._namespace }}
  labels:
    {{- include "srox.labels" (list . "deployment" "sensor") | nindent 4 }}
    app: sensor
    auto-upgrade.stackrox.io/component: "sensor"
    stackrox.io/description: "{{ ._rox.clusterDescription }}"
```

### Add a cluster config field:

Making a change that affects the Secured Cluster chart's cluster configuration (which is persisted in
Central and displayed in the UI) is more complex because the Helm Cluster
configuration is tracked in Central and needs adjustments to its conversion
logic.

1. Locate the Helm chart you want to extend under `image/templates/helm/stackrox-secured-cluster`
1. Add the desired field to the `config-shape.yaml.tpl` and add the type as a comment
1. Add the field to the `proto/storage/cluster.proto:CompleteClusterConfig` message, this is later used to keep track of the Helm configuration
1. Add the config field to the `image/templates/helm/stackrox-secured-cluster/internal/cluster-config.yaml.tpl` file. This is later rendered and mounted as a file from the [helm-cluster-config secret](helm/stackrox-secured-cluster/templates/cluster-config.yaml) into Sensor.
1. Add the conversion logic from the Helm config to a Cluster proto in `central/cluster/datastore/datastore_impl.go:configureFromHelmConfig()`. This conversion updates or creates the cluster to the returned `Cluster` proto.
   The conversion takes in the data read from Sensor from its `helm-cluster-config` secret
1. Regenerate `proto-srcs` and recompile central and sensor and deploy them. (You may want to mount binaries into pods directly with `./dev-tools/enable-hotreload.sh <component>`
   Add documentation to either the `public-values.yaml` or the `private-values.yaml`
1. Expose the field in the `SecuredCluster` CRD and map it to the Helm value in the operator translation
   (see [operator/EXTENDING_CRDS.md](../../operator/EXTENDING_CRDS.md)).
1. After redeployment test if your field is applied to the Cluster config in Centrals Cluster Config UI.
   You can redeploy the SecuredCluster with roxie (see [deploy/AGENTS.md](../../deploy/AGENTS.md)), setting the new
   field via `securedCluster.spec` in the roxie config, e.g.:

```yaml
securedCluster:
  spec:
    clusterLabels:
      value1: my-value1
```
