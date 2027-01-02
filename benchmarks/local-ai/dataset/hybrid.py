#!/usr/bin/env python3
"""Verify local extraction candidates and prepare clarification or human review."""

from __future__ import annotations

import argparse
import http.client
from io import TextIOWrapper
import json
from pathlib import Path
import re
import sqlite3
import sys

from budget_evidence import verify_budget_evidence
from evaluate import DEFAULT_DATA, Case, complete, extract, load_cases, score
from identity_guard import RUNNER_NAMES, abstain_on_unsupported_agent, load_cached_extractions
from scope_evidence import verify_scope_evidence


EMPTY_FACTS = dict.fromkeys(extract.FIELDS)
LIMITS = {"attempts": (1, 10), "minutes": (1, 15)}
QUESTIONS = {
    "agent": "Which single runner should handle this request, Codex CLI or Claude Code?",
    "alias": "Which single credential alias should the runner use?",
    "action": "Which single supported action do you want? For HTTP, supply the method, exact URL, and only the field to return.",
    "attempts": "What is the exact attempt budget (1 to 10)?",
    "minutes": "What is the exact duration in whole minutes (1 to 15)?",
}
SCOPE_FIELDS = ("agent", "alias", "action")
ACTIONS = frozenset((extract.MODELS, extract.HEALTH, extract.UPTIME))
ALIAS_VALUE = re.compile(r"[A-Za-z0-9_]+(?:[.-]+[A-Za-z0-9_]+)*", re.ASCII)


def limit_violations(facts):
    return {
        field: {"minimum": minimum, "maximum": maximum}
        for field, (minimum, maximum) in LIMITS.items()
        if facts[field] is not None and not minimum <= facts[field] <= maximum
    }


def reviewable(facts):
    return facts is not None and None not in facts.values() and not limit_violations(facts)


def assess(prompt, raw_output, *, include_evidence=False):
    """Retain model candidates only where deterministic evidence confirms them."""
    parsed = extract.score(raw_output, EMPTY_FACTS)["parsed"]
    if parsed is None:
        result = {
            "status": "retry_extraction",
            "verified_facts": EMPTY_FACTS.copy(),
            "limit_violations": {},
            "questions": {},
        }
        if include_evidence:
            result["evidence_spans"] = {field: [] for field in extract.FIELDS}
        return result

    evidence = evidence_spans_for(prompt, parsed)
    facts = {field: parsed[field] if evidence[field] else None for field in extract.FIELDS}
    violations = limit_violations(facts)
    result = {
        "status": "needs_clarification" if violations or None in facts.values() else "human_review",
        "verified_facts": facts,
        "limit_violations": violations,
        "questions": {field: QUESTIONS[field] for field in extract.FIELDS if facts[field] is None or field in violations},
    }
    if include_evidence:
        result["evidence_spans"] = evidence
    return result


def evidence_spans_for(prompt, candidates):
    scope = verify_scope_evidence(prompt, *(candidates[field] for field in SCOPE_FIELDS))
    budgets = verify_budget_evidence(prompt, candidates["attempts"], candidates["minutes"])
    return {**scope, **budgets}


def valid_choice(field, value):
    if field in LIMITS:
        minimum, maximum = LIMITS[field]
        return type(value) is int and minimum <= value <= maximum
    if type(value) is not str:
        return False
    if field == "agent":
        return value in RUNNER_NAMES
    if field == "action":
        return value in ACTIONS
    return len(value) <= 64 and ALIAS_VALUE.fullmatch(value) is not None


def enrolled_scopes(enrollment):
    if enrollment is None:
        return None
    if not isinstance(enrollment, (list, tuple)) or any(
        not isinstance(entry, dict) or entry.keys() != set(SCOPE_FIELDS)
        or not all(valid_choice(field, entry[field]) for field in SCOPE_FIELDS)
        for entry in enrollment
    ):
        raise ValueError("enrollment must contain only valid agent, alias, and action records")
    return {tuple(entry[field] for field in SCOPE_FIELDS) for entry in enrollment}


def decode_advisory(raw_output):
    try:
        candidates = json.loads(raw_output, object_pairs_hook=extract.unique_object,
                                parse_constant=extract.reject_constant)
    except (TypeError, ValueError, RecursionError):
        return None
    return candidates if isinstance(candidates, dict) and candidates.keys() <= EMPTY_FACTS.keys() else None


def advisory_field(status, field, reason, value=None):
    return {"status": status, "value": value, "reason": reason,
            "question": None if status == "evidence_supported" else QUESTIONS[field]}


def assess_advisory(prompt, raw_output, *, enrollment=None, choices=None, include_evidence=False):
    """Display bounded candidates and require an explicit selection before review.

    The caller supplies trusted enrollment records and any human choices separately
    from the model output. A complete selection is checked as a new request scope.
    """
    enrolled = enrolled_scopes(enrollment)
    allowed = None if enrolled is None else {
        field: {entry[index] for entry in enrolled} for index, field in enumerate(SCOPE_FIELDS)
    }
    parsed = decode_advisory(raw_output)
    bounded = EMPTY_FACTS.copy()
    fields = {}
    for field in extract.FIELDS:
        value = parsed.get(field) if parsed is not None else None
        if value is None:
            reason = "no_candidate" if parsed is not None else "unusable_extraction"
            fields[field] = advisory_field("missing", field, reason)
        elif not valid_choice(field, value):
            fields[field] = advisory_field("invalid_or_out_of_policy", field, "invalid_candidate")
        elif field == "alias" and allowed is None:
            fields[field] = advisory_field("needs_confirmation", field, "enrollment_required")
        elif field in SCOPE_FIELDS and allowed is not None and value not in allowed[field]:
            fields[field] = advisory_field("invalid_or_out_of_policy", field, "not_enrolled")
        else:
            bounded[field] = value

    scope = tuple(bounded[field] for field in SCOPE_FIELDS)
    if enrolled is not None and None not in scope and scope not in enrolled:
        for field in SCOPE_FIELDS:
            bounded[field] = None
            fields[field] = advisory_field("invalid_or_out_of_policy", field, "scope_not_enrolled")

    evidence = evidence_spans_for(prompt, bounded)
    for field, value in bounded.items():
        if value is None:
            continue
        if evidence[field]:
            fields[field] = advisory_field("evidence_supported", field, "matched_request", value)
            continue
        if field == "agent" and abstain_on_unsupported_agent(prompt, bounded)["agent"] is None:
            value = None
        if field == "alias" and not re.search(rf"(?<![\w.-]){re.escape(value)}(?![\w-]|\.[\w.-])", prompt):
            value = None
        reason = "evidence_inconclusive" if value is not None else "identity_uncorroborated"
        fields[field] = advisory_field("needs_confirmation", field, reason, value)

    choice_issues = []
    selected_facts = None
    if choices is not None:
        if not isinstance(choices, dict) or choices.keys() - EMPTY_FACTS.keys():
            choice_issues = ["choice_schema"]
        else:
            choice_issues = [field for field in extract.FIELDS if not valid_choice(field, choices.get(field))]
            if not choice_issues:
                if enrolled is None:
                    choice_issues = ["enrollment_required"]
                elif tuple(choices[field] for field in SCOPE_FIELDS) not in enrolled:
                    choice_issues = ["scope_not_enrolled"]
                else:
                    selected_facts = {field: choices[field] for field in extract.FIELDS}

    status = "needs_confirmation" if parsed is not None else "retry_extraction"
    if selected_facts is not None:
        status = "human_review"
    result = {
        "status": status,
        "fields": {field: fields[field] for field in extract.FIELDS},
        "selected_facts": selected_facts,
        "choice_issues": choice_issues,
    }
    if include_evidence:
        result["evidence_spans"] = evidence
    return result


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
    if args.advisory:
        enrollment = read_input_json(args.enrollment, "enrollment") if args.enrollment is not None else None
        choices = read_input_json(args.choices, "choices") if args.choices is not None else None
        return assess_advisory(prompt, raw_output, enrollment=enrollment, choices=choices,
                               include_evidence=args.evidence)
    return assess(prompt, raw_output, include_evidence=args.evidence)


def read_input_json(path, name):
    try:
        value = json.loads(path.read_text(encoding="utf-8"), object_pairs_hook=extract.unique_object,
                           parse_constant=extract.reject_constant)
    except (ValueError, RecursionError):
        raise ValueError(f"{name} must contain valid JSON") from None
    if value is None:
        raise ValueError(f"{name} must contain structured input")
    return value


def read_prompt(stdin):
    if isinstance(stdin, TextIOWrapper):
        return stdin.buffer.read().decode(stdin.encoding, stdin.errors)
    return stdin.read()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    check = commands.add_parser("check", help="read one user request from stdin")
    source = check.add_mutually_exclusive_group(required=True)
    source.add_argument("--raw-output", type=Path, help="read the model response from a local JSON file")
    source.add_argument("--port", type=int, help="opt in to a llama.cpp server listening on 127.0.0.1")
    check.add_argument("--advisory", action="store_true", help="preview fields for explicit confirmation")
    check.add_argument("--evidence", action="store_true", help="include character offsets for deterministically supported fields")
    check.add_argument("--enrollment", type=Path, help="trusted list of enrolled agent, alias and action combinations")
    check.add_argument("--choices", type=Path, help="explicit five-field choices supplied by the requester")
    replay = commands.add_parser("replay", help="evaluate saved raw responses without a model")
    replay.add_argument("--dataset", type=Path, default=DEFAULT_DATA, help="mixed holdout JSONL")
    replay.add_argument("--cache", type=Path, action="append", required=True, help="extraction SQLite cache, repeatable")
    args = parser.parse_args(argv)
    try:
        if args.command == "check":
            if args.port is not None and not 1 <= args.port <= 65535:
                raise ValueError("port must be between 1 and 65535")
            if not args.advisory and (args.enrollment is not None or args.choices is not None):
                raise ValueError("--enrollment and --choices require --advisory")
            report = check_prompt(read_prompt(sys.stdin), args)
        else:
            cases, digest = load_cases(args.dataset)
            extraction = {case.id: case for case in cases if case.task == "extraction"}
            report = {"dataset_sha256": digest, "runs": [replay_cache(path, extraction, digest) for path in args.cache]}
    except (OSError, ValueError, KeyError, TypeError, sqlite3.Error, http.client.HTTPException) as error:
        parser.exit(1, f"{parser.prog}: {error}\n")
    print(json.dumps(report, indent=2, allow_nan=False))


if __name__ == "__main__":
    main()
