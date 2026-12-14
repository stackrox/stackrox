# Go-Defined Kubernetes Resources in Operator-Internal Helm Charts

Status: **exploration / approach notes**, not implemented yet.

This document covers two separate questions:

- **Builder input:** what the Go resource builders take as input. Typed Helm values (Approach A)
  or the CR (Approach B).
- **Transport:** how the Go-built objects get into the Helm release. Either through the values
  (`_generated_resources`, described with Approach A) or **through a generated chart file
  (preferred; see "Preferred transport" at the end)**. Wherever this document mentions
  `_generated_resources` or a values-transform hook, the preferred transport replaces it.
- **Testing:** how regressions are caught during the migration. **Preferred: crtest**, an
  operator-level test framework derived from helmtest (see "Preferred Testing Strategy: crtest").
  It replaces the helmtest hook discussions (`ValuesTransform`, `PrepareRender`) and phase 1 of
  Approach B.

The agreed plan is in the "Roadmap" section at the end.

## Context

The operator is the only supported way to install StackRox. The charts under `image/templates/helm/`
(~160 template files, ~13k lines) are now an internal implementation detail. The operator renders
them through our fork of `helm-operator-plugins`, after translating the `Central`/`SecuredCluster`
CRs into Helm values (`operator/internal/*/values/translation`).

Current pipeline:

```
typed CR ──translate──▶ untyped values ──Go text/template──▶ YAML ──post-renderers──▶ objects
```

The untyped values and text templating are where type safety is lost and most of the complexity
lives. Examples are the derived-values logic in `_init.tpl.htpl`, the `.htpl` meta-templating layer
(see `CHART_TEMPLATING.md`), and YAML indentation and quoting pitfalls.

## Goal

- Define Kubernetes resources as typed Go objects (`k8s.io/api/...`) and use plain Go for
  interpolation and control flow.
- **Keep helm-operator** and Helm release management: install, upgrade, 3-way diff, uninstall,
  hooks and release history.
- Migrate incrementally, with templated and Go-defined resources coexisting in the same release.

## Approach A: generate objects at the values stage (builders take typed values)

A dedicated Go package defines the resources. Each resource is a builder function. A registry
lists all builders, and a top-level function renders all of them. The results are converted to
unstructured maps and placed under the reserved values key `_generated_resources` before Helm
renders the chart. One generic template emits them:

```yaml
# templates/zz-generated.yaml
{{- range .Values._generated_resources }}
---
{{ toYaml . }}
{{- end }}
```

### Builder input: typed values (intermediate step)

Builders are functions of **typed Helm values**, not of the CR. This is a deliberate intermediate
step. The existing helmtest suites take Helm values as input, and they must keep working unchanged
so they can serve as regression tests for the migration (see Testing). Builders that take the CR
would make that impossible: values can't be converted back into a CR without losing information.
Mapping the CR to values stays in the operator's translator, which already does this.

A typed values struct (`Values`) mirrors the chart values. It grows one field at a time as
resources migrate and doubles as a schema for the values.

Sketch:

```go
// A builder returns zero or more objects. Returning none is the Go form of a template
// wrapped in {{ if }}.
type Builder func(v *Values, env RenderEnv) ([]runtime.Object, error)

var centralBuilders = map[string]Builder{ // keyed by stable ID
    "central-serviceaccount":  centralServiceAccount,
    "central-networkpolicy":   centralNetworkPolicy,
    "central-openshift-route": centralRoute, // returns nothing unless OpenShift
}
```

Builders must be **side-effect free and deterministic**. They run on every reconcile, and any
difference in output triggers a Helm upgrade. Cluster lookups (some translators currently query
the cluster) happen before rendering, and their results are passed in `RenderEnv`.

### One shared entry point

The operator and the helmtest harness both call the same function, so both flows go through
identical steps:

```go
// RenderGeneratedResources returns vals with _generated_resources populated.
func RenderGeneratedResources(ch *chart.Chart, vals chartutil.Values, env RenderEnv) (chartutil.Values, error)
```

1. **Merge in chart defaults** (`chartutil.CoalesceValues`). Helm merges `values.yaml` into the
   values before templates run, so Go must do the same. Otherwise builders and templates would
   see different values.
2. Parse the merged values into the typed `Values` struct.
3. Run all registered builders and write their output to `_generated_resources`.

Integration points:

- **Operator:** CR → translator → values → `RenderGeneratedResources`, added as the last enricher
  in `translation.WithEnrichment(...)` (`operator/internal/*/reconciler/reconciler.go`) →
  helm-operator.
- **Helmtests:** test values → `RenderGeneratedResources` → chart rendering → unchanged `expect`
  assertions.

### Later: CR-based builders

Once migration is complete and the chart is mostly a thin shell, builders could take the CR
directly, removing the values hop. That requires a different regression strategy, because the
helmtest inputs are values. Out of scope for now.

### Why this approach

- **Helm's model stays intact.** The objects come out of a regular template, so:
  - Helm hook annotations work. Hooks are sorted out *before* post-rendering, see below.
  - Helm's kind-based install ordering applies per document.
  - Existing post-renderers (overlays from `spec.overlays`, default labels, confighash) apply
    unchanged.
  - The chart remains the single description of the release.
- **Testable with the existing tooling.** The helmtest suites (`pkg/helm/charts/tests/*`) keep
  their inputs and expectations. Only the harness gains a pre-render step (see Testing).
- **No ownership handover.** Moving a resource from a template to Go keeps it in the same release
  manifest with the same kind, namespace and name. Helm sees an unchanged object, not a delete
  plus create.
- **Incremental e2e coverage.** Every intermediate state is a complete chart the operator can
  deploy, so the full e2e suite runs after every resource move, not just at the end.

### Complementary: Go-computed derived values

Builders run before Helm, so they can't see values that `_init.tpl.htpl` computes in template
logic. Each builder computes the derived values it needs in Go. The same Go code can publish
derived values under a reserved key (e.g. `._rox.derived`), so the remaining templates consume
them instead of recomputing them. This shrinks `_init.tpl.htpl` before any resource is migrated.

## Alternatives considered

| Stage / approach | Why not |
|---|---|
| **Post-renderer generator** (append Go-built objects in a `postrender.PostRenderer`, next to the overlay, label and confighash renderers in `operator/internal/reconciler/reconciler_factory.go`) | Hook manifests are sorted out before post-rendering, so generated objects can't be hooks, and our charts use hooks (`shared/internal/annotations/helm-hook_*.yaml`). Helmtest suites don't run post-renderers, so generated objects would be untested. The `Run(*bytes.Buffer)` interface has no context and no access to translated values, which would duplicate defaulting. The chart would no longer describe the release. Post-renderers are meant for transforming objects, not generating them. |
| **Build-time generation of templates from Go** (Go objects with placeholders that are rewritten to `{{ }}`, the idea behind helmify and kubebuilder's helm plugin) | The holes we most want type-checked stay untyped. Placeholders in non-string fields (replicas, booleans) are hacks. Only useful if the chart had to be a standalone artifact, and it doesn't any more. |
| **Chart construction at load time** (contribute templates programmatically) | Static. Per-CR variation would still need Helm templating. |
| **Custom template functions in Helm's engine** (e.g. `{{ stackroxObjects .Values \| toYaml }}`) | Not possible with stock Helm v3.22.2 (checked): the function map is fixed (`pkg/engine/funcs.go`, `initFunMap`), `engine.Engine` has no field for custom functions, and `action.renderResources` creates the engine internally. helmtest also renders through Helm's engine directly. Would need a Helm fork in addition to the helm-operator fork. |
| **Outside Helm** (pre-extensions or a separate controller using server-side apply) | Out of scope: we want these resources to stay part of the Helm release. |
| **Typed config languages** (CUE/Timoni, KCL, Pkl, Starlark/ytt, Jsonnet) | A second language and toolchain. Validation happens when the config is evaluated, not when Go compiles. Go already provides interpolation and control flow. |
| **Packages-as-code frameworks** (Yoke, cdk8s) | They replace Helm and operator lifecycle management, which we keep. cdk8s also needs a Node runtime. |

## Migration plan

1. **Scaffolding:** the resource package with its registry, the typed `Values` struct, `RenderEnv`
   (cluster flavour, image refs, versions, cluster lookup results), `RenderGeneratedResources`,
   the generic `zz-generated.yaml` template, the operator enricher, and the helmtest harness
   pre-render hook. With an empty registry, all helmtests must still pass unchanged.
2. **Leaf resources first:** ServiceAccounts, RBAC, NetworkPolicies, Services. Their templates are
   mostly static.
3. **ConfigMaps and Secrets next**, including hook resources.
4. **Deployments last.** They depend most on derived values.
5. **Shrink `_init.tpl.htpl` and the `.htpl` meta-templating** as consumers move to Go.

Per resource: delete the template, add a Go builder, extend `Values` as needed. The existing
helmtests must pass **without changing their inputs or expectations**.

## Testing

- **Helmtests are the main regression suite.** The suites under `pkg/helm/charts/tests/`
  (~5.8k lines of YAML) keep their values inputs and `expect` assertions unchanged. The harness
  must call `RenderGeneratedResources` between merging the values and rendering the chart. That
  requires a small hook in `github.com/stackrox/helmtest` (our own library; see below). A migration step is correct when the suites pass without touching the
  test files. Coverage gaps in a resource's existing tests should be closed *before* moving it.
- **Parity tests (optional, for workloads):** render the old template and the new builder for a
  matrix of values (OpenShift vs. vanilla Kubernetes, scanner on/off, exposure types, external
  DB, ...) and require semantically equal objects. Accidental field changes to workloads cause
  unplanned rollouts on every cluster.
- **Golden files:** serialize the generated objects to YAML, so rendered manifests stay
  reviewable in PR diffs.
- **Translator tests** (`operator/internal/*/values/translation`) keep covering the CR-to-values
  step.
- **E2E:** runs against every intermediate state.

## Caveats and open questions

- **Release Secret size (checked, not a blocker).** Helm puts no limit on `.Values` itself. The
  limit comes from release storage. The operator uses the fork's `DefaultSecretsStorageDriver`,
  i.e. Helm's standard Secrets driver: one Secret per revision, holding the whole release (chart
  files, user-supplied values in `Config`, rendered manifest) as JSON → gzip → base64. A Secret is
  limited to 1 MiB. Generated objects are stored twice (in `Config` and in the manifest), and the
  copies are too far apart for gzip to deduplicate. The stored chart files are estimated at ~175 KB
  per chart today and shrink as templates are deleted, so the extra copy should roughly offset the
  removed templates. Measure real releases before migrating large resources. Fallback if ever
  needed: the fork ships a chunked Secrets driver (`pkg/storage/chunked.go`), but switching drivers
  means migrating existing release Secrets.
- **Untyped hop:** objects go through `runtime.DefaultUnstructuredConverter` into
  `map[string]interface{}` and through Helm values coalescing. The reserved key must never
  appear in `values.yaml`, so that coalescing rules (e.g. a null value deleting a key) can't
  affect it. Guard this with tests.
- **List vs. map:** a map keyed by a stable ID (e.g. `central-networkpolicy`) gives deterministic
  output, because templates range over maps in sorted key order. It also lets templates
  reference specific generated objects. A list is simpler. To be decided during scaffolding.
- **Templates referencing generated objects:** referencing by name is fine. Content-derived
  checksums are already handled by the confighash post-renderer.
- **Confirmed (Helm v3.22.2):** hooks are excluded from post-rendering. In
  `pkg/action/action.go` `renderResources`, `releaseutil.SortManifests` splits hooks from regular
  manifests, and only the regular manifests are passed to `pr.Run`.
- **helmtest needs a hook (checked against v0.0.9, the version pinned in `go.mod`).** Our harness
  (`pkg/helm/charts/testutils/helmtest.go`) only passes a `framework.Target`, which has the fields
  `Chart`, `ReleaseOptions`, `Capabilities` and `SchemaRegistry`, and calls `suite.Run`.
  Everything per test happens inside the framework (`pkg/framework/runner.go`, `runner.Run`):
  merging the `values:` of all nested test scopes, applying `release:`/`capabilities:`/`server:`
  overrides, `chartutil.ToRenderValues`, then `engine.RenderWithClientProvider`. The harness
  never sees a test's values, so it can't pre-render. Wrapping the chart doesn't help either,
  because Helm's engine has no Go callback. Proposed change: an optional field such as
  `Target.ValuesTransform func(vals chartutil.Values, rel chartutil.ReleaseOptions,
  caps *chartutil.Capabilities) (chartutil.Values, error)`, called in `runner.Run` right before
  `ToRenderValues`. It receives the per-test release options and capabilities because the charts
  depend on them (`.Release.Namespace`, `.Capabilities.APIVersions`, `.Capabilities.KubeVersion`),
  and 33 test files simulate clusters through `visibleSchemas`/`availableSchemas`. The builders
  must derive `RenderEnv` from the same inputs. If builders ever need cluster lookups, the hook
  would also need the test's `server:` objects. (`operator/tests/chart` tests the operator's own
  deployment chart and isn't relevant here.)
- **Values coalescing parity:** `RenderGeneratedResources` must merge defaults exactly as Helm does
  at render time. In the operator flow this includes the `base-values.yaml` handling in
  `operator/internal/*/values/translation`. A test should compare the values Go sees with the
  values the templates see.
- **Consumers:** only the operator reconcilers and the helmtest harness render these charts
  (checked via `CentralServicesChartPrefix` / `SecuredClusterServicesChartPrefix` usage), so no
  other path ends up with a chart missing its Go resources.

---

# Alternative Approach B: CR-First

Status: **exploration**, an alternative to the approach above (called **Approach A** below:
builders take typed Helm values). Both approaches are kept in this document so they can be
compared.

## Idea

1. **Before anything else, convert the helmtest suites to CR inputs.** Test cases specify a
   `Central`/`SecuredCluster` CR instead of Helm values. The expectations stay the same and
   coverage is kept as far as possible.
2. **Then build the Go resource layer in the operator, taking the CR as input.** Builders are
   functions of the typed CR, which is the end state we want, with no intermediate typed-values
   layer.

## Phase 1: CR-driven helmtests

### Scope

| Suite | Test files | Test cases | Files with `expectError` |
|---|---|---|---|
| `pkg/helm/charts/tests/centralservices` | 41 | ~212 | 14 (both suites combined) |
| `pkg/helm/charts/tests/securedclusterservices` | 54 | ~349 | |

No existing test renders a CR through the translator and the chart. The translator tests in
`operator/internal/*/values/translation` only compare values.

### Test pipeline

Per test case, the harness reproduces the operator's render path:

```
CR (test YAML, merged across nested test scopes)
  → apply CRD defaults   (as the API server would; schemas from operator/config/crd/bases)
  → operator defaulting  (e.g. FeatureDefaultingExtension, which writes defaults it decides on)
  → translator           (operator/internal/*/values/translation, with a fake controller-runtime
                          client seeded with test objects)
  → enrichers            (proxy env, TLS profile, as wired in translation.WithEnrichment)
  → Helm chart render    (unchanged helmtest rendering)
  → [optional] operator post-renderers (overlays, labels, confighash)
  → expect: assertions   (unchanged)
```

Details:

- **CRD defaults must be applied explicitly.** In a real cluster the API server applies the
  OpenAPI `default:` markers before the operator sees the CR. Tests that skip this would see
  different values than production. The structural-schema defaulting code in
  `k8s.io/apiextensions-apiserver` can be used with the generated CRDs.
- **Cluster lookups need a fake client.** The translators read cluster state, e.g. PVCs (central),
  and Secrets and ConfigMaps (secured cluster). Test cases seed these objects, ideally through
  helmtest's existing `server: objects:` block, so a test declares its objects in one place.
- **Operator environment becomes test configuration.** Image overrides (`image_overrides.go`,
  `RELATED_IMAGE_*`), the proxy environment and the TLS profile come from the operator's
  environment, not the CR. The harness sets them with fixed test defaults, with per-test
  overrides where needed.
- **helmtest still needs a hook.** As in Approach A, helmtest assembles inputs per test case
  internally, so the CR→values step has to run inside the framework (see the `ValuesTransform`
  discussion above). Two ways to express it:
  - Reuse `values:` as the CR spec, so the hook interprets the merged map as a CR. No framework
    schema change, but the key name becomes misleading.
  - Add an explicit input key (e.g. `cr:` or `spec:`), merged across scopes like `values:`. This
    is clearer and lets both styles coexist during conversion, but needs a slightly bigger
    framework change.

  The second option is preferred because of the coexistence.

### Conversion process

Convert one test file at a time, keeping the old values-based file until its replacement
passes:

1. Rewrite each test case's values as a CR spec. **Keep the `expect:` blocks unchanged.**
2. Run the test, and classify any test case that can't be expressed or doesn't pass:

   | Class | Meaning | Action |
   |---|---|---|
   | **Direct** | Some CR produces equivalent values | Converted; expectations unchanged |
   | **Cluster state** | Values come from translator lookups | Seed fake client objects |
   | **Operator env** | Values come from the operator environment | Set in harness test config |
   | **Unreachable** | No CR can produce these values: legacy, manual-install or Helm-only paths | Drop the test case and record it. The chart path is dead under operator-only installs, so mark it for deletion in a separate PR |
   | **Validation moved** | `expectError` cases checking chart-side validation (`required`/`fail`) that CRD validation or the translator now enforce | Move to CRD/translator tests, or drop with justification |

3. Delete the old file in the same PR. A reviewable property of each conversion PR: **the
   `expect:` diff is empty**, and only inputs change.
4. Track coverage: test cases and assertions before and after per file, plus a list of dropped
   cases with their class and justification.

A useful first step is a **reachability analysis**: list all values keys used in the test
inputs and check which of them the translators and `base-values.yaml` can produce. This sizes
the "Unreachable" class before committing to the conversion.

### Value of phase 1 on its own

Even if phase 2 never happened:

- Tests exercise the real operator path, CR → translator → chart, which today is only covered
  piecewise (translator tests compare values, helmtests start from values).
- The "Unreachable" class identifies chart code paths that are dead now that the operator is the
  only installer. Deleting them simplifies the chart.

## Phase 2: Go builders with the CR as input

```go
type Builder func(c *platform.Central, env RenderEnv) ([]client.Object, error)
```

- **Transport into Helm is the same as in Approach A:** the builders run as the last translation
  enricher and place their output under `_generated_resources`, which the generic
  `zz-generated.yaml` template emits. The reasons for rejecting post-renderers and custom
  template functions apply unchanged (see the alternatives table above).
- **No further test harness changes.** The phase 1 pipeline already runs the translator and
  enrichers, so generated objects show up in the tests automatically.
- **Migration per resource** works as in Approach A: delete the template, add a builder, and the
  CR-based helmtests must pass with unchanged inputs and expectations.
- **`RenderEnv`** comes from cluster discovery in the operator and from helmtest's per-test
  release options and capabilities in the tests.
- **Derived values.** Remaining templates still compute derived values in `_init.tpl.htpl`. To
  avoid keeping two copies of the derivation logic, move it to the translator. The translator
  is Go with access to the CR, so it can serve both the builders (directly) and the remaining
  templates (by publishing values).

### End state

Once all resources are migrated, the chart is an empty shell. The tests already take CRs, so
they survive replacing the values layer, and later Helm itself, without being rewritten.

## Comparison

| | Approach A (typed values) | Approach B (CR-first) |
|---|---|---|
| Builder input | Typed Helm values (intermediate) | Typed CR (end state) |
| Up-front work before the first migrated resource | Small: `ValuesTransform` hook and scaffolding | Large: convert ~560 test cases |
| Test inputs during migration | Unchanged | Changed once, in phase 1. Expectations stay unchanged |
| Regression proof for each migrated resource | Unchanged helmtests | Unchanged (CR-based) helmtests |
| Regression proof for the test conversion itself | Not needed | Per-file conversion PRs with an empty `expect:` diff; coverage tracking |
| Throwaway work | Typed `Values` struct; tests on values must be redone if builders later move to the CR | Little. Values handling in the harness goes away with the values layer |
| Test pipeline | Chart only | Full operator path: CRD defaults, defaulting, translator, enrichers, chart |
| Test failure localization | Easier, because fewer layers | Harder, because the translator is in the loop |
| Coverage of values not reachable from a CR | Kept (but tests dead code) | Dropped deliberately; identifies dead chart code |
| helmtest changes | Values-transform hook | Hook plus CR input key (slightly larger) |

## Open questions (Approach B)

- **Reachability:** how large is the "Unreachable" class? Run the reachability analysis first.
- **Post-renderers in the pipeline?** Including overlays, labels and confighash makes the tests
  match production more closely, but changes what existing expectations see (e.g. extra labels).
  Possibly start without them and add them later.
- **Operator defaulting in tests:** which pre-extensions (beyond `FeatureDefaultingExtension`)
  affect translation and must run in the test pipeline? Examples are generated passwords, TLS
  secrets and PVC reconciliation, which translator lookups depend on.
- **Shared test fixtures:** each `SecuredCluster` test needs consistent cluster state (e.g. the
  secrets the translator reads). A shared base fixture at the suite level, as with the
  suite-level `values:` today, keeps test cases short.

---

# Preferred Transport: Generated Chart File

Status: **preferred** over passing objects through `.Values._generated_resources`. Applies to
both Approach A and Approach B.

## Idea

On every reconcile, Helm gets two inputs: the chart, loaded once at operator startup, and the
values, computed from the CR. Instead of passing Go-built objects in through the values, the
operator passes them in through the **chart**. It hands Helm a per-reconcile copy of the chart
with one extra file containing the serialized objects:

```
values transport:  Helm( chart                       , values + objects )
chart transport:   Helm( chart + generated objects file , values           )
```

The chart source contains one fixed template that prints that file:

```yaml
# templates/zz-generated.yaml
{{ .Files.Get "generated/objects.yaml" }}
```

The objects are added as a plain chart file (`chart.Files`), not as a template, because
`.Files.Get` returns the content without template processing. A literal `{{` in, for example,
ConfigMap data would otherwise be interpreted by the template engine. If the file is missing,
`.Files.Get` returns an empty string and the template renders nothing.

Helm still does the rendering, and the objects come out of a template. So hooks, install
ordering, post-renderers (overlays, labels, confighash), the dry-run diff and drift
reconciliation work unchanged. This is different from the rejected post-renderer approach,
which would change already-rendered output.

## Where it plugs in

Rendering path in the operator, as of the pinned fork commit `6f1985043d0d` of
`github.com/stackrox/helm-operator`:

1. **Startup:** `operator/internal/reconciler/reconciler_factory.go` builds the reconciler with
   `reconciler.WithChart(*chart)`. It also builds the action client getter (with the
   post-renderers) and passes it in with `reconciler.WithActionClientGetter(...)`.
2. **Each reconcile** (fork, `pkg/reconciler/reconciler.go`):
   1. `actionClientGetter.ActionClientFor(ctx, obj)` returns an action client for this CR.
   2. Pre-extensions run and modify `obj` in place.
   3. `getValues` runs the translator, then `chartutil.CoalesceValues(r.chrt, vals)`.
   4. A server-side dry-run `Upgrade(..., r.chrt, vals)` decides whether an upgrade is needed.
   5. `Install(..., r.chrt, vals)` or `Upgrade(..., r.chrt, vals)` runs.
3. The fork's action client runs Helm's `action.Install`/`action.Upgrade`, including the
   post-renderers. Helm's `renderResources` renders the templates.

The chart is an argument to every `Install`/`Upgrade` call, and the operator constructs the
action client getter itself. So **no fork change is needed**. The operator wraps the getter,
and the wrapper's `Install`/`Upgrade` add the generated file before passing the call on:

```go
type generatingClient struct {
    helmclient.ActionInterface                   // Get, History, Uninstall, Reconcile, MarkFailed pass through
    obj *unstructured.Unstructured               // the same pointer the pre-extensions modify
}

func (c generatingClient) Upgrade(name, ns string, chrt *chart.Chart, vals map[string]interface{}, opts ...helmclient.UpgradeOption) (*release.Release, error) {
    objs, err := generated.Render(c.obj, env)    // typed CR → []client.Object
    if err != nil {
        return nil, err
    }
    return c.ActionInterface.Upgrade(name, ns, withGeneratedFile(chrt, objs), vals, opts...)
}
// Install: the same.
```

## Requirements

- **Never modify the shared chart.** Several CRs can be reconciled concurrently, and all of them
  share the chart loaded at startup. `withGeneratedFile` makes a shallow copy of `chart.Chart`
  with a new `Files` slice.
- **Deterministic output.** Serialize objects in a stable order (e.g. sorted by stable builder
  ID), and use deterministic YAML. Any change in the output triggers an upgrade.
- **Same objects in the dry run and the real call.** Both go through `Upgrade`, so both go
  through the wrapper. Builders must be deterministic so the two match.
- **Builder errors** surface as `Install`/`Upgrade` errors and therefore as release-failed
  conditions on the CR, like template rendering errors today.

## Trade-offs compared to the values transport

- **No untyped values hop.** Objects don't pass through `map[string]interface{}` or values
  merging, and the values stay as they are.
- **Fits CR-based builders (Approach B):** the wrapper has the typed CR. It also has the final
  values (`vals`), if values-based builders (Approach A) are used instead.
- **Same storage cost.** Helm stores the chart in every release revision, so the objects are
  stored twice, in the chart files and in the manifest. See the release Secret size caveat above.
- **Implicit ordering dependency.** The wrapper relies on the pre-extensions having modified the
  same `obj` before `Install`/`Upgrade` is called. That's true today but isn't a documented
  contract. Cleaner follow-up: a small fork option such as
  `reconciler.WithChartProvider(func(ctx, obj, vals) (*chart.Chart, error))`. It would replace
  the three uses of `r.chrt` (dry-run upgrade, install, upgrade) and make the per-reconcile chart
  explicit. Prototype with the operator-side wrapper first, and move to the fork option if the
  approach holds up.

## helmtest

helmtest takes the chart once per suite (`Target.Chart`) and renders it per test case inside
`runner.Run`. The test harness therefore needs a per-test hook that can return a modified chart.
In Approach B it also has to return the values computed from the CR. Instead of
`ValuesTransform`, the hook would be something like:

```go
PrepareRender func(ch *chart.Chart, vals chartutil.Values, rel chartutil.ReleaseOptions,
    caps *chartutil.Capabilities) (*chart.Chart, chartutil.Values, error)
```

`runner.Run` would use the returned chart for both `chartutil.ToRenderValues` and
`engine.RenderWithClientProvider`. Error handling for `expectError` tests works as described for
`ValuesTransform`. The generated objects all appear in the rendered file
`templates/zz-generated.yaml`, which helmtest already parses as multi-document YAML, so the
`expect:` assertions see them like any other object.

---

# Preferred Testing Strategy: crtest

Status: **preferred**. Replaces the helmtest hook discussions above (`ValuesTransform`,
`PrepareRender`) and the helmtest-based phase 1 of Approach B.

## Reframing

Now that the operator is the only installer, the chart is an implementation detail. What should
be tested is the operator as a function:

```
(CR, operator environment, existing cluster state)  →  set of Kubernetes objects (or an error)
```

Helm, templates, values and Go builders all live inside that box. Whether a resource comes from
a template or a Go builder is invisible to the tests. That is exactly the property a regression
suite needs while resources move from templates to Go.

**crtest** is an operator-level test framework derived from helmtest. It keeps helmtest's
inner workings (test hierarchies, `defs:`, jq `expect:` predicates, the world model) and
replaces the Helm-specific input and rendering parts with CR-based inputs and a pluggable
renderer.

## What carries over from helmtest

helmtest (v0.0.9) is about 1.5k lines of non-test code. The Helm-specific parts are
concentrated in `pkg/framework/runner.go` and in a few spec fields.

| Keep | Replace |
|---|---|
| Loader, test hierarchy, merging inputs across nested scopes (`test.go`, `loader.go`) | `values:`, `set:`, `release:`, `capabilities:`, `server:` in the test spec (`spec.go`) |
| `defs:`, jq parser/compiler, `expect:` evaluation, `expectError` | The rendering in `runner.go` (`chartutil.ToRenderValues`, `engine.RenderWithClientProvider`) |
| The world shape: objects grouped by kind (`.deployments["central"]`), `.objects`, `.error` | `.helm` (render values) and `.notes` in the world |
| Schema validation of output objects | |

Keeping the world shape means existing `expect:` blocks carry over unchanged during conversion,
and only inputs are rewritten.

## Test format (sketch)

```yaml
defs: |
  def container(obj; name): obj.spec.template.spec.containers[] | select(.name == name);
cr:                        # CR fragment, merged down the hierarchy like `values:` today
  spec:
    central:
      exposure: {route: {enabled: true}}
cluster:                   # replaces release/capabilities/server
  namespace: stackrox
  kubeVersion: v1.31
  openshift: true          # or explicit API groups
  objects: [...]           # existing state: Secrets, PVCs, ConfigMaps the operator reads
env:                       # operator environment: image overrides, proxy, TLS profile
  proxy: {...}
tests:
- name: route on OpenShift
  expect: |
    .routes["central"] | assertThat(. != null)
```

## Renderer interface

crtest has no dependency on Helm or on operator internals. It calls a renderer:

```go
type Renderer interface {
    Render(ctx context.Context, in Input) (Output, error)
}

type Input struct {
    CR      *unstructured.Unstructured
    Env     Env
    Cluster Cluster
}

type Output struct {
    Objects []unstructured.Unstructured // everything the operator would create
    CR      *unstructured.Unstructured  // after defaulting, incl. status/conditions
}
```

The world additionally exposes the defaulted CR (and its status), so tests can assert on
conditions.

## Operator-side renderer

This is the hard part. The renderer must do exactly what a reconcile does, but return the
objects instead of applying them. **It must not be a test-only reimplementation**, or tests and
production will drift apart.

- **One wiring function, shared by the reconciler factory and the renderer.** It builds the
  translator chain, enrichers, chart, post-renderers and the generated-file chart transport.
  Today this setup is spread across `operator/internal/reconciler/reconciler_factory.go` and
  `operator/internal/*/reconciler/reconciler.go`.
- **Render steps:**
  1. Apply CRD defaults (structural-schema defaulting from `k8s.io/apiextensions-apiserver`,
     schemas from `operator/config/crd/bases`) and validate the CR against the CRD schema.
  2. Run the pre-extensions against a fake client seeded with `cluster.objects`.
  3. Translate (translator plus enrichers).
  4. Run a Helm client-side dry run with the per-reconcile chart, including the generated
     objects file.
  5. Run the post-renderers (overlays, labels, confighash).
- **The output includes objects created by extensions** (TLS secrets, passwords, PVCs), collected
  from the fake client. They are part of the operator's output, and helmtest can't see them
  today. Generated contents like certificates and passwords can only be checked for existence
  and shape.
- **CR inputs are validated against the CRD schema.** This catches typos in test inputs, which
  values-based helmtests never could.

Alternative: run the real reconciler against envtest (a real API server). That gives full
fidelity, including CRD defaulting and CEL validation, but costs seconds per test case across
~560 cases. It may suit a small smoke suite, but not the main one.

## Location

crtest lives in the stackrox repo, e.g. as a package under `operator/`, with helmtest's core
copied in. It can be extracted into its own module later. Once conversion is done, helmtest has
no remaining use here, so refactoring helmtest into a shared core is not planned.

## Converting the existing helmtests

Scope: 95 files, ~560 test cases (`pkg/helm/charts/tests/{centralservices,securedclusterservices}`).
Convert one file at a time, with helmtest and crtest suites running side by side:

1. Rewrite the test inputs as CR fragments, `cluster:` and `env:`. **Keep `expect:` unchanged.**
2. Classify test cases that can't be converted or don't pass:

   | Class | Meaning | Action |
   |---|---|---|
   | **Direct** | Some CR produces the same output | Converted; expectations unchanged |
   | **Cluster state** | Output depends on translator or extension lookups | Add `cluster.objects` |
   | **Operator env** | Output depends on the operator environment | Add `env:` |
   | **Unreachable** | No CR can produce these values: legacy, manual-install or Helm-only paths | Drop and record. The chart path is dead under operator-only installs, so mark it for deletion in a separate PR |
   | **Validation moved** | `expectError` cases for chart-side validation (`required`/`fail`) now enforced by CRD validation or the translator | Rewrite the `.error` expectations against the new messages, or drop with justification |

3. Delete the old helmtest file in the same PR. Each conversion PR should show an **empty
   `expect:` diff**, except for "Validation moved" cases.
4. Track coverage per file: test cases and assertions before and after, plus a list of dropped
   cases with class and justification.

A useful first step is a **reachability analysis**: check which values keys used in test inputs
the translators and `base-values.yaml` can produce at all. This sizes the "Unreachable" class.

## Open questions (crtest)

- **Upgrade scenarios:** helmtest has `release: isUpgrade`. The operator equivalent is "existing
  cluster state plus a changed CR", which `cluster.objects` may cover.
- **Several CRs in one test,** e.g. `Central` and `SecuredCluster` in the same namespace. Is one CR
  kind per suite enough?
- **CEL validation rules** (`x-kubernetes-validations`) in the CRDs are not evaluated by a fake
  client. Use the apiextensions validation library, or accept the gap.
- **Post-renderers in the pipeline** change what existing expectations see (e.g. default labels).
  Check during the first conversions whether any expectations break because of that.

---

# Roadmap

1. **Build crtest** in the stackrox repo, based on helmtest's core, with the renderer interface
   (could be extracted later).
2. **Build the shared rendering flow in the operator.** Restructure the reconciler wiring so the
   reconciler and the crtest renderer use the exact same rendering flow: CRD defaulting,
   extensions, translation, chart, post-renderers. This step is required, not optional, and it
   comes *before* the conversion. Converted tests are only a valid regression baseline if they
   run the production rendering flow. Converting against a test-only renderer first would mean
   validating the conversion against something that may already diverge, and redoing that
   validation later.
3. **Convert the existing helmtests to crtest**, file by file, with an empty `expect:` diff and
   coverage tracking. Delete chart paths that turn out to be unreachable.
4. **Move a first resource from a Helm template to Go:** CR-based builder, generated-file chart
   transport. Expectation: the crtest suite passes without changes.
5. **Continue resource by resource** until the chart templates are empty apart from the generic
   `zz-generated.yaml`, and the `.htpl` meta-templating and `_init.tpl.htpl` logic are gone.

End state: the operator still uses helm-operator for release management (install, upgrade,
diff, uninstall, hooks, history). The resources are no longer produced by Helm templates. They
come from Go functions of the CR and reach Helm through the generated chart file.
