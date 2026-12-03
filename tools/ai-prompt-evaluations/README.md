# Deployment Risk AI-Summary Prompt Evaluation

Offline harness to evaluate and compare LLMs / prompt variants for
`GetDeploymentRiskAISummary` (`../../central/deployment/service/service_impl.go`).

It reconstructs the **exact** production prompt for real deployments, sends it to
multiple candidate models (**directly** via LiteLLM, or through OpenShift
Lightspeed), and combines prompts and responses into a spreadsheet-friendly CSV
for side-by-side comparison.

## Why this design

- **Zero prompt drift.** The prompt + data sanitization live in one Go package,
  `../../central/deployment/service`, used by *both* production and the
  `promptgen` CLI here. The evaluated prompt is byte-identical to what Central sends.
- **Model comparison.** Production only talks to OLS (which hides the model). To
  compare models we call them directly; `config/models.yaml` is the switch point.

## Layout

```
config/models.yaml     candidate models to compare (edit freely)
cmd/promptgen/         Go CLI: API JSON -> exact production prompt
harness/fetch.py       ACS API -> data/cache/{id}.json
harness/promptgen.py   cached JSON -> data/prompts/{id}.txt (via the Go binary)
harness/generate.py    prompts -> data/responses/{model}/{id}.txt (LiteLLM or OLS)
harness/combine.py     prompts + responses -> output/combined.csv
data/deployment_ids.csv  input: deployment IDs to evaluate
```

## Setup

```bash
# 1. Build the Go prompt reconstructor (uses production code, zero drift)
go build -o ./tools/ai-prompt-evaluations/bin/promptgen ./tools/ai-prompt-evaluations/cmd/promptgen

# 2. Python environment with uv (creates a project-local .venv and installs deps)
#    The harness pins Python 3.12 (.python-version); uv fetches it automatically.
cd ./tools/ai-prompt-evaluations && uv sync

# 3. Credentials
export ROX_ENDPOINT=https://central.example.com   # your ACS
export ROX_API_TOKEN=...                           # needs View(Deployment)
export ROX_INSECURE=1                              # only for self-signed dev certs
export OPENAI_API_KEY=...                           # candidate keys as needed

# OpenShift Lightspeed backend (the `ols` candidate in models.yaml):
# export OLS_ENDPOINT=https://lightspeed.example.com # OLS API base URL
# export OLS_TOKEN=...                               # bearer token (ols-access scope)
# export OLS_INSECURE=1                              # only for self-signed dev certs
# export OLS_TIMEOUT=300                             # per-query timeout (default 300)
```

### Anthropic (or Gemini) via Vertex AI — no API key

If you reach Anthropic models through GCP Vertex AI instead of a direct API key,
authenticate with Application Default Credentials and point LiteLLM at your project
and region. No `ANTHROPIC_API_KEY` is needed.

```bash
gcloud auth application-default login        # one-time; sets up ADC
gcloud auth application-default set-quota-project "$ANTHROPIC_VERTEX_PROJECT_ID"

# LiteLLM's Anthropic-on-Vertex path reads ANTHROPIC_VERTEX_PROJECT_ID / CLOUD_ML_REGION.
# These also map to the VERTEXAI_* names LiteLLM uses for other Vertex providers:
export VERTEXAI_PROJECT="$ANTHROPIC_VERTEX_PROJECT_ID"
export VERTEXAI_LOCATION="$CLOUD_ML_REGION"
```

Then use the `vertex_ai/` model prefix for the candidate — see
[Choosing models](#choosing-models). This flows through the same LiteLLM path as
API-key providers, so no code changes are required.

## Choosing models

**Candidates** — `config/models.yaml`, `model:` is a LiteLLM model id:

```yaml
candidates:
  - name: gpt-5.4-mini
    model: openai/gpt-5.4-mini
  - name: claude-vertex                       # Anthropic via Vertex AI (ADC, no key)
    model: vertex_ai/claude-sonnet-4-5@20250929
  - name: gpt-6-luna
    model: openai/gpt-6-luna
    max_completion_tokens: 16384              # models that reject max_tokens need this
```

Vertex model ids use an `@version` suffix (e.g. `@20250929`) and must be enabled in
your region. Find the exact dated ids and their supported regions on the model's
**Model Garden** page in the GCP console (`gcloud ai models list` won't show them —
it lists your project's Model Registry, not Model Garden).

**OpenShift Lightspeed** — a candidate with `backend: lightspeed` goes through the
full OLS pipeline (`POST {OLS_ENDPOINT}/v1/query`, the same call production
Central makes) instead of a direct LiteLLM call, so you can compare raw models
against the OLS-served result. It needs `OLS_ENDPOINT` + `OLS_TOKEN` (plus
optional `OLS_INSECURE`, `OLS_TIMEOUT`) and ignores `temperature` / `max_tokens` /
`api_base` / `api_key_env`. Optional `provider` + `model` fields — both or neither —
select a specific OLS provider/model pair for testing:

```yaml
  - name: ols
    backend: lightspeed
  #   provider: openai       # optional; both must be set together
  #   model: gpt-5.6-luna    # unset both to use the OLS server default
```

The candidate is skipped with a notice when the env vars are unset, so it never
breaks the direct-model workflow.

Note: OLS hardcaps the query at **32,000 characters** (hardcoded in OLS itself,
not configurable). The production prompt embeds the full deployment/risk JSON,
so larger deployments exceed it — `promptgen.py` prints each prompt's size and
warns about oversized ones (see Troubleshooting).

## Run

`uv run` uses the project `.venv` automatically (no manual activation needed):

```bash
cd ./tools/ai-prompt-evaluations

# Put deployment IDs (one per row, "id" header) in data/deployment_ids.csv, then:
uv run python harness/fetch.py        # GET /v1/deploymentswithrisk/{id} -> data/cache/
uv run python harness/promptgen.py    # reconstruct exact prompts -> data/prompts/
uv run python harness/generate.py     # candidate responses -> data/responses/
uv run python harness/combine.py      # prompts + responses -> output/combined.csv
```

Re-runs are cheap: fetch/generate skip work that already exists. Add a model to
`config/models.yaml` and re-run `generate.py` + `combine.py` to compare it — only
the new model is generated.

Useful flags:

```bash
uv run python harness/generate.py --only <model-name>   # generate just one candidate
uv run python harness/generate.py --force               # overwrite existing responses
uv run python harness/combine.py --deployment <id>      # combine just one deployment
```

## Output

- `output/combined.csv` — one row per (deployment, model): the raw `prompt` next to
  that model's `response`, for side-by-side eyeball comparison. Produced by
  `harness/combine.py` (`--deployment <id>` / `--output <path>` to scope or redirect).

## Iterating on the prompt

Edit the prompt in `../../central/deployment/service/ai_prompt.go`, rebuild the Go
binary, then re-run `promptgen.py` + `generate.py --force` + `combine.py`. Changes
flow to production automatically because both share that package.

## Caveats

- Direct (LiteLLM) candidates measure the raw model on our prompt, not the full
  OLS pipeline (OLS may add its own system prompt / RAG). That is intentional for
  model/prompt comparison; use a `backend: lightspeed` candidate to measure the
  full OLS pipeline instead.

## Troubleshooting

- **`prompt is N chars, but the OLS API rejects queries longer than 32000` (or
  HTTP 422 `string_too_long` from OLS).** The OLS `/v1/query` API caps the query
  at 32,000 characters — hardcoded pydantic validation inside OLS
  (`ols/app/models/models.py`), not configurable server-side. The reconstructed
  production prompt embeds the full deployment/risk JSON, so larger deployments
  exceed it; `generate.py` catches this locally before the HTTP call and fails
  that deployment rather than silently skipping it.
  `promptgen.py` prints per-prompt sizes and warns about oversized ones, so you
  can curate `data/deployment_ids.csv` (quick check: `wc -c data/prompts/*.txt`).
  Note that production Central sends the same query and would hit the same 422
  for such deployments.

- **`Unsupported parameter: 'max_tokens' is not supported with this model. Use
  'max_completion_tokens' instead.`** Newer OpenAI reasoning models (o-series,
  gpt-5+/gpt-6) reject the legacy `max_tokens`. Set `max_completion_tokens` in
  `config/models.yaml` for that candidate instead (the two are mutually
  exclusive).

- **A candidate produces empty responses (reasoning models, e.g. gpt-5.x).** For
  reasoning models the token budget (`max_completion_tokens` on newer OpenAI
  models) is a *combined* budget for hidden reasoning plus visible output; the
  default is too small, so the model spends it all on reasoning and returns
  empty `content` (larger deployments fail first). Raise it in
  `config/models.yaml` (the sample entries use `16384`) and force-regenerate that
  candidate: `uv run python harness/generate.py --only <name> --force`.
