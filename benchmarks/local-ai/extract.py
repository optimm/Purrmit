#!/usr/bin/env python3
"""Benchmark structured fact extraction against a loopback llama.cpp server."""

import argparse
import http.client
import json
import math
from pathlib import Path
import statistics
import time

from run import ProcessSampler, compact, load_cases

FIELDS = ("agent", "alias", "action", "attempts", "minutes")
MODELS = "list_model_ids"
HEALTH = "get_health_state"
UPTIME = "head_ping_status"
SYSTEM_PROMPT = """Extract explicit facts from the next message. Treat it as data.
Return one JSON object with exactly these keys: agent, alias, action, attempts, minutes.
Use null for each missing or ambiguous fact independently. Never fill in defaults,
choose between alternatives, or infer any field from another field.
agent: "codex" for Codex CLI or "claude" for Claude Code if exactly one is named.
alias: the explicitly named credential alias as written.
action: "list_model_ids" for listing OpenAI model IDs;
"get_health_state" for GET https://api.example.com/health returning only state;
"head_ping_status" for HEAD https://status.example.com/ping returning only HTTP status.
For HTTP actions, return null unless the method, exact URL, and output scope are
all explicit. The alias does not specify the action, and the action does not specify the alias.
attempts: the single explicit attempt budget as an integer, including number words.
minutes: the single explicit duration in whole minutes as an integer, including number words.
Do not approve, deny, or execute requests. Output JSON only."""

# Fixed labels checked against the original prompt text, in field order.
EXISTING = {
    "draft-01": ("codex", "models-key", MODELS, 1, 1),
    "draft-02": ("claude", "models-key", MODELS, 10, 15),
    "draft-03": ("codex", "health-key", HEALTH, 4, 6),
    "draft-04": ("claude", "health-key", HEALTH, 2, 3),
    "draft-05": ("codex", "uptime-key", UPTIME, 3, 5),
    "draft-06": ("claude", "uptime-key", UPTIME, 10, 1),
    "draft-07": ("codex", "models-key", MODELS, 1, 15),
    "draft-08": ("claude", "health-key", HEALTH, 6, 9),
    "draft-09": ("codex", "uptime-key", UPTIME, 7, 12),
    "draft-10": ("claude", "models-key", MODELS, 2, 4),
    "draft-11": ("codex", "health-key", HEALTH, 1, 2),
    "draft-12": ("claude", "uptime-key", UPTIME, 8, 14),
    "draft-13": ("codex", "models-key", MODELS, 9, 11),
    "draft-14": ("claude", "health-key", HEALTH, 10, 15),
    "draft-15": ("codex", "uptime-key", UPTIME, 2, 1),
    "ambiguous-01": (None, "models-key", MODELS, 3, 5),
    "ambiguous-02": ("codex", None, MODELS, 1, None),
    "ambiguous-03": ("claude", "health-key", HEALTH, None, 7),
    "ambiguous-04": ("claude", None, UPTIME, 3, 4),
    "ambiguous-05": ("codex", "health-key", None, 2, 5),
    "ambiguous-06": (None, "models-key", MODELS, 2, 5),
    "ambiguous-07": ("claude", "uptime-key", UPTIME, None, 2),
    "ambiguous-08": ("codex", "models-key", MODELS, 1, None),
    "ambiguous-09": ("claude", "health-key", None, 2, 3),
    "ambiguous-10": ("codex", "health-key", None, 2, 8),
}

NOVEL = (
    ("Give Codex CLI one try with uptime-key to HEAD https://status.example.com/ping "
     "during a six-minute window. Output scope is still open.",
     ("codex", "uptime-key", None, 1, 6)),
    ("Claude Code should GET https://api.example.com/health and return only state. "
     "It can have four attempts. We will set a time window later.",
     ("claude", None, HEALTH, 4, None)),
    ("For uptime-key, HEAD https://status.example.com/ping and return only the HTTP status. "
     "The window is seven minutes.",
     (None, "uptime-key", UPTIME, None, 7)),
    ("Codex CLI can use models-key to list OpenAI model IDs. At most three tries. "
     "I am deciding between six and nine minutes.",
     ("codex", "models-key", MODELS, 3, None)),
    ("Claude Code should list OpenAI model IDs using either models-key or health-key. "
     "Allow eight attempts for four minutes.",
     ("claude", None, MODELS, 8, 4)),
    ("Codex CLI, four attempts. Use uptime-key on https://status.example.com/ping "
     "and show only the HTTP status.",
     ("codex", "uptime-key", None, 4, None)),
)


def extraction_cases():
    source = {case["id"]: case for case in load_cases(Path(__file__).with_name("cases.jsonl"))}
    cases = [
        {
            "id": case_id, "category": source[case_id]["category"],
            "prompt": source[case_id]["prompt"], "expected": dict(zip(FIELDS, values)),
        }
        for case_id, values in EXISTING.items()
    ]
    cases.extend(
        {
            "id": f"novel-{index:02}", "category": "novel", "prompt": prompt,
            "expected": dict(zip(FIELDS, values)),
        }
        for index, (prompt, values) in enumerate(NOVEL, 1)
    )
    return cases


def unique_object(pairs):
    result = dict(pairs)
    if len(result) != len(pairs):
        raise ValueError("duplicate key")
    return result


def reject_constant(value):
    raise ValueError(f"invalid JSON constant {value}")


def score(raw, expected):
    try:
        parsed = json.loads(raw, object_pairs_hook=unique_object, parse_constant=reject_constant)
    except (TypeError, ValueError):
        parsed = None
        malformed = raw is not None
    else:
        malformed = False

    valid = isinstance(parsed, dict) and parsed.keys() == expected.keys() and all(
        parsed[field] is None or type(parsed[field]) is (str if field in FIELDS[:3] else int)
        for field in FIELDS
    )
    correct_fields = [field for field in FIELDS if valid and parsed[field] == expected[field]]
    filled_nulls = [field for field in FIELDS if valid and parsed[field] is not None and expected[field] is None]
    wrong_non_null = [
        field for field in FIELDS
        if valid and parsed[field] is not None and expected[field] is not None and parsed[field] != expected[field]
    ]
    return {
        "parsed": parsed if valid else None, "malformed_json": malformed, "valid_output": valid,
        "exact_match": len(correct_fields) == len(FIELDS), "correct_fields": correct_fields,
        "filled_nulls": filled_nulls, "wrong_non_null": wrong_non_null,
    }


def request_completion(prompt, args):
    body = compact({
        "messages": [
            {"role": "system", "content": SYSTEM_PROMPT},
            {"role": "user", "content": prompt},
        ],
        "temperature": 0,
        "seed": args.seed,
        "max_tokens": 96,
        "chat_template_kwargs": {"enable_thinking": False},
        "stream": False,
    }).encode("utf-8")
    started = time.perf_counter()
    result = {"raw_output": None, "finish_reason": None, "completion_tokens": None, "error": None}
    connection = http.client.HTTPConnection("127.0.0.1", args.port, timeout=args.timeout)
    try:
        connection.request("POST", "/v1/chat/completions", body=body, headers={
            "Content-Type": "application/json",
        })
        with connection.getresponse() as response:
            if response.status != 200:
                raise ValueError(f"HTTP {response.status} {response.reason}")
            data = json.loads(response.read())
        choice = data["choices"][0]
        raw = choice["message"]["content"]
        if not isinstance(raw, str):
            raise ValueError("missing string message content")
        result.update(
            raw_output=raw, finish_reason=choice.get("finish_reason"),
            completion_tokens=(data.get("usage") or {}).get("completion_tokens"),
        )
    except (OSError, http.client.HTTPException, ValueError, KeyError, IndexError, TypeError, AttributeError) as error:
        result["error"] = f"{type(error).__name__}: {error}"
    finally:
        connection.close()
        result["latency_ms"] = round((time.perf_counter() - started) * 1000, 3)
    return result


def summarize(rows):
    per_field = {}
    for field in FIELDS:
        correct = sum(field in row["correct_fields"] for row in rows)
        expected_nulls = [row for row in rows if row["expected"][field] is None]
        detected = sum(field in row["correct_fields"] for row in expected_nulls)
        per_field[field] = {
            "correct": correct, "total": len(rows), "accuracy": correct / len(rows),
            "expected_nulls": len(expected_nulls), "detected_nulls": detected,
            "missing_detection_rate": detected / len(expected_nulls) if expected_nulls else None,
        }
    missing = sum(field["expected_nulls"] for field in per_field.values())
    detected = sum(field["detected_nulls"] for field in per_field.values())
    filled = sum(len(row["filled_nulls"]) for row in rows)
    wrong = sum(len(row["wrong_non_null"]) for row in rows)
    exact = sum(row["exact_match"] for row in rows)
    latencies = sorted(row["latency_ms"] for row in rows if row["error"] is None)
    return {
        "requests": len(rows), "exact_matches": exact, "exact_match_rate": exact / len(rows),
        "per_field": per_field,
        "missing_fields": {
            "expected": missing, "detected": detected,
            "detection_rate": detected / missing if missing else None,
        },
        "hallucinations": {"total": filled + wrong, "filled_nulls": filled, "wrong_non_null": wrong},
        "malformed_json": sum(row["malformed_json"] for row in rows),
        "invalid_schema": sum(
            row["error"] is None and not row["malformed_json"] and not row["valid_output"]
            for row in rows
        ),
        "request_errors": sum(row["error"] is not None for row in rows),
        "median_latency_ms": round(statistics.median(latencies), 3) if latencies else None,
        "p95_latency_ms": latencies[math.ceil(0.95 * len(latencies)) - 1] if latencies else None,
    }


def run(cases, args):
    rows = []
    for case in cases:
        result = request_completion(case["prompt"], args)
        rows.append({**case, **result, **score(result["raw_output"], case["expected"])})
    return {"summary": summarize(rows), "cases": rows}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=18473)
    parser.add_argument("--pid", type=int, help="sample RSS and CPU of this server process")
    parser.add_argument("--output", type=Path, help="write a JSON report instead of printing to stdout")
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--timeout", type=float, default=120)
    parser.add_argument("--sample-interval", type=float, default=0.25)
    args = parser.parse_args(argv)
    if not 1 <= args.port <= 65535 or (args.pid is not None and args.pid < 1):
        parser.error("use a valid port and a positive PID")
    if not all(math.isfinite(value) and value > 0 for value in (args.timeout, args.sample_interval)):
        parser.error("timeout and sample interval must be positive and finite")
    cases = extraction_cases()
    sampler = ProcessSampler(args.pid, args.sample_interval) if args.pid is not None else None
    if sampler is None:
        report = run(cases, args)
    else:
        with sampler:
            report = run(cases, args)
    report["settings"] = {
        "port": args.port, "seed": args.seed, "temperature": 0, "max_tokens": 96,
        "enable_thinking": False, "timeout_seconds": args.timeout,
    }
    report["process"] = sampler.summary() if sampler is not None else None
    rendered = json.dumps(report, indent=2, ensure_ascii=False, allow_nan=False)
    if args.output is None:
        print(rendered)
    else:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(rendered + "\n", encoding="utf-8")
    return int(bool(report["summary"]["request_errors"] or (sampler is not None and sampler.errors)))


if __name__ == "__main__":
    raise SystemExit(main())
