"""Generate candidate responses by sending each prompt to each candidate model.

Candidates come from config/models.yaml and support two backends:

- litellm (default): calls the model DIRECTLY via LiteLLM (bypassing OpenShift
  Lightspeed), so we can compare raw models on the identical production prompt.
- lightspeed: sends the prompt to the OpenShift Lightspeed /v1/query endpoint —
  the same call production Central makes — measuring the full OLS pipeline.
  Needs the OLS_ENDPOINT and OLS_TOKEN env vars; the candidate is skipped with
  a notice when they are unset (unless targeted via --only).

Reads data/prompts/{id}.txt and writes data/responses/{model_name}/{id}.txt.
Existing responses are skipped unless --force, so adding a new model only
generates the missing ones.

API keys are read from the environment (OPENAI_API_KEY, ANTHROPIC_API_KEY, ...).

Usage:
  python harness/generate.py
  python harness/generate.py --force
  python harness/generate.py --only gpt-5.4-mini
  python harness/generate.py --only ols    # lightspeed backend
"""

from __future__ import annotations

import argparse
import os
import sys
from collections.abc import Callable

import litellm
import requests

from common import (
    OLS_QUERY_MAX_CHARS,
    PROMPTS_DIR,
    RESPONSES_DIR,
    ensure_dirs,
    load_candidates,
)

OLS_QUERY_PATH = "/v1/query"
OLS_TIMEOUT_DEFAULT = 300  # seconds; OLS (with its RAG pipeline) can be slow


def generate(model: str, prompt: str, temperature: float, max_tokens: int | None,
             max_completion_tokens: int | None, api_base: str | None,
             api_key: str | None) -> str:
    kwargs: dict = {
        "model": model,
        "messages": [{"role": "user", "content": prompt}],
        "temperature": temperature,
    }
    # Newer OpenAI reasoning models (o-series, gpt-5+/gpt-6) reject the legacy
    # max_tokens ("Unsupported parameter ... Use 'max_completion_tokens'
    # instead") and require max_completion_tokens, whose budget also covers
    # the hidden reasoning tokens.
    if max_completion_tokens is not None:
        kwargs["max_completion_tokens"] = max_completion_tokens
    else:
        kwargs["max_tokens"] = max_tokens
    if api_base:
        kwargs["api_base"] = api_base
    if api_key:
        kwargs["api_key"] = api_key
    resp = litellm.completion(**kwargs)
    return resp.choices[0].message.content or ""


def generate_ols(prompt: str, endpoint: str, token: str, provider: str | None,
                 model: str | None, timeout: int, verify: bool) -> str:
    """Send a prompt to the OpenShift Lightspeed /v1/query endpoint.

    Mirrors the production client (central/lightspeed/client): POST with a
    {"query": ...} body and Bearer auth; the response is a single JSON object
    whose "response" field holds the answer. provider/model are passed through
    when both are set, to select a specific OLS configuration for testing.
    """
    if len(prompt) > OLS_QUERY_MAX_CHARS:
        raise RuntimeError(
            f"prompt is {len(prompt)} chars, but the OLS API rejects queries "
            f"longer than {OLS_QUERY_MAX_CHARS} (hardcoded limit, not "
            "configurable). Use a smaller deployment for the lightspeed backend."
        )
    body: dict = {"query": prompt}
    if provider and model:
        body["provider"] = provider
        body["model"] = model
    resp = requests.post(
        f"{endpoint}{OLS_QUERY_PATH}",
        json=body,
        headers={"Authorization": f"Bearer {token}"},
        timeout=timeout,
        verify=verify,
    )
    if resp.status_code >= 300:
        snippet = " ".join(resp.text.split())[:200]
        raise RuntimeError(f"OLS returned HTTP {resp.status_code}: {snippet}")
    return resp.json().get("response") or ""


def make_generator(cand: dict, required: bool) -> Callable[[str], str] | None:
    """Build the prompt -> response function for one candidate.

    Returns None when a lightspeed candidate should be skipped because its env
    vars are unset — unless `required` (it was targeted via --only), in which
    case missing env vars are a hard error.
    """
    backend = cand.get("backend", "litellm")

    if backend == "litellm":
        model = cand["model"]
        temperature = float(cand.get("temperature", 0.0))
        max_tokens = cand.get("max_tokens")
        max_completion_tokens = cand.get("max_completion_tokens")
        if max_tokens is not None and max_completion_tokens is not None:
            sys.exit(f"candidate {cand['name']!r}: max_tokens and max_completion_tokens "
                     "are mutually exclusive in models.yaml")
        if max_tokens is None and max_completion_tokens is None:
            max_tokens = 1024
        api_base = cand.get("api_base")
        api_key = os.environ.get(cand["api_key_env"]) if cand.get("api_key_env") else None
        print(f"[{cand['name']}] backend=litellm model={model}")
        return lambda prompt: generate(
            model, prompt, temperature,
            int(max_tokens) if max_tokens is not None else None,
            int(max_completion_tokens) if max_completion_tokens is not None else None,
            api_base, api_key,
        )

    if backend == "lightspeed":
        endpoint = os.environ.get("OLS_ENDPOINT", "").strip()
        token = os.environ.get("OLS_TOKEN", "").strip()
        if not endpoint or not token:
            if required:
                sys.exit(f"candidate {cand['name']!r} (backend lightspeed) requires "
                         "the OLS_ENDPOINT and OLS_TOKEN env vars")
            print(f"[{cand['name']}] OLS_ENDPOINT/OLS_TOKEN not set, skipping "
                  "(set them to generate via OpenShift Lightspeed)")
            return None
        if not endpoint.startswith("http"):
            endpoint = "https://" + endpoint
        endpoint = endpoint.rstrip("/")

        provider = cand.get("provider")
        model = cand.get("model")
        if bool(provider) != bool(model):
            sys.exit(f"candidate {cand['name']!r}: provider and model must be set "
                     "together in models.yaml (OLS rejects one without the other)")
        timeout = int(os.environ.get("OLS_TIMEOUT", OLS_TIMEOUT_DEFAULT))
        verify = os.environ.get("OLS_INSECURE", "").lower() not in ("1", "true", "yes")
        if not verify:
            requests.packages.urllib3.disable_warnings()  # type: ignore[attr-defined]
        print(f"[{cand['name']}] backend=lightspeed endpoint={endpoint}"
              + (f" provider={provider} model={model}" if provider else ""))
        return lambda prompt: generate_ols(
            prompt, endpoint, token, provider, model, timeout, verify,
        )

    sys.exit(f"unknown backend {backend!r} for candidate {cand['name']!r} in models.yaml")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--force", action="store_true", help="regenerate existing responses")
    parser.add_argument("--only", help="generate only for this candidate name")
    args = parser.parse_args()

    ensure_dirs()
    litellm.drop_params = True  # tolerate provider-unsupported params
    litellm.suppress_debug_info = True  # hide the "Provider List / Give Feedback" banners

    prompt_files = sorted(PROMPTS_DIR.glob("*.txt"))
    if not prompt_files:
        sys.exit(f"no prompts in {PROMPTS_DIR}; run promptgen.py first")

    candidates = load_candidates()
    if args.only:
        candidates = [c for c in candidates if c.get("name") == args.only]
        if not candidates:
            sys.exit(f"no candidate named {args.only!r} in models.yaml")

    total, failed = 0, 0
    for cand in candidates:
        name = cand["name"]
        generate_one = make_generator(cand, required=bool(args.only))
        if generate_one is None:
            continue

        out_dir = RESPONSES_DIR / name
        out_dir.mkdir(parents=True, exist_ok=True)

        for prompt_file in prompt_files:
            dep_id = prompt_file.stem
            out = out_dir / f"{dep_id}.txt"
            if out.exists() and not args.force:
                continue
            try:
                response = generate_one(prompt_file.read_text(encoding="utf-8"))
            except Exception as exc:  # noqa: BLE001 - surface any provider error
                print(f"  FAILED {dep_id}: {exc}", file=sys.stderr)
                failed += 1
                continue
            out.write_text(response, encoding="utf-8")
            total += 1
            print(f"  generated {dep_id}")

    print(f"generated={total} failed={failed} -> {RESPONSES_DIR}")
    if failed:
        sys.exit(1)


if __name__ == "__main__":
    main()
