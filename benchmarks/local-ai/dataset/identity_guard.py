"""Replay the optional runner-name check against saved extraction results.

From the repository root, run:

    python3 -B benchmarks/local-ai/dataset/identity_guard.py \\
        --cache planning/local-ai-data/expanded/holdout-check/base.sqlite3 \\
        --cache planning/local-ai-data/expanded/holdout-check/adapted.sqlite3

Each cache must contain extraction rows from the mixed holdout JSONL. Use
--dataset to specify its location. The command reads caches in read-only mode
and prints a JSON report to stdout.
"""

from __future__ import annotations

import argparse
from contextlib import closing
import json
from pathlib import Path
import re
import sqlite3

from evaluate import DEFAULT_DATA, load_cases, score


RUNNER_NAMES = {
    "codex": re.compile(r"(?<![\w-])Codex\s+CLI(?![\w-])", re.IGNORECASE),
    "claude": re.compile(r"(?<![\w-])Claude\s+Code(?![\w-])", re.IGNORECASE),
}


def abstain_on_unsupported_agent(prompt: str, parsed: dict | None) -> dict | None:
    """Clear an agent prediction unless its full runner name is the sole match.

    Accept the parsed output of the extraction scorer, including its None
    sentinel for invalid output. Repeated mentions of one name count once.
    This checks literal names only. Context such as negation, quotations and
    alternatives involving an unsupported runner remains unresolved.
    """
    if parsed is None or parsed["agent"] is None:
        return parsed

    named_agents = [agent for agent, pattern in RUNNER_NAMES.items() if pattern.search(prompt)]
    if named_agents == [parsed["agent"]]:
        return parsed
    return {**parsed, "agent": None}


def metrics(rows):
    positive = [result for case, result in rows if case.expected["agent"] is not None]
    valid = [result for _, result in rows if result["valid_output"]]
    filled = sum(result["parsed"]["agent"] is not None for result in valid)
    return {
        "valid_outputs": len(valid),
        "exact_matches": sum(result["exact_match"] for _, result in rows),
        "correct_agents": sum("agent" in result["correct_fields"] for _, result in rows),
        "correct_positive_agents": sum("agent" in result["correct_fields"] for result in positive),
        "predicted_agents": filled,
        "agent_coverage": filled / len(rows) if rows else None,
        "invented_agents": sum("agent" in result["filled_nulls"] for _, result in rows),
        "wrong_agents": sum("agent" in result["wrong_non_null"] for result in positive),
        "omitted_agents": sum(
            result["valid_output"] and result["parsed"]["agent"] is None for result in positive
        ),
        "filled_nulls_all_fields": sum(len(result["filled_nulls"]) for _, result in rows),
        "omitted_fields": sum(
            expected is not None and result["parsed"][field] is None
            for case, result in rows if result["valid_output"]
            for field, expected in case.expected.items()
        ),
    }


def summarize_replay(cases, rows):
    return {
        "dataset_rows": len(cases),
        "cached_rows": len(rows),
        "cache_coverage": len(rows) / len(cases) if cases else None,
        "expected_agents": sum(case.expected["agent"] is not None for case, _, _ in rows),
        "raw": metrics([(case, raw) for case, raw, _ in rows]),
        "guarded": metrics([(case, guarded) for case, _, guarded in rows]),
    }


def load_cached_extractions(path, cases, dataset_sha256):
    """Read raw responses and validate their dataset and extraction case identities."""
    with closing(sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)) as db:
        (identity_json,), = db.execute("SELECT identity FROM metadata")
        identity = json.loads(identity_json)
        if identity.get("dataset_sha256") != dataset_sha256:
            raise ValueError(f"{path}: cache dataset SHA-256 does not match the holdout")
        cached = {case_id: json.loads(payload) for case_id, payload in db.execute("SELECT id, payload FROM results")}

    unknown = cached.keys() - cases.keys()
    if unknown:
        raise ValueError(f"{path}: cache row is absent from the extraction cases: {min(unknown)}")

    rows = []
    for case_id, case in cases.items():
        if case_id not in cached:
            continue
        row = cached[case_id]
        if any(row.get(key) != value for key, value in case.manifest().items()) or row.get("expected") != case.expected:
            raise ValueError(f"{path}: cached row does not match the dataset case: {case_id}")
        rows.append((case, row["raw_output"]))
    return identity, rows


def replay_cache(path, cases, dataset_sha256):
    identity, cached = load_cached_extractions(path, cases, dataset_sha256)
    rows = []
    cleared_agents = []
    for case, raw_output in cached:
        raw = score(case, raw_output)
        prompt = case.messages[1]["content"]
        guarded = abstain_on_unsupported_agent(prompt, raw["parsed"])
        if guarded != raw["parsed"]:
            revised = score(case, json.dumps(guarded))
            cleared_agents.append({
                "id": case.id, "expected_agent": case.expected["agent"], "raw_agent": raw["parsed"]["agent"],
            })
        else:
            revised = raw
        rows.append((case, raw, revised))

    return {
        "cache": str(path),
        "phase": identity.get("phase"),
        "overall": summarize_replay(cases, rows),
        "strata": {
            stratum: summarize_replay(
                [case for case in cases.values() if case.stratum == stratum],
                [row for row in rows if row[0].stratum == stratum],
            )
            for stratum in ("complete", "partial")
        },
        "cleared_agents": cleared_agents,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--dataset", type=Path, default=DEFAULT_DATA, help="mixed holdout JSONL")
    parser.add_argument("--cache", type=Path, action="append", required=True, help="extraction SQLite cache, repeatable")
    args = parser.parse_args(argv)
    try:
        cases, digest = load_cases(args.dataset)
        extraction = {case.id: case for case in cases if case.task == "extraction"}
        reports = [replay_cache(path, extraction, digest) for path in args.cache]
    except (OSError, ValueError, KeyError, TypeError, sqlite3.Error) as error:
        parser.exit(1, f"{parser.prog}: {error}\n")
    print(json.dumps({"dataset_sha256": digest, "runs": reports}, indent=2, allow_nan=False))


if __name__ == "__main__":
    main()
