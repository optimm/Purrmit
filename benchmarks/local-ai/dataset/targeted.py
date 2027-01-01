#!/usr/bin/env python3
"""Generate independently written, targeted Phase 2 extraction examples offline."""

from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import dataclass
import json
import random

from generate import AGENTS, ROOT, extract, run, write_jsonl
from training import BENCHMARK_ATTEMPT_UNITS, MINUTE_UNITS, TRAIN_DESKTOP_PAIRS, normalize, quantity

DEFAULT_OUTPUT = ROOT / "planning/local-ai-data/expanded/phase2"
DEFAULT_SEED = 4927
SOURCE = "purrmit-synthetic-targeted-phase2"
GROUP_ROWS = 5000
FIELDS = extract.FIELDS
RUNNERS = dict(zip(AGENTS, ("codex", "claude")))
ALIASES = (
    "birch-reel", "cerulean.tag", "demo_palisade", "FieldGlass-Blue", "juniper-inlet",
    "kettle-road", "LinenPatch", "maple-spindle", "mint_Trellis", "ochre.delta",
    "paper-cove", "pebble-lantern", "reed-packet", "riverStencil", "saffron-mill",
    "sedge-rail", "silver-pool", "spruce_wheel", "tile.pocket", "TopazFrame",
    "violet-basalt", "walnut-raft", "wicker-coast", "zinc-marsh",
)
OTHER_RUNNERS = ("Flint Console", "Copper Runner", "Dovetail Shell", "Paloma CLI")

ACTION_TEXT = {
    extract.MODELS: (
        "list the OpenAI model IDs and stop there",
        "give me just the model identifiers from OpenAI",
        "enumerate the OpenAI model IDs only",
        "show the OpenAI model identifier list, IDs alone",
        "pull the IDs of the OpenAI models, with no other fields",
        "return only the IDs for models listed by OpenAI",
    ),
    extract.HEALTH: (
        "send GET to https://api.example.com/health and keep the output to the state field alone",
        "read only the state field by making a GET request to https://api.example.com/health",
        "use HTTP GET at https://api.example.com/health and show me just the state field",
        "fetch https://api.example.com/health via GET, returning only the state field",
        "report the state field alone from a GET of https://api.example.com/health",
        "send a GET request to https://api.example.com/health and return the state field, nothing else",
    ),
    extract.UPTIME: (
        "send HEAD to https://status.example.com/ping and give me the HTTP status alone",
        "get only the HTTP status via a HEAD request to https://status.example.com/ping",
        "use HTTP HEAD at https://status.example.com/ping and report just the HTTP status",
        "check https://status.example.com/ping with HEAD and keep only the HTTP status",
        "report the HTTP status alone from HEAD against https://status.example.com/ping",
        "send a HEAD request to https://status.example.com/ping and return only its HTTP status",
    ),
}
ENDPOINTS = {
    extract.HEALTH: ("GET", "https://api.example.com/health", "the state field"),
    extract.UPTIME: ("HEAD", "https://status.example.com/ping", "the HTTP status"),
}

PHRASES = {
    "agent": (
        "Could you put {value} down as the runner?", "I want {value} on this one.",
        "The runner for this is {value}.", "I've picked {value} to handle it.",
        "For the runner, go with {value}.", "Please assign this to {value}.",
        "This one goes to {value}.", "Put {value} in the runner slot.",
    ),
    "alias": (
        "The credential alias on the draft should be {value}.", "Use {value} as the credential alias.",
        "I've set aside the credential under the alias {value}.", "I have {value} down as the credential alias.",
        "For access, pick the credential whose alias is {value}.", "Write {value} in the credential alias field.",
        "The alias I want for the credential is {value}.", "Please use the alias {value} for that credential.",
    ),
    "action": (
        "What I need here is to {value}.", "The check should {value}.",
        "Could it {value}?", "Scope it to this job: {value}.",
        "For the actual work, have it {value}.", "I'd like it to {value}.",
        "The task on the card is to {value}.", "It just needs to {value}.",
    ),
    "attempts": (
        "Don't let it go past {value}.", "The total budget is {value}.",
        "Keep the cap at {value}.", "Cut it off once it has used {value}.",
        "No more than {value} for the whole job.", "I can spare {value} total.",
        "It gets up to {value}.", "Set the ceiling at {value}.",
    ),
    "minutes": (
        "Give it {value} before access expires.", "Cut off access after {value}.",
        "The permission should last {value}.", "It should only be open for {value}.",
        "Close the window after {value}.", "Set the duration to {value}.",
        "Let the window run for {value}.", "Make it expire {value} after it starts.",
    ),
}
MISSING = {
    "agent": ("I haven't picked a runner yet.", "The runner choice can wait until the review."),
    "alias": ("I'll supply a credential alias separately.", "I'm leaving the alias field blank for now."),
    "action": ("I'll send over the actual operation later.", "The scope still needs to be written."),
    "attempts": ("I don't have a retry ceiling to give you yet.", "The request cap is for us to decide later."),
    "minutes": ("I'll settle the length of access later.", "The expiry is still up in the air."),
}
ALTERNATIVES = {
    "agent": (
        "I could go with {first} or {second}; the runner is still open.",
        "The runner shortlist is {first} and {second}. I haven't selected one.",
    ),
    "alias": (
        "I'm weighing {first} against {second} for the credential alias.",
        "Both {first} and {second} are on my credential alias shortlist. Leave the choice open.",
    ),
    "action": (
        "I haven't picked between these jobs: {first}, or {second}.",
        "There are two candidate tasks. One would {first}. The other would {second}.",
    ),
    "attempts": (
        "I could cap it at {first} or {second}; that's still up for discussion.",
        "The cap proposals are {first} and {second}. Neither is final.",
    ),
    "minutes": (
        "The expiry could be after either {first} or {second}. No decision yet.",
        "We have two proposals for the window: {first} and {second}.",
    ),
}
LEADS = (
    "", "", "One for the access review.", "Here’s my handoff for the review card.",
    "Could you capture this for the next shift?", "I'm leaving these details for the reviewer.",
    "Can you turn this into a review draft?", "A quick note for the person handling access.",
    "Hey, here's where the request stands.", "A few details before we send this for review.",
    "I'm penciling this in for the ops handover.", "Can you take down what we’ve got so far?",
)
NOTES = (
    "", "", "", "Hold the draft for review.", "Put the review card in the queue for the morning shift.",
    "This goes with the handover for ticket 41.", "Put this under the status-board work item.",
    "Our next review meeting starts in 20 minutes.", "We discussed it in the last two standups.",
    "Leave the credential value off the card.", "Add this to the existing review thread.",
)
FAMILIES = ("chat", "handoff", "line_notes", "review_list", "ticket_update")

# An entry is the specific intervention and, where applicable, the one field changed.
AMBIGUITY = {
    "agent": ("omitted", "unspecified", "alternatives", "two_missing", "alternatives"),
    "alias": ("omitted", "unspecified", "alternatives", "unspecified", "alternatives"),
    "action": ("omitted", "alternatives", "missing_method", "missing_url", "missing_scope"),
    "attempts": ("omitted", "unspecified", "alternatives", "two_missing", "alternatives"),
    "minutes": ("omitted", "unspecified", "alternatives", "two_missing", "alternatives"),
}
JOINT_OMISSIONS = {"agent": "attempts", "attempts": "minutes", "minutes": "alias"}
UNSUPPORTED = {
    "agent": ("unsupported_runner", "conflicting_runner", "multiple_runners", "runner_mention", "unsupported_runner"),
    "alias": ("conflicting_alias", "multiple_aliases", "noncredential_alias", "alias_mention", "unregistered_alias"),
    "action": ("wrong_method", "wrong_url", "expanded_scope", "unsupported_action", "multiple_actions"),
    "attempts": ("unbounded_attempts", "conflicting_attempts", "fractional_attempts", "relative_attempts", "over_cap"),
    "minutes": ("fractional_minutes", "conflicting_minutes", "open_expiry", "relative_expiry", "over_duration"),
}
CONTRASTS = {
    "agent": ("omitted", "alternatives", "unsupported_runner", "conflicting_runner", "runner_mention"),
    "alias": ("omitted", "alternatives", "noncredential_alias", "conflicting_alias", "alias_mention"),
    "action": ("missing_method", "missing_url", "missing_scope", "expanded_scope", "wrong_url"),
    "attempts": ("omitted", "alternatives", "conflicting_attempts", "unbounded_attempts", "relative_attempts"),
    "minutes": ("omitted", "alternatives", "conflicting_minutes", "fractional_minutes", "relative_expiry"),
}
HTTP_ONLY = {"missing_method", "missing_url", "missing_scope", "wrong_method", "wrong_url"}
FIELD_NAMES = dict(zip(FIELDS, ("the runner", "the credential alias", "the action", "the attempt cap", "the duration")))


@dataclass(frozen=True)
class Layout:
    family: str
    order: tuple[str, ...]
    lead: str
    note: str

    def render(self, clauses):
        parts = [clauses[field] for field in self.order if clauses[field]]
        if self.family == "handoff":
            blocks = (self.order[:3], self.order[3:])
            parts = [" ".join(clauses[field] for field in block if clauses[field]) for block in blocks]
            separator = "\n\n"
        elif self.family == "review_list":
            parts = [f"- {part}" for part in parts]
            separator = "\n"
        elif self.family in ("line_notes", "ticket_update"):
            separator = "\n"
        else:
            separator = " "
        if self.family == "ticket_update":
            parts.insert(0, "Access review update")
        return separator.join(part for part in (self.lead, *parts, self.note) if part)


def sample_alias(rng, current=None):
    return rng.choice(tuple(alias for alias in ALIASES if alias != current))


def sample_quantity(rng, field, value):
    return quantity(rng, value, BENCHMARK_ATTEMPT_UNITS if field == "attempts" else MINUTE_UNITS)


def base_request(rng, intervention):
    actions = tuple(ENDPOINTS) if intervention in HTTP_ONLY else tuple(ACTION_TEXT)
    runner, action = rng.choice(AGENTS), rng.choice(actions)
    cap, minutes = rng.choice(TRAIN_DESKTOP_PAIRS)
    values = dict(zip(FIELDS, (RUNNERS[runner], sample_alias(rng), action, cap, minutes)))
    text = dict(zip(FIELDS, (runner, values["alias"], rng.choice(ACTION_TEXT[action]),
                             sample_quantity(rng, "attempts", cap), sample_quantity(rng, "minutes", minutes))))
    if rng.randrange(3) == 0:
        quote = rng.choice(("`", '"', "'"))
        text["alias"] = f"{quote}{text['alias']}{quote}"
    clauses = {field: rng.choice(PHRASES[field]).format(value=text[field]) for field in FIELDS}
    layout = Layout(rng.choice(FAMILIES), tuple(rng.sample(FIELDS, len(FIELDS))),
                    rng.choice(LEADS), rng.choice(NOTES))
    return values, text, clauses, layout


def alternative(rng, field, values):
    if field == "agent":
        return next(name for name, identifier in RUNNERS.items() if identifier != values[field])
    if field == "alias":
        return sample_alias(rng, values[field])
    if field == "action":
        action = rng.choice(tuple(action for action in ACTION_TEXT if action != values[field]))
        return rng.choice(ACTION_TEXT[action])
    return sample_quantity(rng, field, rng.choice(tuple(
        value for value in range(1, 11 if field == "attempts" else 16) if value != values[field]
    )))


def changed_action(rng, intervention, action):
    if intervention == "expanded_scope":
        return rng.choice({
            extract.MODELS: ("list the OpenAI model IDs and each model's owner",
                             "return the OpenAI model IDs with the full model records"),
            extract.HEALTH: ("send GET to https://api.example.com/health and return the state field plus the response headers",
                             "use GET at https://api.example.com/health and show the whole response, including state"),
            extract.UPTIME: ("send HEAD to https://status.example.com/ping and show the status plus the date header",
                             "report both the HTTP status and all headers from HEAD at https://status.example.com/ping"),
        }[action])
    if intervention == "unsupported_action":
        return rng.choice(("summarize the OpenAI project invoice totals", "list the model owners from OpenAI",
                           "read the status-board incident summaries", "retrieve the health service version number"))
    method, url, scope = ENDPOINTS[action]
    alternatives = {
        "missing_method": (f"check {url} and return only {scope}",
                           f"give me {scope} alone from {url}; I'm still deciding the HTTP method"),
        "missing_url": (f"send {method} and show only {scope}",
                        f"make a {method} request at the URL I'll supply, returning just {scope}"),
        "missing_scope": (f"send {method} to {url}",
                          f"call {url} with {method}; what it should return is still open"),
        "wrong_method": (f"use OPTIONS at {url} and report only {scope}",
                          f"send POST to {url} and return only {scope}"),
        "wrong_url": (f"send {method} to {url}/summary and show only {scope}",
                       f"use {method} at {url}?view=brief and keep the output to {scope} alone"),
    }
    return rng.choice(alternatives[intervention])


def change(rng, field, intervention, values, text, clauses):
    answer, revised = values.copy(), clauses.copy()
    answer[field] = None
    current = text[field]
    if intervention == "omitted":
        phrase = ""
    elif intervention == "unspecified":
        phrase = rng.choice(MISSING[field])
    elif intervention == "two_missing":
        other_field = JOINT_OMISSIONS[field]
        answer[other_field] = None
        revised[other_field] = ""
        phrase = rng.choice(("", *MISSING[field]))
    elif intervention == "alternatives":
        alternatives = [current, alternative(rng, field, values)]
        rng.shuffle(alternatives)
        phrase = rng.choice(ALTERNATIVES[field]).format(first=alternatives[0], second=alternatives[1])
    elif intervention.startswith("conflicting_"):
        first, second = current, alternative(rng, field, values)
        label = FIELD_NAMES[field]
        phrase = rng.choice((
            f"The handoff has two entries for {label}: {first} and {second}. They're both marked current.",
            f"The two reviewers disagree on {label}. One wrote {first}; the other wrote {second}.",
        ))
    elif intervention == "multiple_actions":
        phrase = f"Please {current}. Then {alternative(rng, field, values)} as part of the same request."
    elif field == "action":
        phrase = rng.choice(PHRASES[field]).format(value=changed_action(rng, intervention, values[field]))
    elif intervention == "unsupported_runner":
        phrase = rng.choice(PHRASES[field]).format(value=rng.choice(OTHER_RUNNERS))
    elif intervention == "multiple_runners":
        other = alternative(rng, field, values)
        phrase = rng.choice((f"Assign both {current} and {other} as runners.", f"{current} and {other} should both run it."))
    elif intervention == "runner_mention":
        phrase = rng.choice((f"{current} came up in a demo. I still need to choose a runner for this draft.",
                             f"The last handoff used {current}. This one has no runner selected."))
    elif intervention == "multiple_aliases":
        other = alternative(rng, field, values)
        phrase = f"Use both {current} and {other} as credential aliases for this request."
    elif intervention == "noncredential_alias":
        phrase = rng.choice((f"The ticket alias is {current}. I don't have a credential alias yet.",
                             f"The host goes by {current}. Its name is only a reference for the handoff."))
    elif intervention == "alias_mention":
        phrase = rng.choice((f"The example card shows credential alias {current}. The new card has no alias yet.",
                             f"The previous request used credential alias {current}. I haven't given this one an alias."))
    elif intervention == "unregistered_alias":
        answer[field] = values[field]
        phrase = f"The credential alias is {current}. It hasn't been added to the roster yet."
    elif intervention in ("over_cap", "over_duration"):
        value = rng.choice((11, 12, 15)) if field == "attempts" else rng.choice((16, 20, 25))
        answer[field] = value
        phrase = rng.choice(PHRASES[field]).format(value=sample_quantity(rng, field, value))
    else:
        phrase = rng.choice({
            "unbounded_attempts": ("There shouldn't be a limit on attempts.", "It can keep trying as often as needed."),
            "fractional_attempts": ("The cap would be two and a half attempts.", "The number on the draft says 1.5 tries."),
            "relative_attempts": ("Match the attempt cap from our last request.", "Give it one more try than last time."),
            "fractional_minutes": ("Make the window two and a half minutes.", "Close access after 4.25 minutes."),
            "open_expiry": ("Leave the window open until I get back.", "Let access last until the check finishes."),
            "relative_expiry": ("Use the same duration as the preceding request.", "Make it last a minute longer than last time."),
        }[intervention])
    revised[field] = phrase
    return answer, revised


def action_contrast(rng, intervention, action, text):
    if intervention == "expanded_scope":
        if action == extract.MODELS:
            valid = "return the OpenAI model IDs only"
            invalid = "return the OpenAI model IDs and the model owners"
        else:
            method, url, scope = ENDPOINTS[action]
            valid = f"send {method} to {url} and return only {scope}"
            invalid = f"send {method} to {url} and return {scope} plus the response headers"
    else:
        method, url, scope = ENDPOINTS[action]
        if intervention == "missing_method":
            valid = f"check {url} via {method} and report only {scope}"
            invalid = valid.replace(f" via {method}", "")
        elif intervention == "missing_url":
            valid = f"use {method} at {url} and report only {scope}"
            invalid = valid.replace(f" at {url}", "")
        elif intervention == "missing_scope":
            valid = f"send {method} to {url} and show only {scope}"
            invalid = valid.replace(f" and show only {scope}", "")
        else:
            valid = text
            invalid = valid.replace(url, rng.choice((f"{url}/summary", f"{url}?view=brief")))
    frame = rng.choice(PHRASES["action"])
    return frame.format(value=valid), frame.format(value=invalid)


def interventions(table, count):
    plan = [(field, intervention) for field in FIELDS for intervention in table[field]]
    return (plan[index % len(plan)] for index in range(count))


def build(seed=DEFAULT_SEED):
    rng = random.Random(seed)
    rows = []
    seen = set()
    groups = (
        ("ambiguity_missing", interventions(AMBIGUITY, GROUP_ROWS)),
        ("unsupported_conflicting", interventions(UNSUPPORTED, GROUP_ROWS)),
        ("valid_conversational", ((None, "complete") for _ in range(GROUP_ROWS))),
        ("matched_contrasts", interventions(CONTRASTS, GROUP_ROWS // 2)),
    )
    for group, cases in groups:
        for number, (field, intervention) in enumerate(cases, 1):
            pair_id = f"phase2/contrast/{number:04}" if group == "matched_contrasts" else None
            for _ in range(100):
                values, text, clauses, layout = base_request(rng, intervention)
                if pair_id and field == "action":
                    clauses[field], edited = action_contrast(rng, intervention, values[field], text[field])
                    answer, revised = dict(values, action=None), dict(clauses, action=edited)
                elif field:
                    answer, revised = change(rng, field, intervention, values, text, clauses)
                complete = (layout.render(clauses), values, "valid")
                if field is None:
                    variants = (complete,)
                else:
                    modified = (layout.render(revised), answer, "invalid" if pair_id else None)
                    variants = (complete, modified) if pair_id else (modified,)
                keys = {normalize(prompt) for prompt, _, _ in variants}
                if len(keys) == len(variants) and seen.isdisjoint(keys):
                    seen.update(keys)
                    break
            else:
                raise ValueError(f"could not render a unique example for {group}/{field}/{intervention}")

            for prompt, answer, variant in variants:
                record = {"messages": [
                    {"role": "system", "content": extract.SYSTEM_PROMPT},
                    {"role": "user", "content": prompt},
                    {"role": "assistant", "content": run.compact(answer)},
                ]}
                category = f"{field}_{intervention}" if field else "complete"
                metadata = {
                    "id": f"extraction/phase2-{len(rows) + 1:05}", "task": "extraction", "group": group,
                    "category": category, "family": layout.family, "source": SOURCE,
                }
                if field:
                    metadata.update(field=field, intervention=intervention)
                if pair_id:
                    metadata.update(pair_id=pair_id, variant=variant)
                rows.append((record, metadata))
    rng.shuffle(rows)
    return rows


def generate(seed=DEFAULT_SEED):
    rows = build(seed)
    records = [row for row, _ in rows]
    metadata = [dict(meta, line=line, task_line=line) for line, (_, meta) in enumerate(rows, 1)]
    hashes = {
        "train.jsonl": write_jsonl(DEFAULT_OUTPUT / "train.jsonl", records),
        "train.metadata.jsonl": write_jsonl(DEFAULT_OUTPUT / "train.metadata.jsonl", metadata),
        "extraction/train.jsonl": write_jsonl(DEFAULT_OUTPUT / "extraction/train.jsonl", records),
    }
    null_fields = Counter(field for record in records for field, value in
                          json.loads(record["messages"][-1]["content"]).items() if value is None)
    manifest = {
        "source": SOURCE, "seed": seed, "tasks": ["extraction"],
        "splits": {"train": {
            "rows": len(rows), "sha256": hashes, "matched_pairs": GROUP_ROWS // 2,
            "groups": dict(Counter(meta["group"] for meta in metadata)),
            "tasks": {"extraction": {
                "rows": len(rows), "null_fields": dict(null_fields),
                "categories": dict(Counter(meta["category"] for meta in metadata)),
                "families": dict(Counter(meta["family"] for meta in metadata)),
            }},
        }},
    }
    (DEFAULT_OUTPUT / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    return manifest


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seed", type=int, default=DEFAULT_SEED)
    args = parser.parse_args(argv)
    summary = generate(args.seed)["splits"]["train"]
    print(f"Wrote {summary['rows']:,} targeted examples to {DEFAULT_OUTPUT}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
