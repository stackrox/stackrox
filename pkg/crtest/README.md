# crtest

`crtest` is a declarative test framework for operators: tests specify a custom resource (CR) and the cluster it is
reconciled in, and make assertions about the Kubernetes objects that would be created for it.

It is a fork of [helmtest](https://github.com/stackrox/helmtest) (v0.0.9, Apache License 2.0). It keeps
helmtest's test hierarchy, `defs`, `jq`-based `expect` predicates, world model, and schema validation, but replaces
Helm chart values and rendering with CR inputs and a pluggable `Renderer`. How objects are produced (Helm charts,
Go code, ...) is an implementation detail of the renderer.

The operator's renderer, which runs the production reconciliation flow offline, is in
`operator/internal/render`.

## Running a suite

```go
suite, err := crtest.NewLoader("testdata/crtest").LoadSuite()
require.NoError(t, err)
suite.Run(t, &crtest.Target{Renderer: myRenderer})
```

A suite is a directory with an optional `suite.yaml` and any number of `*.test.yaml` files. Each file is a test
whose nested `tests` form a hierarchy; leaf tests are run in parallel.

## Test format

```yaml
defs: |                       # jq function definitions, available in this test and all nested tests
  def container(obj; name): obj.spec.template.spec.containers[] | select(.name == name);
cr:                           # CR fragment; fragments are merged down the hierarchy
  apiVersion: platform.stackrox.io/v1alpha1
  kind: Central
  metadata:
    name: stackrox-central-services
set:                          # individual CR fields by dot-separated path; applied on top of `cr`
  spec.central.telemetry.enabled: false
env:                          # environment of the system under test, interpreted by the renderer
  proxyEnv:
    HTTPS_PROXY: http://proxy:3128
cluster:
  namespace: stackrox         # namespace of the CR, unless it has one (default: stackrox)
  kubeVersion: v1.31.0
  visibleSchemas:             # schemas available and discoverable in the cluster (API versions)
  - openshift-4.18
  availableSchemas: []        # schemas available, but not discoverable
  apiVersions: []             # discoverable API versions, replacing those of the visible schemas
  objects: []                 # objects that exist before the CR is reconciled
  noInherit: false            # do not inherit schemas and objects from enclosing scopes
expectError: false            # whether rendering is expected to fail
expect: |                     # jq predicates, one per line (see helmtest's documentation)
  .deployments.central | assertThat(. != null)
tests: []                     # nested tests
```

`cr` and `env` are deep-merged from the suite down to the leaf test: maps are merged, other values are replaced,
and `null` removes a field. Rendered objects must pass validation against the available schemas (the visible
ones are always available); the built-in schemas are in `internal/schemas/openapi-schemas`.

## World model

The input of every predicate is a JSON object with:

- `objects`: all rendered objects.
- For each kind, a field named after its lowercase plural (e.g., `deployments`, `networkpolicys`), mapping object
  names to objects. Object names must be unique per kind.
- `cr`: the CR after rendering (e.g., with status), if the renderer provides it.
- `error`, `errorRaw`: the rendering error, normalized and raw, if `expectError` is set.

All jq functions as well as helmtest's additional functions (`assertThat`, `assumeThat`, `assertNotExist`,
`fromyaml`, `toyaml`, `print`) are available.

## Differences from helmtest

| helmtest | crtest |
|---|---|
| `values`, `set` (Helm values) | `cr`, `set` (CR fields), `env` |
| `release`, `capabilities`, `server` | `cluster` |
| Renders a Helm chart | Calls a `Renderer` |
| World: `helm`, `notes`, `notesRaw` | World: `cr` |
