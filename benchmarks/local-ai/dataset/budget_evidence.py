"""Check whether each proposed budget has independent support in the prompt."""

from __future__ import annotations

import re
from typing import Optional


SMALL = dict(zip(
    "zero one two three four five six seven eight nine ten eleven twelve thirteen "
    "fourteen fifteen sixteen seventeen eighteen nineteen".split(), range(20),
))
TENS = dict(zip("twenty thirty forty fifty sixty seventy eighty ninety".split(), range(20, 100, 10)))
WORD = "|".join((*SMALL, *TENS, "single", "hundred", "thousand", "million"))
NUMBER = (
    rf"(?<![\w.])(?:[+-]?(?:[0-9]+(?:,[0-9]{{3}})*)(?:[./][0-9]+)?"
    rf"|(?:{WORD})(?:(?:[ \t-]+(?:and[ \t]+)?)(?:{WORD}))*"
    rf"|[+-]?\.[0-9]+)(?!\w)"
)
ATTEMPT = r"attempts?|tr(?:y|ies)|requests?|calls?|retr(?:y|ies)"
MINUTE = r"(?:whole[ \t]+)?(?:minutes?|mins?)"
OTHER_TIME = r"seconds?|secs?|milliseconds?|ms|hours?|hrs?|days?|weeks?"
UNIT = rf"{ATTEMPT}|{MINUTE}|{OTHER_TIME}"
QUANTITY = re.compile(rf"(?P<number>{NUMBER})(?:[ \t]+|-)(?:total[ \t]+)?(?P<unit>{UNIT})\b")
CAP = r"cap|budget|limit|maximum|max|count|allowance"
ATTEMPT_CAP = rf"(?:(?:{ATTEMPT})[ \t]+(?:{CAP})|(?:{CAP}|number)[ \t]+of[ \t]+(?:{ATTEMPT}))"
ATTEMPT_LABEL = re.compile(
    rf"\b(?:{ATTEMPT_CAP}[ \t]+|"
    rf"(?:{ATTEMPT_CAP}|(?:cap|limit)[ \t]+(?:{ATTEMPT}))[ \t]*(?::|=|\bis\b|\bof\b|\bat\b|\bto\b)[ \t]*|"
    rf"(?:{ATTEMPT})[ \t]*[:=][ \t]*)(?P<number>{NUMBER})"
)
TRY_COUNT = re.compile(
    rf"\btry[ \t]+(?:up[ \t]+to|at[ \t]+most)[ \t]+"
    rf"(?P<number>{NUMBER})[ \t]+times\b"
)
CAP_INTRO = r"\b(?:cap|limit|maximum)[ \t]+(?:of|is|was|at)[ \t]+"
BARE_CAP = re.compile(rf"{CAP_INTRO}(?P<number>{NUMBER})[ \t]*$")
CAP_BEFORE_VALUE = re.compile(rf"{CAP_INTRO}$")
REFERENCED_CAP = re.compile(
    rf"[ \t,]+(?:and|but|while|whereas)\b[\w \t'-]*\bit\s+(?:is|was|should be)\s+"
    rf"(?P<number>{NUMBER})[ \t]*$"
)
TIME_LABEL = re.compile(
    rf"\b(?:(?:duration|time(?:[ \t]+limit)?|lifetime|expiry|expiration|ttl)[ \t]*"
    rf"\([ \t]*(?:in[ \t]+)?(?:{MINUTE})[ \t]*\)|(?:{MINUTE}))"
    rf"[ \t]*(?::|=|\bis\b)[ \t]*(?P<number>{NUMBER})"
)
FOLLOWING_UNIT = re.compile(rf"(?:[ \t]+|-)(?P<unit>{UNIT})\b")
BOUNDARY = re.compile(r"[;!\n]|\?(?=\s|$)|(?<!\d)\.(?=\s|$)|\.(?=\s+[A-Za-z])")
CHOICE = r"or(?:[ \t]+else)?|and/or|to|through|and|–|—|-|/"
BARE_BEFORE = re.compile(rf"{NUMBER}[ \t]*(?:{CHOICE})[ \t]*$")
BARE_AFTER = re.compile(
    rf"^[ \t]*(?:{CHOICE})[ \t]*(?:{NUMBER})(?![ \t-]*(?:{UNIT})\b)(?=\W|$)"
)
PAIR = re.compile(r"^[ \t,]*(?:or|and/or|to|through|[–—/-])[ \t]*(?:a[ \t]+)?$")
COMPOUND = re.compile(r"^[ \t,]*(?:and[ \t]+)?$")
LINKED = re.compile(r"^[ 	,]*(?:(?:and|for|in|within|over|during|with)[ 	]+)?$")
LABEL_TAIL = re.compile(r"^[ 	]+(?!(?:and|or|but|for|to|through|within|over|with|max|"
                        r"maximum|total|exactly|only|required|requested|allowed)\b)[a-z]")
NEGATED = re.compile(
    r"(?:\b(?:not|never|without|no|except|reject|exclude|withdraw|cancel|revoke|instead of)"
    r"\s+(?:(?:allow|grant|use|set|permit|give|want|need|choose|for|with|the|old|a|an)\s+)*"
    r"|\b(?:don't|do not)\s+(?:(?:allow|grant|use|set|permit|give|want|need|choose|for|with|the|a|an)\s+)*)$"
)
NON_CAP = re.compile(
    r"\b(?:at least|no less than|more than|for over|around|roughly|approximately|about|"
    r"under|less than|fewer than|between)[ \t]+(?:a[ \t]+)?$"
)
UNRELATED_PREFIX = re.compile(
    r"\b(?:wait|pause|sleep|delay|poll|repeat|restart|retry|try again|start|begin)\b"
    r"[^,]*\b(?:for|after|every|in)\s*$"
    r"|\b(?:per|every|each|used|consumed|spent|took|elapsed|lasted|completed|logged|"
    r"recorded|received|made|sent|processed|observed|performed|counted|failed|"
    r"waited|watched|watched for|ran for|has been running for|follows?|says?|prints?|reply with|return|display)\s+(?:(?:the|last|previous|exactly)\s+)*$"
)
PAST = re.compile(
    r"\b(?:yesterday|previously|earlier|historical|old|former|previous|prior|withdrawn|"
    r"cancelled|canceled|revoked|rejected|obsolete|expired|inactive|logs?|metrics)\b"
)
CURRENT = re.compile(
    r"\b(?:but|now|instead|new|current|today|this time|actually|rather)\b"
    r"|,[ 	]*(?:and[ 	]+)?(?:allow|grant|permit|set|give|limit|cap|allocate)\b"
)
UNRELATED_SUFFIX = re.compile(
    r"^[ \t]+(?:ago|elapsed|early|late|later|old|apart|already|completed|used|"
    r"consumed|remaining|left|longer|or[ \t]+(?:more|less|longer|fewer|until|otherwise)|"
    r"per|each|(?:is|are)[ 	]+(?:just[ 	]+)?(?:a[ 	]+)?(?:placeholder|example)|and[ \t]+a[ \t]+(?:half|quarter)|in[ \t]+the[ \t]+past)\b"
)

WITHDRAWN = re.compile(
    r"^[ 	]+(?:was|were|had been)[ 	]+(?:(?:already|previously|just)[ 	]+)?"
    r"(?:used|made|withdrawn|canceled|cancelled|revoked)\b"
)
UPPER_BOUND = re.compile(r"\b(?:no|not)(?:[ 	]+(?:allow|grant|permit))?[ 	]+more than[ 	]*$")


TIME_MODIFIER = r"(?:(?:exactly|at most|up to|no more than|not more than|either|a|an)[ \t]+)*"
TIME_ROLE = re.compile(
    r"\b(?:expiry|expiration|ttl|duration|lifetime|(?:access |time )?window|time limit|deadline)"
    rf"(?:[ \t]*[:=][ \t]*|[ \t]+(?:(?:is|will be|at|of|to|may be|should be)[ \t]+)?)"
    rf"(?:after[ \t]+)?{TIME_MODIFIER}$"
    r"|\b(?:expiry|expiration|ttl|duration|lifetime|window|time limit)[ \t]+`$"
    r"|\b(?:expir(?:e|es)|(?:cut off|close|end|stop) (?:it|access|the window|it out)|stop)"
    rf"[ \t]+(?:after|in|at)[ \t]+{TIME_MODIFIER}$"
    r"|\b(?:access|permission|grant|approval) (?:should |will |can )?(?:last|lasts|stay open for) "
    rf"{TIME_MODIFIER}$"
    rf"|^\s*(?:give it|make it expire|let it have)[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:grant|give|allow)[ \t]+(?:codex(?: cli)?|claude(?: code)?)[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:codex cli|claude code)[ \t]+needs?[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:cap|limit)[ \t]+[^;.!?]+[ \t]+and[ \t]+time[ \t]+(?:at|to)[ \t]+{TIME_MODIFIER}$"
    rf"|^\s*valid for[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:set|set a|use a|give it|let it run for|let the window run for|it's good for|"
    rf"it should only be open for)[ \t]+{TIME_MODIFIER}$"
)
TIME_ATTACHMENT = re.compile(rf"\b(?:for|in|within|over|during)[ \t]+{TIME_MODIFIER}$")
TIME_ARTICLE = re.compile(r"\s*(?:(?:a|an)[ \t]+)?")
TIME_REQUEST = re.compile(
    r"\b(?:allow|grant|permit|authorize|allocate|assign|limit|request|propos(?:e|ed|al)|"
    r"access|permission|capped|budget|cap|route|draft|prepare|alias|codex|claude)\b"
    r"|\b(?:let it|give it)\b"
)
TIME_NOUN = re.compile(
    r"^ (?:time )?(?:window|limit|lifetime|duration|grant|access proposal|expiry|expiration)\b"
    r"|^ of access\b"
    r"|^ clock for (?:codex(?: cli)?|claude(?: code)?) to\b"
)
ATTACHED_TO_ATTEMPTS = re.compile(
    rf"[ \t,]*(?:(?:or|and)[ \t]+)?(?:(?:for|in|within|over|during|after)[ \t]+)?{TIME_MODIFIER}"
)
UNRELATED_TIME_ROLE = re.compile(
    r"\b(?:reviews?|reviewers?|meetings?|appointments?|standups?|tests?|checks?|"
    r"jobs?|tasks?|runs?|tickets?|sessions?|trips?|walks?|lunch|breaks?|videos?|timers?|"
    r"delays?|pauses?|waits?|backoff|intervals?|latenc(?:y|ies)|cooldowns?|timeouts?|"
    r"tokens?|credentials?)\b"
    r"(?:[ \t-]+(?:itself|period|duration|window|limit|time|budget|length|is|was|takes?|took|lasts?|lasted|"
    r"needs?|will|should|starts?|ends?|runs?|expires?|remains?|stays?|currently|still|scheduled|set|to|valid|under|of|"
    r"for|after|in|at|about|around|approximately|later|exactly|a|an|the|minutes?))*"
    r"(?:[ \t]*\([ \t]*(?:in[ \t]+)?(?:minutes?|mins?)[ \t]*\))?[ \t]*[:=]?[ \t]*$"
)
UNRELATED_TIME_NOUN = re.compile(
    r"^[ \t]+(?:(?:time )?window (?:for|of) (?:the |a |our )?|to )?"
    r"(?:review|meeting|appointment|test|standup|break|delay|pause|wait|backoff|interval|"
    r"cooldown|timeout|timer|video|trip|walk)\b"
)


Candidate = tuple[int, int, str, Optional[int]]


def _permission_time(
    clause: str, before: str, after: str, leading: str, trailing: str,
    previous: Candidate | None, following: Candidate | None,
) -> bool:
    if UNRELATED_TIME_ROLE.search(before.replace("'s ", " ")) or UNRELATED_TIME_NOUN.match(after):
        return False
    if TIME_ROLE.search(before) or any(
        label.start("number") == len(before) for label in TIME_LABEL.finditer(clause)
    ):
        return True
    if TIME_NOUN.match(after) and (
        TIME_REQUEST.search(before) or TIME_ARTICLE.fullmatch(before) or after.startswith(" clock for ")
        or re.search(r"\b(?:open|with)[ \t]+(?:a|an)?[ \t]*$", before)
    ):
        return True
    if TIME_ATTACHMENT.search(before) and (
        TIME_REQUEST.search(before) or before.lstrip().startswith("for ") and after.startswith(",")
    ):
        return True
    if previous and previous[2] == "attempts" and ATTACHED_TO_ATTEMPTS.fullmatch(leading):
        return True
    if (following and following[2] == "attempts" and ATTACHED_TO_ATTEMPTS.fullmatch(trailing)
            and TIME_REQUEST.search(before)):
        return True
    return not before.strip() and (
        not after.strip() or bool(re.match(r"^\s+(?:max(?:imum)?|total|only)\b", after))
        or following is not None and following[2] == "attempts"
    )


def _words_below_hundred(words: list[str]) -> int | None:
    if not words:
        return None
    if len(words) == 1:
        return SMALL.get(words[0], TENS.get(words[0]))
    if len(words) == 2 and words[0] in TENS and 0 < SMALL.get(words[1], 0) < 10:
        return TENS[words[0]] + SMALL[words[1]]
    return None


def _integer(number: str) -> int | None:
    try:
        return int(number.replace(",", ""))
    except ValueError:
        pass
    if number == "single":
        return 1

    words = number.replace("-", " ").split()
    total = 0
    ceiling = 10**9
    group = []
    for word in [*words, "end"]:
        if word not in {"million", "thousand", "end"}:
            group.append(word)
            continue
        scale = {"million": 10**6, "thousand": 10**3, "end": 1}[word]
        if scale >= ceiling:
            return None
        if not group and word == "end":
            return total or None
        if total and group and group[0] == "and":
            group = group[1:]
        hundreds = 0
        if len(group) >= 2 and group[1] == "hundred" and 0 < SMALL.get(group[0], 0) < 10:
            hundreds = SMALL[group[0]] * 100
            group = group[2:]
            if len(group) > 1 and group[0] == "and":
                group = group[1:]
        rest = _words_below_hundred(group) if group else (0 if hundreds else None)
        if rest is None:
            return None
        total += (hundreds + rest) * scale
        ceiling = scale
        group = []
    return total


def _field(unit: str) -> str:
    if re.fullmatch(ATTEMPT, unit):
        return "attempts"
    if re.fullmatch(MINUTE, unit):
        return "minutes"
    return "other_time"


def _candidates(clause: str) -> list[Candidate]:
    candidates = {
        match.start("number"): (
            match.start("number"), match.end(), _field(match["unit"]), _integer(match["number"]),
        )
        for match in QUANTITY.finditer(clause)
    }
    for match in TRY_COUNT.finditer(clause):
        start = match.start("number")
        candidates[start] = (start, match.end(), "attempts", _integer(match["number"]))
    for field, label in (("attempts", ATTEMPT_LABEL), ("minutes", TIME_LABEL)):
        for match in label.finditer(clause):
            start = match.start("number")
            unit = FOLLOWING_UNIT.match(clause, match.end())
            if start not in candidates and unit is None and not LABEL_TAIL.match(clause[match.end():]):
                candidates[start] = (start, match.end(), field, _integer(match["number"]))
            elif unit is not None and _field(unit["unit"]) != field:
                candidates[start] = (start, unit.end(), field, None)
    return sorted(candidates.values())


def _evidence(prompt: str) -> dict[str, set[int | None]]:
    evidence = {"attempts": set(), "minutes": set()}
    previous_attempt_cap = False
    for clause in BOUNDARY.split(prompt.lower().replace("’", "'").replace("−", "-")):
        candidates = _candidates(clause)
        if previous_attempt_cap and not candidates and (bare_cap := BARE_CAP.search(clause)):
            if not UNRELATED_TIME_ROLE.search(clause[:bare_cap.start()]):
                evidence["attempts"].add(_integer(bare_cap["number"]))
        previous_attempt_cap = False
        for index, (start, end, field, value) in enumerate(candidates):
            if field not in evidence:
                continue
            previous = candidates[index - 1] if index else None
            following = candidates[index + 1] if index + 1 < len(candidates) else None
            before, after = clause[:start], clause[end:]
            leading = clause[previous[1]:start] if previous else before
            trailing = clause[end:following[0]] if following else after
            context = CURRENT.split(before)[-1]
            if (
                NEGATED.search(leading) or UNRELATED_PREFIX.search(leading)
                or UNRELATED_SUFFIX.match(after) or PAST.search(context) or WITHDRAWN.match(after)
                or (
                    following and COMPOUND.fullmatch(trailing) and WITHDRAWN.match(clause[following[1]:])
                )
                or (
                    previous and LINKED.fullmatch(leading) and NEGATED.search(clause[:previous[0]])
                )
            ):
                continue
            if field == "minutes" and not _permission_time(
                clause, before, after, leading, trailing, previous, following,
            ):
                continue
            if NON_CAP.search(leading) and not UPPER_BOUND.search(leading):
                value = None
            if BARE_BEFORE.search(leading) or BARE_AFTER.match(trailing):
                value = None
            neighbors = ((previous, leading), (following, trailing))
            for adjacent, separator in neighbors:
                if adjacent is None:
                    continue
                other_field = adjacent[2]
                if PAIR.fullmatch(separator) and (
                    field == other_field or other_field == "other_time"
                    or not re.search(r"\bwhichever\s+(?:comes|happens|occurs)\s+first\b", clause)
                ):
                    value = None
                if field == "minutes" and other_field == "other_time" and COMPOUND.fullmatch(separator):
                    value = None
            evidence[field].add(value)
            # A following cap may omit its unit when it refers back to this one.
            if field == "attempts" and CAP_BEFORE_VALUE.search(before):
                previous_attempt_cap = not after.strip()
                if reference := REFERENCED_CAP.fullmatch(after):
                    evidence[field].add(_integer(reference["number"]))
    return evidence


def verify_budgets(
    prompt: str, attempts: int | None, minutes: int | None,
) -> tuple[int | None, int | None]:
    """Keep each model value only when the prompt supports that exact integer."""
    if attempts is None and minutes is None:
        return None, None
    evidence = _evidence(prompt)
    return (
        attempts if type(attempts) is int and evidence["attempts"] == {attempts} else None,
        minutes if type(minutes) is int and evidence["minutes"] == {minutes} else None,
    )
