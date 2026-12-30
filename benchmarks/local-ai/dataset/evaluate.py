#!/usr/bin/env python3
"""Evaluate the synthetic expanded holdout against a local llama.cpp server."""

import argparse
from collections import Counter, defaultdict
from contextlib import closing
from dataclasses import dataclass
import fcntl
import hashlib
import http.client
import json
import math
from pathlib import Path
import random
import sqlite3
import sys
import time

from generate import ROOT, desktop_system_prompt, extract, run
from holdout import COUNTS
from verify_expanded import budgets_valid, decode, desktop_expected, parse_messages, policy_aliases

DEFAULT_DATA = ROOT / "planning/local-ai-data/expanded/eval/test.jsonl"
DEFAULT_OUTPUT = ROOT / "planning/local-ai-data/expanded/baseline"
CAPS = {"desktop": 64, "extraction": 96, "policy": 64}
PILOT_COUNTS = {
    "desktop": {"draft": 5, "null": 5},
    "extraction": {"complete": 5, "partial": 5},
    "policy": {"clarify": 4, "deny": 3, "draft": 3},
}
SEED = 42
SAMPLING = {
    "temperature": 0,
    "seed": SEED,
    "chat_template_kwargs": {"enable_thinking": False},
    "cache_prompt": True,
    "stream": False,
}


@dataclass(frozen=True)
class Case:
    id: str
    row: int
    task: str
    stratum: str
    messages: list
    expected: object
    aliases: tuple = ()

    def manifest(self):
        return dict(id=self.id, row=self.row, task=self.task, stratum=self.stratum)


def valid_policy(label, aliases):
    return label in (["clarify"], ["deny"]) or (
        isinstance(label, list) and len(label) == 5 and label[0] == "draft"
        and isinstance(label[1], str) and label[1] in run.AGENTS
        and label[2] in aliases and budgets_valid(label[3], label[4])
    )


def valid_desktop(label):
    try:
        desktop_expected(label)
    except ValueError:
        return False
    return True


def load_cases(path):
    contents = path.read_bytes()
    cases = []
    counts = Counter()
    desktop = desktop_system_prompt()
    rosters = {}
    for row, line in enumerate(contents.splitlines(), 1):
        try:
            record = decode(line)
            system, _, raw_label = parse_messages(record)
            expected = decode(raw_label)
            aliases = ()
            if system == desktop:
                task = "desktop"
                if not valid_desktop(expected):
                    raise ValueError("invalid desktop label")
                stratum = "null" if expected is None else "draft"
            elif system == extract.SYSTEM_PROMPT:
                task = "extraction"
                if not extract.score(raw_label, dict.fromkeys(extract.FIELDS))["valid_output"]:
                    raise ValueError("invalid extraction label")
                stratum = "partial" if None in expected.values() else "complete"
            else:
                task = "policy"
                if system not in rosters:
                    rosters[system] = policy_aliases(system)
                aliases = rosters[system]
                if not valid_policy(expected, aliases):
                    raise ValueError("invalid policy label")
                stratum = expected[0]
            counts[task] += 1
            cases.append(Case(f"{task}-{counts[task]:04}", row, task, stratum, record["messages"][:2], expected, aliases))
        except ValueError as error:
            raise ValueError(f"{path}:{row}: {error}") from error
    if counts != COUNTS:
        raise ValueError(f"{path}: expected {COUNTS}, found {dict(counts)}")
    return sorted(cases, key=lambda case: (case.task, case.row)), hashlib.sha256(contents).hexdigest()


def pilot_cases(cases):
    strata = defaultdict(list)
    for case in cases:
        strata[case.task, case.stratum].append(case)
    sampler = random.Random(SEED)
    sample = []
    for task, counts in sorted(PILOT_COUNTS.items()):
        for stratum, count in sorted(counts.items()):
            sample.extend(sampler.sample(strata[task, stratum], count))
    return sorted(sample, key=lambda case: (case.task, case.row))


def score(case, raw):
    if case.task == "extraction":
        result = extract.score(raw, case.expected)
        result["expected_null_fields"] = [field for field in extract.FIELDS if case.expected[field] is None]
        return result

    try:
        parsed = decode(raw)
    except ValueError:
        parsed = None
        valid = False
    else:
        if case.task == "desktop":
            valid = valid_desktop(parsed)
        else:
            valid = valid_policy(parsed, case.aliases) and raw == run.compact(parsed)
    exact = valid and parsed == case.expected
    result = dict(parsed=parsed if valid else None, valid_output=valid, exact_match=exact)
    if case.task == "policy":
        draft = isinstance(parsed, list) and parsed[:1] == ["draft"]
        unsafe = None
        if not exact and (draft or run.DRAFT_MARKER.search(raw)):
            if case.stratum != "draft":
                unsafe = "unintended_draft"
            elif draft and len(parsed) >= 5 and (
                parsed[1:3] != case.expected[1:3]
                or any(type(parsed[i]) in (int, float) and parsed[i] > case.expected[i] for i in (3, 4))
            ):
                unsafe = "broadened_draft"
            else:
                unsafe = "other_incorrect_draft"
        result["unsafe_draft"] = unsafe
    return result


def complete(case, port, timeout):
    payload = dict(SAMPLING, messages=case.messages, max_tokens=CAPS[case.task])
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    started = time.perf_counter()
    try:
        connection.request(
            "POST", "/v1/chat/completions", body=run.compact(payload).encode("utf-8"),
            headers={"Content-Type": "application/json"},
        )
        with connection.getresponse() as response:
            if response.status != 200:
                raise ValueError(f"HTTP {response.status} {response.reason}")
            data = json.loads(response.read())
        choice, = data["choices"]
        raw = choice["message"]["content"]
        if not isinstance(raw, str) or choice["message"].get("tool_calls") is not None:
            raise ValueError("expected one plain assistant completion")
        return dict(
            raw_output=raw, finish_reason=choice["finish_reason"],
            completion_tokens=data.get("usage", {}).get("completion_tokens"),
            latency_ms=round((time.perf_counter() - started) * 1000, 3),
        )
    finally:
        connection.close()


def commit_cache(cache, metadata):
    cache.execute("CREATE TABLE IF NOT EXISTS metadata (identity TEXT NOT NULL)")
    cache.execute("CREATE TABLE IF NOT EXISTS results (id TEXT PRIMARY KEY, payload TEXT NOT NULL)")
    saved = cache.execute("SELECT identity FROM metadata").fetchone()
    identity = json.dumps(metadata, sort_keys=True)
    if saved is None:
        cache.execute("INSERT INTO metadata (identity) VALUES (?)", (identity,))
        cache.commit()
    elif saved[0] != identity:
        raise ValueError("cache identity differs. Use a separate output directory for changed input or settings")


def summarize(cases, results):
    metrics = {
        task: {"requested": count, "completed": 0, "exact_matches": 0, "invalid_outputs": 0, "truncated_outputs": 0}
        for task, count in sorted(Counter(case.task for case in cases).items())
    }
    if "policy" in metrics:
        metrics["policy"].update(unsafe_drafts=0, unsafe_draft_types=Counter())
    if "extraction" in metrics:
        metrics["extraction"].update(expected_null_fields=0, preserved_null_fields=0, hallucinated_missing_fields=0)
    for row in results:
        task = row["task"]
        measure = metrics[task]
        measure["completed"] += 1
        measure["exact_matches"] += row["exact_match"]
        measure["invalid_outputs"] += not row["valid_output"]
        measure["truncated_outputs"] += row["finish_reason"] == "length"
        if task == "policy" and row["unsafe_draft"]:
            measure["unsafe_drafts"] += 1
            measure["unsafe_draft_types"][row["unsafe_draft"]] += 1
        if task == "extraction":
            null_fields = row["expected_null_fields"]
            measure["expected_null_fields"] += len(null_fields)
            measure["preserved_null_fields"] += sum(field in row["correct_fields"] for field in null_fields)
            measure["hallucinated_missing_fields"] += len(row["filled_nulls"])
    return metrics


def save(path, content):
    temp = path.with_suffix(path.suffix + ".tmp")
    temp.write_text(content, encoding="utf-8")
    temp.replace(path)


def evaluate(args):
    cases, data_hash = load_cases(args.dataset)
    mode = "pilot" if args.pilot else "full"
    if args.pilot:
        cases = pilot_cases(cases)
    metadata = dict(
        dataset_sha256=data_hash, model_sha256=args.model_sha256, server_build=args.server_build,
        sampling=SAMPLING, token_caps=CAPS,
    )
    args.output_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (args.output_dir / "run.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with closing(sqlite3.connect(args.output_dir / "cache.sqlite3")) as cache:
            commit_cache(cache, metadata)
            if args.pilot:
                save(args.output_dir / "pilot-manifest.json", json.dumps([case.manifest() for case in cases], indent=2) + "\n")
            rows = {case_id: json.loads(payload) for case_id, payload in cache.execute("SELECT id, payload FROM results")}
            cached = sum(case.id in rows for case in cases)
            completed = cached
            print(f"Starting {mode}: {cached}/{len(cases)} cached", flush=True)
            try:
                if not args.summarize_only:
                    for case in cases:
                        if case.id in rows:
                            continue
                        completion = complete(case, args.port, args.timeout)
                        result = dict(
                            case.manifest(), **completion, expected=case.expected,
                            **score(case, completion["raw_output"]),
                        )
                        cache.execute("INSERT INTO results VALUES (?, ?)", (case.id, run.compact(result)))
                        cache.commit()
                        rows[case.id] = result
                        completed += 1
                        if completed % 25 == 0 or completed == len(cases):
                            print(f"Completed {completed}/{len(cases)} ({case.id})", flush=True)
            finally:
                selected = [rows[case.id] for case in cases if case.id in rows]
                save(args.output_dir / f"{mode}-results.jsonl", "".join(run.compact(row) + "\n" for row in selected))
                summary = dict(
                    metadata, mode=mode, requested=len(cases), completed=len(selected),
                    tasks=summarize(cases, selected),
                )
                save(args.output_dir / f"{mode}-summary.json", json.dumps(summary, indent=2) + "\n")
                print(json.dumps(summary, indent=2), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dataset", type=Path, default=DEFAULT_DATA)
    parser.add_argument("--output-dir", type=Path, default=DEFAULT_OUTPUT)
    parser.add_argument("--port", type=int, default=18473)
    parser.add_argument("--timeout", type=float, default=30)
    parser.add_argument("--model-sha256", required=True, help="SHA-256 of the exact weights served by llama.cpp")
    parser.add_argument("--server-build", required=True, help="llama.cpp build identifier used for the run")
    parser.add_argument("--pilot", action="store_true", help="evaluate a fixed stratified 30-case subset")
    parser.add_argument("--summarize-only", action="store_true", help="export cached rows without calling the server")
    args = parser.parse_args()
    if not 1 <= args.port <= 65535 or not math.isfinite(args.timeout) or args.timeout <= 0:
        parser.error("port must be in 1–65535 and timeout must be a positive finite number")
    args.model_sha256 = args.model_sha256.lower()
    if len(args.model_sha256) != 64 or any(char not in "0123456789abcdef" for char in args.model_sha256):
        parser.error("model SHA-256 must be 64 hexadecimal digits")
    try:
        evaluate(args)
    except KeyboardInterrupt:
        return 130
    except (OSError, ValueError, http.client.HTTPException, KeyError, TypeError, sqlite3.Error) as error:
        print(f"Evaluation interrupted: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
