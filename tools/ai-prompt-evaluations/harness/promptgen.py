"""Reconstruct the exact production prompt for each cached deployment.

Shells out to the Go promptgen binary (tools/ai-prompt-evaluations/bin/promptgen), which reuses
the production prompt/sanitization code (central/deployment/service/aisummary),
so the prompt is byte-identical to what Central sends. Reads data/cache/{id}.json
and writes data/prompts/{id}.txt.

Prints each prompt's size in characters and warns when a prompt exceeds the OLS
query limit (32,000 chars), so oversized deployments are visible before the
lightspeed candidate fails on them in generate.py.

Build the binary first:
  go build -o ./tools/ai-prompt-evaluations/bin/promptgen ./tools/ai-prompt-evaluations/cmd/promptgen

Usage:
  python harness/promptgen.py
"""

from __future__ import annotations

import subprocess
import sys

from common import CACHE_DIR, OLS_QUERY_MAX_CHARS, PROMPTS_DIR, PROMPTGEN_BIN, ensure_dirs


def build_prompt(cache_json: bytes) -> str:
    """Run the Go promptgen binary on a cached API response, return the prompt."""
    result = subprocess.run(
        [str(PROMPTGEN_BIN)],
        input=cache_json,
        capture_output=True,
        check=True,
    )
    return result.stdout.decode("utf-8")


def main() -> None:
    ensure_dirs()
    if not PROMPTGEN_BIN.exists():
        sys.exit(
            f"promptgen binary not found at {PROMPTGEN_BIN}\n"
            "Build it: go build -o ./tools/ai-prompt-evaluations/bin/promptgen ./tools/ai-prompt-evaluations/cmd/promptgen"
        )

    cache_files = sorted(CACHE_DIR.glob("*.json"))
    if not cache_files:
        sys.exit(f"no cached deployments in {CACHE_DIR}; run fetch.py first")

    count = 0
    oversized: list[str] = []
    for cache_file in cache_files:
        dep_id = cache_file.stem
        try:
            prompt = build_prompt(cache_file.read_bytes())
        except subprocess.CalledProcessError as exc:
            print(f"  FAILED {dep_id}: {exc.stderr.decode('utf-8').strip()}", file=sys.stderr)
            continue
        (PROMPTS_DIR / f"{dep_id}.txt").write_text(prompt, encoding="utf-8")
        count += 1
        size = len(prompt)
        if size > OLS_QUERY_MAX_CHARS:
            oversized.append(dep_id)
            print(f"  {dep_id}: {size} chars  <- exceeds the OLS query limit")
        else:
            print(f"  {dep_id}: {size} chars")

    print(f"reconstructed {count} prompts -> {PROMPTS_DIR}")
    if oversized:
        print(
            f"WARNING: {len(oversized)} prompt(s) exceed the OLS query limit of "
            f"{OLS_QUERY_MAX_CHARS} chars: {', '.join(oversized)}\n"
            "The lightspeed (OLS) candidate in generate.py will fail on these; use "
            "smaller deployments (or exclude them) for OLS comparison. See "
            "Troubleshooting in README.md.",
            file=sys.stderr,
        )


if __name__ == "__main__":
    main()
