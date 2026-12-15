# SAC scope lookups

The built-in scope checker evaluates cluster and namespace scope rules with
parameterized PostgreSQL queries. It reads the IDs and names needed for the
chosen representation and builds an effective access scope tree. Labels and
serialized objects stay in the database. Scope reads use PostgreSQL without a
shared inventory cache. Ordinary cluster and namespace store reads also go to
PostgreSQL.

Scope metadata is read on first use of an access scope in a request. The resulting
tree or query error is cached by scope ID for the rest of that request and shared
across resources and access modes. Concurrent checks cannot duplicate a lookup.
Lookups for different scopes run independently; SQL and tree construction do not
hold the shared cache mutex. Checks waiting for the same scope can be canceled.
Permissions remain paired with their role's scope. Built-in unrestricted/deny-all
scopes and global resources do not query cluster or namespace metadata. Queries
retain request cancellation and deadlines; failures never grant access.
Background metrics collection and compliance report jobs create fresh checkers
bound to their own contexts, avoiding a completed request's cancellation or
cached lookup errors.
Policy dry-run jobs likewise create a checker bound to the job's cancellation.
Point checks deny access on scope lookup errors without panicking; query checks
return those errors to their callers.

The predicates preserve selector AND/OR composition, empty selectors matching
nothing, missing labels matching `NOT_IN`/`NOT_EXISTS`, ID precedence in namespace
rules, and the virtual name labels overriding stored labels. Parent clusters are
resolved by the namespace's recorded cluster name, as in the original evaluator.
The GIN indexes support JSONB containment and key existence; negative selectors
can require database scans. Existing
name and ID indexes cover direct scopes.

Authorization tracing additionally reads cluster IDs/names and a namespace count
to preserve the existing inventory totals and human-readable decisions. It does
not load namespace objects. Subsequent requests observe inventory changes without
the former five-second snapshot delay; an already-computed request scope remains
stable for that request.

Matching namespaces are aggregated per recorded parent into one text array. Each
entry contains a fixed-width UUID followed by the namespace name, avoiding two
ordered aggregates and keeping IDs/names paired for arbitrary names. The tree is
built directly from compact groups with namespace maps sized for the result.
Duplicate recorded names retain the smallest matching ID without sorting SQL
results. Debug scope strings are formatted only when tracing is enabled.

Namespace selectors containing a pure negative alternative use per-cluster
inclusion or exclusion maps, depending on the density of their matches. Dense
groups store only excluded namespace nodes plus a compact name-to-ID inventory.
That inventory bounds the default inclusion to names known when the scope was
computed: unknown names remain denied and later inventory changes cannot change
an already-computed request scope. Sparse groups and positive selectors keep
explicit included nodes. Full cluster grants still include any namespace.

Point checks use map lookups. Role merging unions grants, so an exclusion from
one role cannot override a grant from another. Search filters include the known
namespace names and subtract the exclusions, preserving the same snapshot and
unknown-name behavior as point checks. This reduces node allocations for broad
negative scopes; it still transfers their namespace names/IDs and can produce
large search filters. Selector composition and the UI remain unchanged.

When merging an exclusion scope with a detailed tree, an implicit grant retains
available name/label metadata for the selected namespace ID. If both granting
entries are enriched, the right entry supplies the snapshot; labels from different
snapshots are not combined. Excluded entries and replaced namespace IDs cannot
supply that metadata.

Resource queries filter the computed scope through cluster IDs and namespace
names. Exact-match lists for those fields use array parameters even below the
generic search threshold, keeping each list to one parameter across many
per-cluster filters.

Applying scope selectors directly inside resource queries is a possible future
improvement outside this series. It needs a separate design for request
consistency and agreement between point checks and list/search results.
