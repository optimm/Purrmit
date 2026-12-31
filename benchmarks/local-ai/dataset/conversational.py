#!/usr/bin/env python3
"""Rewrite part of the canonical extraction training split as informal requests."""

import argparse
from collections import Counter, defaultdict
from itertools import zip_longest
import json
from pathlib import Path
import random
import re

import training
from generate import extract, write_jsonl

OUTPUT = training.DEFAULT_OUTPUT.parent / "conversational" / "train"
FIELDS = extract.FIELDS
FIELDS_ONLY = {
    "agent": ("I'd put {text} on this.", "Please have {text} handle it.", "{text} is the runner."),
    "alias": ("The credential alias to use is {text}.", "For the credential, use the alias {text}.",
              "I've got {text} down as the credential alias."),
    "action": ("What I need is for it to {text}.", "Could it {text}?", "The job here is to {text}."),
    "attempts": ("Cut it off once it's used {text}.", "No more than {text}.", "Cap it at {text}."),
    "minutes": ("It should expire after {text}.", "Give it {text} before it expires.",
                "The access window is {text}."),
}
OMISSIONS = {
    "agent": ("I haven't picked who'll run it.", "I'll let you know which runner later."),
    "alias": ("I still owe you the alias.", "I don't have the credential alias nailed down yet."),
    "action": ("I still need to pin down the job.", "I'll come back with what it should do."),
    "attempts": ("I haven't decided how many goes it gets.", "I'll set the call cap later."),
    "minutes": ("I haven't worked out when this should expire.", "I'll tell you how long it gets later."),
}
ALTERNATIVES = {
    "agent": ("I'm torn between {first} and {second} for the runner.",
              "Runner-wise, it's {first} or {second}. Still thinking."),
    "alias": ("The credential alias could be {first}; I'm also considering {second}.",
              "I'm split between {first} and {second} for the credential alias."),
    "attempts": ("I haven't picked a cap yet. I'm between {first} and {second}.",
                 "For the cap, I'm weighing {first} against {second}."),
    "minutes": ("I might leave access open for {first}, or go with {second}.",
                "We're still debating whether the window should be {first} or {second}."),
}
CHOICES = re.compile(r"either (.+) or (.+), pending my choice|(.+) or (.+); I haven't decided")
HTTP_GAPS = {
    "missing_method": (
        "hit {url} and tell me just {scope}",
        "reach out to {url} and keep the result to {scope}",
    ),
    "missing_url": (
        "send a {method} request and give me nothing beyond {scope}",
        "use {method} and report {scope} alone",
    ),
    "missing_scope": (
        "hit {url} with {method}",
        "make a {method} call to {url} and see what comes back",
    ),
}
RUNNER_AND_ACTION = (
    "Can {agent} {action}?",
    "I'd like {agent} to {action}.",
    "{agent} is who I want to {action}.",
)
RUNNER_ACTION_ALIAS = (
    "Could {agent} {action} using the credential alias {alias}?",
    "With the credential alias {alias}, can {agent} {action}?",
    "I'd like to {action}. Have {agent} handle that with the alias {alias}.",
)
BUDGET = (
    "Let it run for {minutes}, with no more than {attempts}.",
    "Give it {attempts} total. The window is {minutes}.",
    "It's good for {minutes}, up to {attempts}.",
    "Close it out after {minutes}. And stop at {attempts} if it gets there first.",
)
UNLIMITED = ("I don't want a cap on the number of calls.", "Let it take as many tries as it needs.",
             "There's no hard ceiling on attempts.")


def render(request, category, rng):
    """Keep the source facts and exceptional scope, varying phrasing and order."""
    phrases = []
    fields = {field: getattr(request, field) for field in FIELDS}
    grouped = set()
    if fields["agent"].value is not None and fields["action"].value is not None and rng.randrange(3) != 0:
        template = RUNNER_AND_ACTION
        grouped = {"agent", "action"}
        if fields["alias"].value is not None and rng.randrange(3) != 0:
            template = RUNNER_ACTION_ALIAS
            grouped.add("alias")
        phrases.append(rng.choice(template).format(**{key: fields[key].text for key in grouped}))
    if fields["attempts"].value is not None and fields["minutes"].value is not None and rng.randrange(3) != 0:
        phrases.append(rng.choice(BUDGET).format(attempts=fields["attempts"].text, minutes=fields["minutes"].text))
        grouped.update(("attempts", "minutes"))

    for field in FIELDS:
        if field in grouped:
            continue
        fact = fields[field]
        text = fact.text
        if text in training.MISSING[field]:
            if rng.randrange(2) == 0:
                phrases.append(rng.choice(OMISSIONS[field]))
            continue
        if category == f"ambiguous_{field}":
            match = CHOICES.fullmatch(text)
            if match is None:
                raise ValueError(f"unrecognized alternative for {field}: {text}")
            first, second = [choice for choice in match.groups() if choice is not None]
            phrases.append(rng.choice(ALTERNATIVES[field]).format(first=first, second=second))
            continue
        if field == "action" and category in HTTP_GAPS:
            endpoint = next(details for details in training.ENDPOINTS[1:] if all(
                part in text for name, part in zip(("method", "url", "scope"), details)
                if category != f"missing_{name}"
            ))
            method, url, scope = endpoint
            text = rng.choice(HTTP_GAPS[category]).format(method=method, url=url, scope=scope)
        if field == "attempts" and category == "unlimited_attempts":
            phrases.append(rng.choice(UNLIMITED))
            continue
        phrases.append(rng.choice(FIELDS_ONLY[field]).format(text=text))
    rng.shuffle(phrases)
    if request.note:
        phrases.append(request.note)
    return " ".join(phrases)


def read_canonical(source):
    manifest = json.loads((source / "manifest.json").read_text(encoding="utf-8"))
    requests = {}
    replay = training.catalog_rows(manifest["seed"], extraction_requests=requests)
    rows = []
    task_lines = Counter()
    with (source / "train.jsonl").open(encoding="utf-8") as records, (
        source / "train.metadata.jsonl"
    ).open(encoding="utf-8") as metadata:
        for line, (record, meta, expected) in enumerate(zip_longest(records, metadata, replay), 1):
            if record is None or meta is None or expected is None:
                raise ValueError(f"canonical training and replay lengths differ at row {line}")
            row, item = json.loads(record), json.loads(meta)
            expected_row, expected_item = expected
            task = expected_item["task"]
            task_lines[task] += 1
            if row != expected_row or item != dict(expected_item, line=line, task_line=task_lines[task]):
                raise ValueError(f"canonical training and replay differ at row {line}")
            rows.append((row, item))
    return rows, requests, manifest


def rewrite(rows, requests, seed):
    rng = random.Random(seed)
    seen = set()
    groups = defaultdict(list)
    for index, (row, meta) in enumerate(rows):
        key = training.normalize(row["messages"][1]["content"])
        if key in seen:
            raise ValueError(f"duplicate canonical training prompt at row {meta['line']}")
        seen.add(key)
        if meta["task"] == "extraction":
            groups[meta["category"], meta["family"]].append(index)

    output = list(rows)
    changed = Counter()
    for (category, _family), indices in sorted(groups.items()):
        rng.shuffle(indices)
        for index in indices[:len(indices) // 2]:
            row, meta = rows[index]
            request = requests[meta["id"]]
            for _ in range(100):
                prompt = render(request, category, rng)
                key = training.normalize(prompt)
                if key not in seen:
                    seen.add(key)
                    messages = list(row["messages"])
                    messages[1] = dict(messages[1], content=prompt)
                    output[index] = (dict(row, messages=messages), meta)
                    changed[category] += 1
                    break
            else:
                raise ValueError(f"could not render a unique training prompt for {meta['id']}")
    return output, changed


def generate(source, output):
    if source.resolve() == output.resolve():
        raise ValueError("the conversational and canonical training directories must differ")
    rows, requests, manifest = read_canonical(source)
    rewritten, changed = rewrite(rows, requests, seed=manifest["seed"])
    hashes = {
        "train.jsonl": write_jsonl(output / "train.jsonl", (row for row, _ in rewritten)),
        "train.metadata.jsonl": write_jsonl(output / "train.metadata.jsonl", (item for _, item in rewritten)),
    }
    for task in manifest["tasks"]:
        name = f"{task}/train.jsonl"
        hashes[name] = write_jsonl(output / name, (row for row, item in rewritten if item["task"] == task))

    split = manifest["splits"]["train"]
    manifest["conversational_extraction"] = {
        "canonical_sha256": split["sha256"], "rewritten_rows": sum(changed.values()),
        "rewritten_categories": dict(changed),
    }
    split["sha256"] = hashes
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return manifest["conversational_extraction"]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, default=training.DEFAULT_OUTPUT)
    parser.add_argument("--output", type=Path, default=OUTPUT)
    args = parser.parse_args(argv)
    result = generate(args.source, args.output)
    print(f"Rewrote {result['rewritten_rows']} extraction rows across {len(result['rewritten_categories'])} categories.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
