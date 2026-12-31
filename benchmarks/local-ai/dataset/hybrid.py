#!/usr/bin/env python3
"""Verify local extraction candidates and prepare clarification or human review."""

from __future__ import annotations

import argparse
import http.client
import json
from pathlib import Path
import sqlite3
import sys

from budget_evidence import verify_budgets
from evaluate import DEFAULT_DATA, Case, complete, extract, load_cases, score
from identity_guard import load_cached_extractions
from scope_evidence import verify_scope


EMPTY_FACTS = dict.fromkeys(extract.FIELDS)
LIMITS = {"attempts": (1, 10), "minutes": (1, 15)}
QUESTIONS = {
    "agent": "Which single runner should handle this request, Codex CLI or Claude Code?",
    "alias": "Which single credential alias should the runner use?",
    "action": "Which single supported action do you want? For HTTP, supply the method, exact URL, and only the field to return.",
    "attempts": "What is the exact attempt budget (1 to 10)?",
    "minutes": "What is the exact duration in whole minutes (1 to 15)?",
}


def limit_violations(facts):
    return {
        field: {"minimum": minimum, "maximum": maximum}
        for field, (minimum, maximum) in LIMITS.items()
        if facts[field] is not None and not minimum <= facts[field] <= maximum
    }


def reviewable(facts):
    return facts is not None and None not in facts.values() and not limit_violations(facts)


def assess(prompt, raw_output):
    """Retain model candidates only where deterministic evidence confirms them."""
    parsed = extract.score(raw_output, EMPTY_FACTS)["parsed"]
    if parsed is None:
        return {
            "status": "retry_extraction",
            "verified_facts": EMPTY_FACTS.copy(),
            "limit_violations": {},
            "questions": {},
        }

    agent, alias, action = verify_scope(prompt, parsed["agent"], parsed["alias"], parsed["action"])
    attempts, minutes = verify_budgets(prompt, parsed["attempts"], parsed["minutes"])
    evidence = dict(agent=agent, alias=alias, action=action, attempts=attempts, minutes=minutes)
    facts = {
        field: (
            parsed[field]
            if type(evidence[field]) is type(parsed[field]) and evidence[field] == parsed[field]
            else None
        )
        for field in extract.FIELDS
    }
    violations = limit_violations(facts)
    return {
        "status": "needs_clarification" if violations or None in facts.values() else "human_review",
        "verified_facts": facts,
        "limit_violations": violations,
        "questions": {field: QUESTIONS[field] for field in extract.FIELDS if facts[field] is None or field in violations},
    }


def report_scores(rows):
    per_field = {}
    for field in extract.FIELDS:
        per_field[field] = {
            "correct": sum(field in result["correct_fields"] for _, result in rows),
            "filled_null": sum(field in result["filled_nulls"] for _, result in rows),
            "wrong_non_null": sum(field in result["wrong_non_null"] for _, result in rows),
            "omitted": sum(
                case.expected[field] is not None
                and (result["parsed"] is None or result["parsed"][field] is None)
                for case, result in rows
            ),
        }
    ready = [(case, result) for case, result in rows if reviewable(result["parsed"])]
    # A review-ready row is wrong if any predicted value differs from the label.
    false_ready = [case.id for case, result in ready if not result["exact_match"]]
    return {
        "valid_outputs": sum(result["valid_output"] for _, result in rows),
        "exact_matches": sum(result["exact_match"] for _, result in rows),
        "review_ready": len(ready),
        "false_ready": len(false_ready),
        "false_ready_ids": false_ready,
        "per_field": per_field,
    }


def summarize(rows, dataset_rows):
    questions = {field: 0 for field in extract.FIELDS}
    limit_questions = dict.fromkeys(LIMITS, 0)
    for _, _, _, outcome in rows:
        for field in outcome["questions"]:
            questions[field] += 1
        for field in outcome["limit_violations"]:
            limit_questions[field] += 1

    return {
        "dataset_rows": dataset_rows,
        "cached_rows": len(rows),
        "cache_coverage": len(rows) / dataset_rows if dataset_rows else None,
        "raw": report_scores([(case, raw) for case, raw, _, _ in rows]),
        "guarded": report_scores([(case, guarded) for case, _, guarded, _ in rows]),
        "clarification": {
            "raw_rows": sum(raw["valid_output"] and not reviewable(raw["parsed"]) for _, raw, _, _ in rows),
            "rows": sum(outcome["status"] == "needs_clarification" for _, _, _, outcome in rows),
            "retry_extraction_rows": sum(outcome["status"] == "retry_extraction" for _, _, _, outcome in rows),
            "questions_by_field": questions,
            "limit_questions_by_field": limit_questions,
        },
        "regressions": {
            "exact_match_ids": [
                case.id for case, raw, guarded, _ in rows if raw["exact_match"] and not guarded["exact_match"]
            ],
            "correct_review_ready_ids": [
                case.id for case, raw, guarded, _ in rows
                if raw["exact_match"] and reviewable(raw["parsed"]) and not reviewable(guarded["parsed"])
            ],
            "correct_values_cleared_by_field": {
                field: sum(
                    case.expected[field] is not None and field in raw["correct_fields"]
                    and field not in guarded["correct_fields"]
                    for case, raw, guarded, _ in rows
                ) for field in extract.FIELDS
            },
        },
    }


def replay_cache(path, cases, digest):
    identity, cached = load_cached_extractions(path, cases, digest)
    rows = []
    for case, raw_output in cached:
        raw = score(case, raw_output)
        outcome = assess(case.messages[1]["content"], raw_output)
        guarded = (
            raw if outcome["status"] == "retry_extraction"
            else score(case, json.dumps(outcome["verified_facts"]))
        )
        rows.append((case, raw, guarded, outcome))
    return {
        "cache": str(path),
        "phase": identity.get("phase"),
        "overall": summarize(rows, len(cases)),
        "strata": {
            stratum: summarize(
                [row for row in rows if row[0].stratum == stratum],
                sum(case.stratum == stratum for case in cases.values()),
            ) for stratum in ("complete", "partial")
        },
    }


def check_prompt(prompt, args):
    if not prompt.strip():
        raise ValueError("provide a request on stdin")
    if args.raw_output is not None:
        raw_output = args.raw_output.read_text(encoding="utf-8")
    else:
        case = Case("stdin", 1, "extraction", "", [
            {"role": "system", "content": extract.SYSTEM_PROMPT},
            {"role": "user", "content": prompt},
        ], EMPTY_FACTS)
        completion = complete(case, args.port, 60)
        raw_output = completion["raw_output"] if completion["finish_reason"] == "stop" else None
    return assess(prompt, raw_output)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    check = commands.add_parser("check", help="read one user request from stdin")
    source = check.add_mutually_exclusive_group(required=True)
    source.add_argument("--raw-output", type=Path, help="read the model response from a local JSON file")
    source.add_argument("--port", type=int, help="opt in to a llama.cpp server listening on 127.0.0.1")
    replay = commands.add_parser("replay", help="evaluate saved raw responses without a model")
    replay.add_argument("--dataset", type=Path, default=DEFAULT_DATA, help="mixed holdout JSONL")
    replay.add_argument("--cache", type=Path, action="append", required=True, help="extraction SQLite cache, repeatable")
    args = parser.parse_args(argv)
    try:
        if args.command == "check":
            if args.port is not None and not 1 <= args.port <= 65535:
                raise ValueError("port must be between 1 and 65535")
            report = check_prompt(sys.stdin.read(), args)
        else:
            cases, digest = load_cases(args.dataset)
            extraction = {case.id: case for case in cases if case.task == "extraction"}
            report = {"dataset_sha256": digest, "runs": [replay_cache(path, extraction, digest) for path in args.cache]}
    except (OSError, ValueError, KeyError, TypeError, sqlite3.Error, http.client.HTTPException) as error:
        parser.exit(1, f"{parser.prog}: {error}\n")
    print(json.dumps(report, indent=2, allow_nan=False))


if __name__ == "__main__":
    main()
