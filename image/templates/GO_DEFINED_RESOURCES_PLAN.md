# Plan: Go-Defined Resources for the Operator

Status: **preliminary**. Background, alternatives and verified details are in
[`GO_DEFINED_RESOURCES.md`](GO_DEFINED_RESOURCES.md).

## Goal

The operator is the only supported installer, so the Helm charts in `image/templates/helm/`
are an implementation detail. Replace Helm templating (~160 files, ~13k lines) with typed Go
code, while keeping helm-operator for release management.

## End state

```
CR ──▶ Go builders ──▶ objects ──▶ generated chart file ──▶ helm-operator (install/upgrade/diff/hooks)
```

- **Go builders:** a dedicated package of functions of the typed CR (plus a small environment
  struct for cluster facts), registered in one list and rendered by one top-level function.
  Deterministic and side-effect free.
- **Transport:** on each reconcile, the operator hands helm-operator a copy of the chart with
  one extra plain file containing the serialized objects, plus a fixed template emitting it:
  `{{ .Files.Get "generated/objects.yaml" }}`. Both are only added in memory (not to the chart
  source), and only if Go rendering is enabled (the default during the migration, see
  "Migrating a resource"). Helm still renders, so hooks, post-renderers
  (overlays, labels, confighash), diffs and drift reconciliation keep working. Implemented by
  wrapping the action client getter in the operator, so no fork change is needed. A
  `WithChartProvider` fork option is a possible later cleanup.
- **Chart:** empty (the generated-objects template is added in memory). The `.htpl` meta-templating and
  `_init.tpl.htpl` are gone.
- **Tests:** crtest suites test the operator as a function
  `(CR, operator env, cluster state) → objects`, running the production rendering flow.

## Key decisions

| Decision | Reason |
|---|---|
| Keep helm-operator | Release management (install, upgrade, diff, hooks, history) works today and isn't the problem |
| Transport through a chart file, not `.Values` | No untyped values hop or values-merging side effects, and values stay clean |
| Chart-file transport first, post-renderer later | The first migrations must introduce practically no semantic differences: objects in a chart file go through Helm's regular rendering (hook handling, install ordering), exactly like template output. Switching to a post-renderer is a later, independent step, see "Follow-up: post-renderer transport" |
| No custom Helm template functions | Not possible without forking Helm (verified) |
| Builders take the CR, not values | That's the end state, with no throwaway typed-values layer. Tests are CR-based anyway |
| Test the operator, not the chart (crtest) | The chart is an implementation detail. Moving resources from templates to Go is invisible to the tests |
| crtest derived from helmtest | Keeps test hierarchies, `defs:`, jq `expect:` predicates and the world model. Existing expectations port unchanged |
| Shared rendering flow for operator and tests | Prevents divergence between what is tested and what runs in production |

## Roadmap

1. **Build crtest** in the stackrox repo (could be extracted later). Copy helmtest's core and
   replace Helm inputs with `cr:`, `cluster:` and `env:`. Rendering goes through a `Renderer`
   interface. *Done: `pkg/crtest`.*
2. **Build the shared rendering flow in the operator,** used by both the reconciler and the
   crtest renderer: CRD defaulting and validation, pre-extensions (fake client), translation,
   chart, post-renderers. It must come before step 3, so the converted tests are validated
   against the production flow. *Done: `reconciler.Pipeline` (one per CR kind, `NewPipeline`)
   is shared by `SetupReconcilerWithManager` and `operator/internal/render`, which runs the
   fork's real reconciler against a controller-runtime fake client with a client-side Helm dry
   run. A fake client suffices because the operator disables Helm `lookup`
   (`meta.useLookup: false`).*
3. **Convert the helmtests** (95 files, ~560 cases) to crtest, one file per PR. Inputs change,
   and the `expect:` diff stays empty. Track coverage. Delete chart paths no CR can reach.
4. **Move a first resource** from template to Go. The crtest suite must pass unchanged.
   Per resource, see "Migrating a resource" below. *In progress: duplicated in Go (`operator/internal/resources/central`) and compared, templates
   not deleted yet:*
   - *static central RBAC (`01-central-03-diagnostics-rbac.yaml`, `01-central-03-cloud-credentials-rbac.yaml`);*
   - *config-controller ServiceAccount, Role/RoleBinding and NetworkPolicy (`02-config-controller-00/01/03-*`),
     central-db ServiceAccount and NetworkPolicy (`01-central-00-db-serviceaccount.yaml`,
     `01-central-10-db-networkpolicy.yaml`).*
5. **Continue resource by resource** (leaf resources first, Deployments last) until the
   templates are empty.

## Migrating a resource

1. **Pin** the resource's current output with crtest expectations (full object, including a
   `spec.customize` case).
2. **Duplicate, don't move:** add the Go builder to the chart's registry (e.g.
   `operator/internal/resources/central`), and keep the template behind the temporary rendering
   mode switch. Go rendering is the default; the CR annotation
   `stackrox.io/internal-disable-go-rendering: "true"` (`reconciler.GoRenderingDisabledAnnotation`)
   switches a CR back to the templates. Each resource comes from exactly one source per mode: in Go
   mode, the template skips each migrated object via a guard,
   `{{- if not (include "srox.isGoRendered" (list . "role" "<name>")) }}`.
3. **Mark the template** with a one-line Helm comment, so it is obvious that it is already migrated,
   e.g. `{{- /* Migrated to Go: operator/internal/resources/central/rbac.go. Do not edit; ... */ -}}`.
   A Helm comment does not end up in the rendered output.
4. **Compare once, manually,** before dropping the old mode: render the CRs in the repo (crtest
   inputs, `operator/config/samples`, kuttl e2e CRs) in both modes with the offline renderer and
   diff the output. The second render reuses the first render's fake-cluster state, so generated
   secrets don't add noise. Tool (Central CRs, each on vanilla Kubernetes and OpenShift):

   ```
   COMPARE_RENDER_MODES=operator/config/samples:operator/tests/central \
     go test ./operator/internal/render/ -run TestCompareRenderingModes -v
   ```

   Add CRs exercising the migrated resources' conditions where the repo has none. For the two
   batches so far: 52 renders identical (the repo CRs plus CRs with config as code, network
   policies or the central-worker disabled, deployment defaults, image pull secrets and customized
   metadata, each on 2 clusters); 2 skipped because route exposure fails on vanilla Kubernetes in
   both modes. Deliberately breaking a builder, a derived setting or a template guard is detected.
5. **Delete the template** together with its guard and marker comment. The switch is removed once
   no guarded templates are left.

Default mode is Go: crtest and CI e2e tests exercise the Go builders, and the Helm mode stays
available as a fallback and for the manual comparison until the templates are deleted. The
remaining helmtests render the chart directly, so they keep covering the templates.

Notes for builders:

- **Render from the CR as the translator sees it.** Go objects are rendered during values
  translation, from a snapshot of the CR including in-memory feature defaults (the translator
  removes them from the CR object). `central.NewRenderContext` applies the same preparation as the
  translator (`AddUnstructuredDefaultsToCentral`, `MergeCentralDefaultsIntoSpec`).
- **Derived settings** (e.g. `configAsCode.enabled`, `centralWorker.enabled`) are computed from the
  CR in `operator/internal/resources/central/settings.go`, matching translator output plus chart
  defaults. Pin them in crtest, including non-default cases.
- **Cluster state** needed by builders is looked up when the render context is created, sharing
  code with the translator where possible (e.g. `legacy.ExistingSecretNames` for image pull
  secrets).

## Follow-up: post-renderer transport

Decided to be done later, independently of the first migrations, so that those introduce practically
no semantic differences. Findings so far (Helm v3.22.2):

- **Technically sound.** `PostRenderer.Run` gets and returns the whole manifest, and the
  post-rendered manifest becomes the release (`rel.Manifest`). Install, upgrade, uninstall, release
  history and helm-operator's dry-run diff and drift reconciliation all work from it, so added
  objects are full release resources. crtest covers post-rendered output, since it runs the
  production flow.
- **More direct** than the chart-file transport: no chart copy per reconcile, no fixed template, no
  `.Files.Get`.
- **Release size:** each moved resource is stored once (manifest) instead of twice (template or
  chart file, plus manifest). The chart-file transport is roughly neutral compared to templates.
- **Install order:** Helm sorts by kind before post-rendering and creates resources in manifest order
  (`batchPerform`), so appended objects would be created last. The post-renderer must re-sort the
  combined manifest with Helm's `InstallOrder`, and run first in the post-renderer chain so that
  overlays, default labels and confighash apply.
- **Hooks:** hook manifests bypass post-renderers, so post-rendered objects are always regular
  release resources (created on install, updated on every upgrade, deleted on uninstall,
  drift-reconciled). `helm.sh/resource-policy: keep` still works; "create once, never update" does
  not. In the operator flow, the only rendered hook object is the `stackrox-central-helm` ConfigMap
  (`pre-install`, records the install version). Its only readers are chart templates via `lookup`,
  which is disabled in the operator flow, so it is written but unread there. It can stay a template
  until the end, or be removed after confirming it is unused (same for the secured-cluster chart's
  equivalent).

## Risks and open questions

- **Release Secret size:** objects are stored in the release twice (chart file and manifest),
  and a Secret is limited to 1 MiB. Current releases are estimated well below the limit. Measure
  real releases first. Fallback: the fork's chunked Secrets driver.
- **Test conversion fidelity:** how many cases are unreachable from a CR? Run a reachability
  analysis (values keys used in tests vs. keys the translators can produce) before step 3.
- **Renderer fidelity:** a fake client doesn't evaluate CRD CEL rules. Which pre-extensions must
  run for correct output?
- **The wrapper relies on the pre-extensions having updated the same CR object** before
  `Install`/`Upgrade` run. That's true today but undocumented, which is a reason for the fork
  option later.
- **crtest scope:** upgrade scenarios (existing cluster state plus a changed CR), tests with
  several CRs, and `expectError` cases whose validation moves to the CRD or translator.
