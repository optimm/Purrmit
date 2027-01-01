#!/usr/bin/env python3
"""Derive Phase 4 field statuses from Phase 2 training records and metadata.

Present means the record supplies an explicit extractable value. Registration
and budget policy do not affect presence. Missing means no value was supplied
for this request or an essential action component is missing. Conflicting
means there are competing current claims for a field. A JSON null masks
unresolved proposals, intentional multiple selections, unsupported operations
or runners, and unusable quantities; the unaffected fields keep their labels.

Phase 2 has no action contradiction intervention. To give the action head
examples of that class, replace some complete rows with two conflicting action
claims. The source ID is retained as a prefix and the original prompt is
excluded, so the source and its derivative cannot cross a training split.
"""

from __future__ import annotations

import argparse
from collections import Counter
from hashlib import sha256
from itertools import zip_longest
import json
from pathlib import Path

from generate import ROOT, write_jsonl
import targeted
from training import normalize


DEFAULT_OUTPUT = ROOT / "planning/local-ai-data/expanded/phase4/train.jsonl"
ACTION_CONFLICT_COUNT = 300
ACTION_CONFLICT_GROUP = "synthetic_action_conflict"
FIELDS = targeted.FIELDS
INTERVENTION_LABELS = {
    "omitted": "missing",
    "unspecified": "missing",
    "two_missing": "missing",
    "missing_method": "missing",
    "missing_url": "missing",
    "missing_scope": "missing",
    "runner_mention": "missing",
    "alias_mention": "missing",
    "noncredential_alias": "missing",
    "conflicting_runner": "conflicting",
    "conflicting_alias": "conflicting",
    "conflicting_attempts": "conflicting",
    "conflicting_minutes": "conflicting",
    "unregistered_alias": "present",
    "over_cap": "present",
    "over_duration": "present",
    "alternatives": None,
    "unsupported_runner": None,
    "multiple_runners": None,
    "multiple_aliases": None,
    "wrong_method": None,
    "wrong_url": None,
    "expanded_scope": None,
    "unsupported_action": None,
    "multiple_actions": None,
    "unbounded_attempts": None,
    "fractional_attempts": None,
    "relative_attempts": None,
    "fractional_minutes": None,
    "open_expiry": None,
    "relative_expiry": None,
}
ACTION_CONFLICTS = (
    'The two reviewers gave conflicting instructions for the action. One wrote "{first}". '
    'The other wrote "{second}". Both entries are marked current.',
    'Two notes disagree about the one operation to run. The first says "{first}". '
    'The second says "{second}". Neither note supersedes the other.',
    'The review card says to {first}. A separate current approval note for this same task '
    'says to {second} instead. Both notes still apply to this request.',
    'There are two current handoff instructions for the same action. The shift lead wrote '
    '"{first}". The reviewer insists it should instead "{second}".',
    'The action field in one current draft says to {first}. The other current draft for '
    'this same job says to {second} instead. The drafts disagree.',
    'The reviewer and requester disagree about what this request should do. One says to '
    '{first}. The other says to {second}. Both instructions are still marked final.',
)


def label_fields(values, metadata):
    identifier = metadata["id"]
    if set(values) != set(FIELDS):
        raise ValueError(f"{identifier}: unexpected extraction fields")

    expected_nulls = set()
    labels = dict.fromkeys(FIELDS, "present")
    field = metadata.get("field")
    if field is not None and metadata.get("variant") != "valid":
        intervention = metadata["intervention"]
        if field not in FIELDS or intervention not in INTERVENTION_LABELS:
            raise ValueError(f"{identifier}: unexpected intervention {field}/{intervention}")
        labels[field] = INTERVENTION_LABELS[intervention]
        if labels[field] != "present":
            expected_nulls.add(field)
        if intervention == "two_missing":
            other = targeted.JOINT_OMISSIONS[field]
            labels[other] = "missing"
            expected_nulls.add(other)

    nulls = {field for field, value in values.items() if value is None}
    if nulls != expected_nulls:
        raise ValueError(f"{identifier}: intervention does not match extraction labels")
    return labels


def training_records(source):
    manifest = json.loads((source / "manifest.json").read_text(encoding="utf-8"))
    if manifest["source"] != targeted.SOURCE:
        raise ValueError(f"{source}: expected Phase 2 targeted data")
    split = manifest["splits"]["train"]
    names = ("train.jsonl", "train.metadata.jsonl")
    record_data, metadata_data = ((source / name).read_bytes() for name in names)
    for name, data in zip(names, (record_data, metadata_data)):
        if sha256(data).hexdigest() != split["sha256"][name]:
            raise ValueError(f"{source / name}: does not match the training manifest")

    lines = zip_longest(record_data.splitlines(), metadata_data.splitlines())
    count = 0
    for count, (record_line, metadata_line) in enumerate(lines, 1):
        if record_line is None or metadata_line is None:
            raise ValueError(f"{source}: record and metadata counts differ")
        record, metadata = json.loads(record_line), json.loads(metadata_line)
        if (metadata["line"] != count or metadata["task_line"] != count
                or metadata["source"] != targeted.SOURCE or metadata["task"] != "extraction"):
            raise ValueError(f"{source}: unexpected metadata at line {count}")
        _, user, assistant = record["messages"]
        if user["role"] != "user" or assistant["role"] != "assistant":
            raise ValueError(f"{source}: unexpected message roles at line {count}")
        yield user["content"], json.loads(assistant["content"]), metadata

    if count != split["rows"]:
        raise ValueError(f"{source}: record count does not match the training manifest")


def contradictory_prompt(prompt, action, digest):
    (clause, first), = (
        (frame.format(value=wording), wording)
        for frame in targeted.PHRASES["action"]
        for wording in targeted.ACTION_TEXT[action]
        if frame.format(value=wording) in prompt
    )
    alternatives = tuple(other for other in targeted.ACTION_TEXT if other != action)
    wordings = targeted.ACTION_TEXT[alternatives[digest[1] % len(alternatives)]]
    second = wordings[digest[2] % len(wordings)]
    if digest[3] % 2:
        first, second = second, first
    conflict = ACTION_CONFLICTS[digest[4] % len(ACTION_CONFLICTS)].format(first=first, second=second)
    return prompt.replace(clause, conflict, 1)


def build(records, action_conflicts=ACTION_CONFLICT_COUNT):
    rows = []
    complete = []
    seen_ids = set()
    seen_prompts = set()
    for prompt, values, metadata in records:
        identifier = metadata["id"]
        prompt_key = normalize(prompt)
        if identifier in seen_ids or prompt_key in seen_prompts:
            raise ValueError(f"{identifier}: duplicate training ID or prompt")
        seen_ids.add(identifier)
        seen_prompts.add(prompt_key)
        group = metadata["group"]
        if group == "valid_conversational":
            digest = sha256(identifier.encode("utf-8")).digest()
            complete.append((digest, len(rows), values["action"]))
        rows.append({
            "id": identifier,
            "prompt": prompt,
            "labels": label_fields(values, metadata),
            "pair_id": metadata.get("pair_id"),
            "group": group,
        })

    added = 0
    for digest, index, action in sorted(complete):
        if added == action_conflicts:
            break
        source = rows[index]
        prompt = contradictory_prompt(source["prompt"], action, digest)
        prompt_key = normalize(prompt)
        if prompt_key in seen_prompts:
            continue
        seen_prompts.add(prompt_key)
        rows[index] = dict(
            source, id=source["id"] + "/action-conflict", prompt=prompt,
            labels=dict(source["labels"], action="conflicting"), group=ACTION_CONFLICT_GROUP,
        )
        added += 1
    if added != action_conflicts:
        raise ValueError(f"could only generate {added} of {action_conflicts} action contradictions")
    return rows


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, default=targeted.DEFAULT_OUTPUT)
    parser.add_argument("--output", type=Path, default=DEFAULT_OUTPUT)
    args = parser.parse_args(argv)
    rows = build(training_records(args.source))
    digest = write_jsonl(args.output, rows)
    counts = {field: Counter(row["labels"][field] for row in rows) for field in FIELDS}
    summary = {"rows": len(rows), "sha256": digest, "labels": counts}
    print(json.dumps(summary, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
