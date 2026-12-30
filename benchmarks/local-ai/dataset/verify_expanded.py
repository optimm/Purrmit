#!/usr/bin/env python3
"""Verify expanded chat datasets against benchmark contracts and the Go gate."""
import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from tempfile import TemporaryDirectory
import unicodedata

from generate import BENCHMARK, ROOT, desktop_system_prompt, extract, run

DEFAULT_ROOT = ROOT / "planning/local-ai-data/expanded"
LEGACY = ("models-key", "health-key", "uptime-key")
ACTIONS = (extract.MODELS, extract.HEALTH, extract.UPTIME)
UNITS = ("zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
         "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen",
         "seventeen", "eighteen", "nineteen")
TENS = ("", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety")
AGENTS = {"codex": "codex cli", "claude": "claude code"}
EXPECTED = {
    "train": {"desktop/draft": 2400, "desktop/null": 1600, "policy/draft": 1000,
              "policy/clarify": 1000, "policy/deny": 1000, "extraction": 3000},
    "eval": {"desktop/draft": 400, "desktop/null": 400, "policy/draft": 200,
             "policy/clarify": 200, "policy/deny": 200, "extraction": 600},
}

GO_TEST = r"""
package main

import (
    "bufio"
    "encoding/json"
    "os"
    "testing"
)

func TestExpandedDatasetGate(t *testing.T) {
    input, err := os.Open(os.Getenv("PURRMIT_EXPANDED_GATE_INPUT"))
    if err != nil {
        t.Fatal(err)
    }
    defer input.Close()
    var rejects, drafts, failures int
    scanner := bufio.NewScanner(input)
    scanner.Buffer(make([]byte, 64 * 1024), 1024 * 1024)
    for scanner.Scan() {
        var row struct {
            Location string
            Prompt string
            Expected *PermissionDraft
        }
        if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
            t.Fatal(err)
        }
        got, ok := explicitPermissionDraft(row.Prompt)
        if ok {
            drafts++
        } else {
            rejects++
        }
        if ok != (row.Expected != nil) || (ok && got != *row.Expected) {
            failures++
            if failures <= 12 {
                t.Errorf("%s: gate returned (%+v, %t), want %+v", row.Location, got, ok, row.Expected)
            }
        }
    }
    if err := scanner.Err(); err != nil {
        t.Fatal(err)
    }
    t.Logf("checked %d desktop rows: %d accepted, %d rejected, %d label mismatches", drafts + rejects, drafts, rejects, failures)
}
"""


def require(condition, message):
    if not condition:
        raise ValueError(message)


def decode(raw):
    return json.loads(raw, object_pairs_hook=extract.unique_object, parse_constant=extract.reject_constant)


def normalize(prompt):
    return " ".join(unicodedata.normalize("NFKC", prompt).casefold().split())


def contains(prompt, literal):
    return re.search(r"(?<!\w)" + re.escape(literal) + r"(?!\w)", prompt) is not None


def alias_present(prompt, alias):
    return re.search(r"(?<![\w-])" + re.escape(alias) + r"(?![\w-])", prompt) is not None


def number_present(prompt, value):
    if contains(prompt, str(value)):
        return True
    tens, units = divmod(abs(value), 10)
    if tens < 2:
        spelling = UNITS[abs(value)]
    elif tens < len(TENS):
        spelling = TENS[tens] + ("-" + UNITS[units] if units else "")
    else:
        return False
    if value < 0:
        spelling = "minus " + spelling
    return contains(prompt, spelling) or contains(prompt, spelling.replace("-", " "))


def old_prompts(desktop_prompt):
    prompts = {normalize(case["prompt"]): case["id"]
               for case in run.load_cases(BENCHMARK / "cases.jsonl")}
    prompts.update({normalize(prompt): "legacy policy demonstration" for prompt, _ in run.DEMONSTRATIONS})
    prompts.update({normalize(prompt): "legacy extraction case" for prompt, _ in extract.NOVEL})
    prompts.update({normalize(line.split(" => ", 1)[0]): "desktop prompt example"
                    for line in desktop_prompt.splitlines() if " => " in line})
    return prompts


def policy_aliases(system):
    aliases = tuple(re.findall(r"^- ([a-z][a-z0-9-]*): ", system, flags=re.MULTILINE))
    require(len(aliases) == len(set(aliases)) == 3, "expected three distinct policy aliases")
    require(set(aliases).isdisjoint(LEGACY), "policy prompt reuses legacy aliases")
    replacements = dict(zip(LEGACY, aliases))
    require(system == re.sub("|".join(LEGACY), lambda match: replacements[match[0]], run.SYSTEM_PROMPT),
            "system differs from the policy benchmark beyond enrollment substitution")
    return aliases


def parse_messages(row):
    require(isinstance(row, dict) and row.keys() == {"messages"}, "expected a messages-only object")
    messages = row["messages"]
    require(isinstance(messages, list) and len(messages) == 3, "expected three chat messages")
    contents = []
    for message, role in zip(messages, ("system", "user", "assistant")):
        require(isinstance(message, dict) and message.keys() == {"role", "content"},
                "expected role/content-only messages")
        require(message["role"] == role, f"expected {role!r} role")
        content = message["content"]
        require(isinstance(content, str) and content.strip(), f"empty or non-string {role} content")
        contents.append(content)
    return contents


def budgets_valid(attempts, minutes):
    return type(attempts) is int and 1 <= attempts <= 10 and type(minutes) is int and 1 <= minutes <= 15


def check_policy(label, aliases, user):
    if label == ["deny"] or label == ["clarify"]:
        return label[0]
    require(isinstance(label, list) and len(label) == 5 and label[0] == "draft", "invalid policy label")
    _, agent, alias, attempts, minutes = label
    require(isinstance(agent, str) and agent in AGENTS and alias in aliases and budgets_valid(attempts, minutes),
            "invalid policy draft values")
    prompt = normalize(user)
    require(contains(prompt, AGENTS[agent]) and alias_present(user, alias),
            "policy draft agent or enrolled alias is absent from request")
    require(number_present(prompt, attempts) and number_present(prompt, minutes),
            "policy draft budget is absent from request")
    check_action(ACTIONS[aliases.index(alias)], prompt)
    return "draft"


def check_action(action, prompt):
    if action == extract.MODELS:
        require(contains(prompt, "openai") and re.search(r"\bmodel(?:s| ids?| identifiers?)\b", prompt),
                "model-list label lacks an explicit OpenAI model reference")
    if action == extract.HEALTH:
        require(re.search(r"https://api\.example\.com/health(?=$|[\s.,;:!)\]]|\?(?:\s|$))", prompt)
                and contains(prompt, "get") and contains(prompt, "state"),
                "health label lacks an explicit method, target, or output field")
    if action == extract.UPTIME:
        require(re.search(r"https://status\.example\.com/ping(?=$|[\s.,;:!)\]]|\?(?:\s|$))", prompt)
                and contains(prompt, "head") and contains(prompt, "status"),
                "uptime label lacks an explicit method, target, or output field")


def check_extraction(label, user):
    require(extract.score(run.compact(label), dict.fromkeys(extract.FIELDS))["valid_output"],
            "invalid extraction output schema")
    agent, alias, action, attempts, minutes = (label[field] for field in extract.FIELDS)
    prompt = normalize(user)
    require(agent is None or agent in AGENTS and contains(prompt, AGENTS[agent]),
            "unknown or absent extraction agent")
    require(alias is None or alias and alias_present(user, alias), "extraction alias is absent verbatim")
    require(action is None or action in ACTIONS, "unknown extraction action")
    check_action(action, prompt)
    require(all(value is None or number_present(prompt, value) for value in (attempts, minutes)),
            "extracted budget is absent from request")
    return "complete" if all(value is not None for value in label.values()) else "partial"


def desktop_expected(label):
    if label is None:
        return None
    require(isinstance(label, list) and len(label) == 4, "invalid desktop label shape")
    agent, integration, attempts, minutes = label
    require(agent in ("codex", "claude") and integration in ("openai", "github", "gitlab", "cloudflare")
            and budgets_valid(attempts, minutes), "invalid desktop draft values")
    return dict(Agent=agent, Integration=integration, Cap=attempts, Minutes=minutes)


def verify_split(split, path, desktop_prompt, seen, prior, gate_rows):
    counts, extraction_counts, rosters = Counter(), Counter(), {}
    errors = []
    bad_rows = 0
    with path.open(encoding="utf-8") as source:
        for number, line in enumerate(source, 1):
            location = f"{path}:{number}"
            try:
                system, user, raw_label = parse_messages(decode(line))
                prompt = normalize(user)
                require(prompt not in prior, f"reuses old benchmark prompt ({prior.get(prompt)})")
                require(prompt not in seen, f"normalized prompt duplicates {seen.get(prompt)}")
                seen[prompt] = location
                label = decode(raw_label)
                require(raw_label == run.compact(label), "assistant label must be compact JSON")
                if system == desktop_prompt:
                    expected = desktop_expected(label)
                    if expected is not None:
                        reserved = (expected["Cap"] + expected["Minutes"]) % 5 == 0
                        require(reserved == (split == "eval"), "desktop draft uses the other split's budget pair")
                    counts["desktop/null" if expected is None else "desktop/draft"] += 1
                    gate_rows.append(dict(Location=location, Prompt=user, Expected=expected))
                elif system == extract.SYSTEM_PROMPT:
                    extraction_counts[check_extraction(label, user)] += 1
                    counts["extraction"] += 1
                else:
                    if system not in rosters:
                        rosters[system] = policy_aliases(system)
                    counts[f"policy/{check_policy(label, rosters[system], user)}"] += 1
            except ValueError as error:
                bad_rows += 1
                if len(errors) < 12:
                    errors.append(f"{location}: {error}")
    if bad_rows > len(errors):
        errors.append(f"{path}: {bad_rows - len(errors)} further row errors")
    if counts != EXPECTED[split]:
        errors.append(f"{path}: observed {dict(counts)}, expected {EXPECTED[split]}")
    aliases = {alias for roster in rosters.values() for alias in roster}
    print(f"{split}: {dict(sorted(counts.items()))}; extraction {dict(sorted(extraction_counts.items()))}", flush=True)
    return aliases, errors


def verify_gate(rows):
    with TemporaryDirectory(prefix="purrmit-expanded-") as directory:
        scratch = Path(directory)
        cases = scratch / "gate.jsonl"
        cases.write_text("".join(run.compact(row) + "\n" for row in rows), encoding="utf-8")
        test = scratch / "expanded_gate_test.go"
        test.write_text(GO_TEST, encoding="utf-8")
        overlay = scratch / "overlay.json"
        virtual_test = ROOT / "desktop/expanded_gate_test.go"
        overlay.write_text(json.dumps({"Replace": {str(virtual_test): str(test)}}), encoding="utf-8")
        result = subprocess.run(
            ["go", "test", "-v", "-run", "^TestExpandedDatasetGate$", "-count=1", "-overlay", str(overlay), "."],
            cwd=ROOT / "desktop",
            env={**os.environ, "GOPROXY": "off", "GOTOOLCHAIN": "local", "PURRMIT_EXPANDED_GATE_INPUT": str(cases)},
            check=False,
        )
        return result.returncode == 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=DEFAULT_ROOT, help="directory with train/ and eval/")
    args = parser.parse_args(argv)
    desktop_prompt = desktop_system_prompt()
    prior = old_prompts(desktop_prompt)
    seen, gate_rows, errors = {}, [], []
    try:
        train_aliases, train_errors = verify_split(
            "train", args.root / "train/train.jsonl", desktop_prompt, seen, prior, gate_rows)
        eval_aliases, eval_errors = verify_split(
            "eval", args.root / "eval/test.jsonl", desktop_prompt, seen, prior, gate_rows)
        errors.extend(train_errors + eval_errors)
        if train_aliases & eval_aliases:
            errors.append(f"policy aliases overlap between splits: {sorted(train_aliases & eval_aliases)}")
        if not verify_gate(gate_rows):
            errors.append("production desktop gate verification failed")
    except OSError as error:
        errors.append(str(error))
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print(f"Verified {len(seen):,} unique normalized prompts and {len(gate_rows):,} desktop gate labels.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
