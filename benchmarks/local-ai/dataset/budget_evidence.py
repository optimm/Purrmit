"""Check whether each proposed budget has independent support in the prompt."""

from __future__ import annotations

import re
from typing import NamedTuple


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
ATTEMPT_CAP = (
    rf"(?:(?:{ATTEMPT})[ \t]+(?:{CAP})|(?:{CAP}|number)[ \t]+of[ \t]+(?:{ATTEMPT})"
    rf"|(?:max(?:imum)?)[ \t]+(?:{ATTEMPT}))"
)
ATTEMPT_LABEL = re.compile(
    rf"\b(?:{ATTEMPT_CAP}[ \t]+|"
    rf"(?:{ATTEMPT_CAP}|(?:cap|limit)[ \t]+(?:{ATTEMPT}))[ \t]*(?::|=|\bis\b|\bof\b|\bat\b|\bto\b)[ \t]*|"
    rf"(?:{ATTEMPT})[ \t]+(?:are[ \t]+)?(?:capped|limited|authorized|allowed)[ \t]+(?:at|to|up to)[ \t]+|"
    rf"(?:{ATTEMPT})[ \t]*[:=][ \t]*|^[ \t]*(?:attempts|tries|retries)[ \t]+)(?P<number>{NUMBER})"
)
TRY_COUNT = re.compile(
    rf"\b(?:try|retry)[ \t]+(?:up[ \t]+to|at[ \t]+most|no[ \t]+more[ \t]+than)[ \t]+"
    rf"(?P<number>{NUMBER})[ \t]+times\b"
)
FINAL_ATTEMPT = re.compile(
    rf"\b(?:stop|end|halt|cut (?:it )?off)[ \t]+(?:on|at|after)[ \t]+(?:the[ \t]+)?attempt[ \t]+"
    rf"(?P<number>{NUMBER})"
)
CAP_INTRO = r"\b(?:cap|limit|maximum)[ \t]+(?:of|is|was|at)[ \t]+"
BARE_CAP = re.compile(rf"{CAP_INTRO}(?P<number>{NUMBER})[ \t]*$")
CAP_BEFORE_VALUE = re.compile(rf"{CAP_INTRO}$")
REFERENCED_CAP = re.compile(
    rf"[ \t,]+(?:and|but|while|whereas)\b[\w \t'-]*\bit\s+(?:is|was|should be)\s+"
    rf"(?P<number>{NUMBER})[ \t]*$"
)
SOURCE_ALTERNATIVE = re.compile(
    rf"\b(?:and|or|versus|vs\.?)[ \t]+(?P<number>{NUMBER})[ \t]+(?:in|on|from|at|per)[ \t]+"
    r"(?:the[ \t]+)?(?:table|sheet|chat|handoff|form|ticket|document|message|notes?|spreadsheet|"
    r"top|bottom|review(?:er)?|email|runbook|tracker)\b"
)
TIME_LABEL = re.compile(
    rf"\b(?:(?:duration|time(?:[ \t]+limit)?|lifetime|expiry|expiration|ttl)[ \t]*"
    rf"\([ \t]*(?:in[ \t]+)?(?:{MINUTE})[ \t]*\)|(?:{MINUTE}))"
    rf"[ \t]*(?::|=|\bis\b)[ \t]*(?P<number>{NUMBER})"
)
COMPACT_TIME_LABEL = re.compile(
    r"\b(?:duration|time(?:[ \t]+limit)?|lifetime|expiry|expiration|ttl|window)"
    r"[ \t]*[:=][ \t]*(?P<number>[+-]?[0-9]+(?:,[0-9]{3})*(?:[./][0-9]+)?)m(?:ins?)?\b"
)
FOLLOWING_UNIT = re.compile(rf"(?:[ \t]+|-)(?P<unit>{UNIT})\b")
BOUNDARY = re.compile(r"[;!\n]|\?(?=\s|$)|(?<!\d)\.(?=\s|$)|\.(?=\s+[A-Za-z])")
CHOICE = r"or(?:[ \t]+else)?|and/or|to|through|and|–|—|-|/"
UPPER_MODIFIER = r"at[ \t]+most|up[ \t]+to|(?:no|not)[ \t]+more[ \t]+than|(?:a[ \t]+)?max(?:imum)?[ \t]+of"
BARE_BEFORE = re.compile(rf"{NUMBER}[ \t]*(?:{CHOICE})[ \t]*(?:(?:{UPPER_MODIFIER})[ \t]+)?$")
BARE_AFTER = re.compile(
    rf"^[ \t]*(?:{CHOICE})[ \t]*(?:(?:{UPPER_MODIFIER})[ \t]+)?"
    rf"(?:{NUMBER})(?![ \t-]*(?:{UNIT})\b)(?=\W|$)"
)
PAIR = re.compile(rf"^[ \t,]*(?:or|and/or|to|through|[–—/-])[ \t]*(?:(?:a|after|{UPPER_MODIFIER})[ \t]+)?$")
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
    r"|\blast[ \t]+(?:week|month|year|time|run|session|request)(?:'s)?\b"
)
CURRENT = re.compile(
    r"\b(?:but|now|instead|new|current|today|this time|actually|rather)\b"
    r"|,[ 	]*(?:and[ 	]+)?(?:allow|grant|permit|set|give|limit|cap|allocate)\b"
)
UNRELATED_SUFFIX = re.compile(
    r"^[ \t]+(?:ago|elapsed(?![ \t]+max(?:imum)?\b)|early|late|later|old|apart|already|completed|used|"
    r"consumed|remaining|left|longer|or[ \t]+(?:more|less|longer|fewer|until|otherwise)|"
    r"per|each|(?:is|are)[ 	]+(?:just[ 	]+)?(?:a[ 	]+)?(?:placeholder|example)|and[ \t]+a[ \t]+(?:half|quarter)|in[ \t]+the[ \t]+past)\b"
)

WITHDRAWAL_STATE = (
    r"withdrawn|retracted|rescind(?:ed)?|cancel(?:l)?ed|revoked|scrapped|dropped|disregarded|ignored|"
    r"unset|unspecified|undecided|unconfirmed|unresolved|tbd|to be decided|up for discussion|open for discussion|"
    r"no longer (?:set|specified|confirmed|in effect|valid|applicable)|not (?:yet )?(?:specified|set|decided|agreed)"
)
WITHDRAWAL_VERB = (
    r"withdraw(?:ing)?|withdrew|retract(?:ed|ing)?|rescind(?:ed|ing)?|cancel(?:l?(?:ed|ing))?|"
    r"revoke[ds]?|scratch(?:ed)?|scrap(?:ped)?|drop(?:ped)?|strike|struck|(?:take|took|pull(?:ed|ing)?) back|disregard"
)
STATE_LINK = (
    r"(?:[ \t]*[:=])?"
    r"(?:[ \t]+(?:is|are|was|were|has|have|had|will|should|be|been|remains?|now|already|previously|just|still|left|being|both))*[ \t]+"
)
WITHDRAWN = re.compile(rf"^{STATE_LINK}(?:used|made|{WITHDRAWAL_STATE})\b")
WITHDRAWAL_SUFFIX = re.compile(rf"^{STATE_LINK}(?:{WITHDRAWAL_STATE})\b")
WITHDRAWAL_PREFIX = re.compile(rf"\b(?:{WITHDRAWAL_VERB})[ \t]+(?:(?:the|this|that|old|previous|prior)[ \t]+)*$")

ATTEMPT_REFERENCE = rf"(?:{ATTEMPT})(?:[ \t]+(?:{CAP}))?|(?:{CAP})[ \t]+(?:on|for|of)[ \t]+(?:{ATTEMPT})"
TIME_REFERENCE = (
    r"(?:duration|expiry|expiration|lifetime|ttl|timebox|(?:grant |access )?window|"
    r"(?:time|runtime|elapsed|minute)[ \t]+(?:caps?|limits?|budgets?|allowances?))"
)
SHARED_REFERENCE = r"(?:both[ \t]+(?:limits|caps|budgets)|(?:run |grant |access )?(?:limits|caps|budgets)|cap|budget|limit)"
BUDGET_REFERENCE = rf"(?P<attempts>{ATTEMPT_REFERENCE})|(?P<minutes>{TIME_REFERENCE})|(?P<shared>{SHARED_REFERENCE})"
REFERENCE = rf"{BUDGET_REFERENCE}|(?P<pronoun>it|that|them|those)"
WITHDRAWAL_TARGETS = (
    re.compile(rf"\b(?:{WITHDRAWAL_VERB})[ \t]+(?:(?:the|this|that|my|our|old|previous|prior|stated)[ \t]+)*"
               rf"(?:{REFERENCE})\b(?(pronoun)(?![ \t]+[a-z]))"),
    re.compile(rf"\b(?:{REFERENCE})\b{STATE_LINK}(?:{WITHDRAWAL_STATE})\b"),
    re.compile(rf"\b(?:leave|left|keep|kept)[ \t]+(?:(?:the|this|that)[ \t]+)*(?:{BUDGET_REFERENCE})\b"
               rf"[ \t]+(?:as[ \t]+)?(?:open|blank|{WITHDRAWAL_STATE})\b"),
)
REPLACEMENT = re.compile(r"\b(?:replacement|instead|now|new|current)\b")
UPPER_BOUND = re.compile(r"\b(?:no|not)(?:[ 	]+(?:allow|grant|permit))?[ 	]+more than[ 	]*$")


TIME_MODIFIER = (
    r"(?:(?:exactly|at most|up to|no more than|not more than|(?:a )?maximum of|either|the|a|an|allotted)[ \t]+)*"
)
ELAPSED_CAP = r"(?:runtime|elapsed|time)[ \t]+(?:cap|budget|ceiling|allowance|window|limit)"
TIME_ROLE = re.compile(
    rf"\b(?:expiry|expiration|ttl|duration|lifetime|(?:access )?window|deadline|timebox|{ELAPSED_CAP}|"
    r"(?:allotted|maximum|max) (?:runtime|time|elapsed)|runtime)"
    rf"(?:[ \t]*[:=][ \t]*|[ \t]+(?:(?:is|will be|at|of|to|may be|should be)[ \t]+)?)"
    rf"(?:after[ \t]+)?{TIME_MODIFIER}$"
    r"|\b(?:expiry|expiration|ttl|duration|lifetime|window|time limit)[ \t]+`$"
    r"|\b(?:expir(?:e|es)|(?:cut(?: it)? off|close|end|stop)(?: (?:it|access|the (?:window|run)|it out))?)"
    rf"[ \t]+(?:after|in|at)[ \t]+{TIME_MODIFIER}$"
    r"|\bexpires\s+$"
    r"|\b(?:access|permission|grant|approval) (?:should |will |can )?(?:last|lasts|stay open for) "
    rf"{TIME_MODIFIER}$"
    rf"|\b(?:access|permission|grant) (?:is|will be) for[ \t]+{TIME_MODIFIER}$"
    rf"|^\s*(?:give it|make it expire|let it have)[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:grant|give|allow)[ \t]+(?:codex(?: cli)?|claude(?: code)?)[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:codex cli|claude code)[ \t]+needs?[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:cap|limit)[ \t]+[^;.!?]+[ \t]+and[ \t]+time[ \t]+(?:at|to)[ \t]+{TIME_MODIFIER}$"
    rf"|^\s*valid for[ \t]+{TIME_MODIFIER}$"
    rf"|\b(?:set|set a|use a|give it|let it run for|let the window run for|it's good for|timebox it to|"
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
    r"^ (?:time )?(?:window|limit|lifetime|duration|grant|access|permission|expiry|expiration|timebox)\b"
    r"|^ of (?:access|runtime|elapsed time|wall-clock time)\b"
    r"|^ clock for (?:codex(?: cli)?|claude(?: code)?) to\b"
)
TIME_NOUN_INTRO = re.compile(r"\b(?:open|with|have|get|set|use)[ \t]+(?:a|an)?[ \t]*$")
ATTACHED_TO_ATTEMPTS = re.compile(
    rf"[ \t,]*(?:(?:or|and|/)[ \t]+)?(?:(?:for|in|within|over|during|after|across)[ \t]+)?"
    rf"(?:(?:a |an |the )?(?:time limit|window|elapsed limit) of[ \t]+)?{TIME_MODIFIER}"
)
UNRELATED_TIME_ROLE = re.compile(
    r"\b(?:reviews?|reviewers?|meetings?|appointments?|standups?|tests?|checks?|"
    r"jobs?|tasks?|runs?|tickets?|sessions?|trips?|walks?|lunch|breaks?|videos?|timers?|"
    r"delays?|pauses?|waits?|backoff|intervals?|latenc(?:y|ies)|cooldowns?|timeouts?|"
    r"tokens?|credentials?)\b"
    r"(?:[ \t-]+(?:itself|period|duration|window|limit|time|budget|length|runtime|elapsed|allowance|cap|ceiling|"
    r"ttl|timebox|expiry|expiration|maximum|max|is|was|takes?|took|lasts?|lasted|"
    r"needs?|will|should|starts?|ends?|runs?|expires?|remains?|stays?|currently|still|scheduled|set|to|valid|under|of|"
    r"for|after|in|at|about|around|approximately|later|exactly|a|an|the|minutes?))*"
    r"(?:[ \t]*\([ \t]*(?:in[ \t]+)?(?:minutes?|mins?)[ \t]*\))?[ \t]*[:=]?[ \t]*$"
)
UNRELATED_TIME_NOUN = re.compile(
    r"^[ \t]+(?:(?:time )?window (?:for|of) (?:the |a |our )?|to )?"
    r"(?:review|meeting|appointment|test|standup|break|delay|pause|wait|backoff|interval|"
    r"cooldown|timeout|timer|video|trip|walk)\b"
)
FIRST_LIMIT = re.compile(
    r"\b(?:stop|end|halt|cut (?:it )?off|expire)(?: (?:it|access|the (?:window|run)))?[ \t]+"
    r"(?:after|at|on)[ \t]+(?:attempt[ \t]+)?$"
)
FIRST_CUTOFF = re.compile(r"\bwhichever\s+(?:comes|happens|occurs|is reached)\s+first\b")
LIMITS_FORM = re.compile(r"\b(?:run (?:policy|limits?)|(?:access |grant )?budgets?)\b")
LIMIT_CHOICE = re.compile(r"\b(?:either|or|choose|instead|versus)\b")


class Candidate(NamedTuple):
    start: int
    end: int
    field: str
    value: int | None
    evidence_start: int


Span = tuple[int, int]


def _permission_time(
    clause: str, before: str, after: str, leading: str, trailing: str,
    previous: Candidate | None, following: Candidate | None,
) -> bool:
    if UNRELATED_TIME_ROLE.search(before.replace("'s ", " ")) or UNRELATED_TIME_NOUN.match(after):
        return False
    if TIME_ROLE.search(before) or any(
        label.start("number") == len(before)
        for pattern in (TIME_LABEL, COMPACT_TIME_LABEL) for label in pattern.finditer(clause)
    ):
        return True
    if TIME_NOUN.match(after) and (
        TIME_REQUEST.search(before) or TIME_ARTICLE.fullmatch(before) or after.startswith(" clock for ")
        or TIME_NOUN_INTRO.search(before)
    ):
        return True
    if TIME_ATTACHMENT.search(before) and (
        TIME_REQUEST.search(before) or before.lstrip().startswith("for ") and after.startswith(",")
    ):
        return True
    if previous and previous.field == "attempts" and ATTACHED_TO_ATTEMPTS.fullmatch(leading):
        return True
    if (following and following.field == "attempts" and ATTACHED_TO_ATTEMPTS.fullmatch(trailing)
            and TIME_REQUEST.search(before)):
        return True
    return not before.strip() and (
        not after.strip() or bool(re.match(r"^\s+(?:max(?:imum)?|total|only)\b", after))
        or following is not None and following.field == "attempts"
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
        match.start("number"): Candidate(
            match.start("number"), match.end(), _field(match["unit"]), _integer(match["number"]),
            match.start(),
        )
        for match in QUANTITY.finditer(clause)
    }
    for field, pattern in (("attempts", TRY_COUNT), ("attempts", FINAL_ATTEMPT), ("minutes", COMPACT_TIME_LABEL)):
        for match in pattern.finditer(clause):
            start = match.start("number")
            candidates[start] = Candidate(start, match.end(), field, _integer(match["number"]), match.start())
    for field, label in (("attempts", ATTEMPT_LABEL), ("minutes", TIME_LABEL)):
        for match in label.finditer(clause):
            start = match.start("number")
            unit = FOLLOWING_UNIT.match(clause, match.end())
            if start not in candidates and unit is None and not LABEL_TAIL.match(clause[match.end():]):
                candidates[start] = Candidate(start, match.end(), field, _integer(match["number"]), match.start())
            elif unit is not None and _field(unit["unit"]) != field:
                candidates[start] = Candidate(start, unit.end(), field, None, match.start())
            elif start in candidates and candidates[start].field == field:
                candidates[start] = candidates[start]._replace(evidence_start=match.start())
    return sorted(candidates.values())


def _normalized(prompt: str) -> str:
    # Case-insensitive matching must preserve offsets even when lowercasing a character expands it.
    return "".join(lower if len(lower := character.lower()) == 1 else character for character in prompt).translate(
        str.maketrans({"’": "'", "−": "-"})
    )


def _clauses(prompt: str):
    start = 0
    for boundary in BOUNDARY.finditer(prompt):
        yield start, prompt[start:boundary.start()]
        start = boundary.end()
    yield start, prompt[start:]


def _joint_cutoff(clause: str, first: int, separator: str) -> bool:
    if FIRST_CUTOFF.search(clause):
        return True
    intro = clause[:first]
    if separator.strip() == "/":
        return bool(LIMITS_FORM.search(intro) and not LIMIT_CHOICE.search(intro))
    return bool(re.match(r"^\s+or\b", separator) and FIRST_LIMIT.search(intro))


def _evidence(prompt: str) -> dict[str, dict[int | None, set[Span]]]:
    evidence: dict[str, dict[int | None, set[Span]]] = {"attempts": {}, "minutes": {}}

    def record(field: str, value: int | None, start: int, end: int) -> None:
        evidence[field].setdefault(value, set()).add((offset + start, offset + end))

    previous_attempt_cap = False
    withheld = set()
    last_fields = set()
    for offset, clause in _clauses(_normalized(prompt)):
        candidates = _candidates(clause)
        withdrawn = set()
        for pattern in WITHDRAWAL_TARGETS:
            for match in pattern.finditer(clause):
                if match.lastgroup in evidence:
                    withdrawn.add(match.lastgroup)
                elif match.lastgroup == "shared" and re.match(r"both\b", match["shared"]):
                    withdrawn.update(evidence)
                else:
                    earlier = {candidate.field for candidate in candidates if candidate.end <= match.start()}
                    withdrawn.update((earlier & evidence.keys()) or last_fields or evidence.keys())
        for index, candidate in enumerate(candidates):
            if candidate.field in evidence and (
                WITHDRAWAL_PREFIX.search(clause[:candidate.evidence_start])
                or WITHDRAWAL_PREFIX.search(clause[:candidate.start])
                or WITHDRAWAL_SUFFIX.match(clause[candidate.end:])
            ):
                withdrawn.add(candidate.field)
                if index and WITHDRAWAL_SUFFIX.match(clause[candidate.end:]):
                    prior = candidates[index - 1]
                    if prior.field in evidence and re.fullmatch(r"[ \t,]+and[ \t]+", clause[prior.end:candidate.start]):
                        withdrawn.add(prior.field)
        for field in withdrawn:
            evidence[field].clear()
        withheld.update(withdrawn)
        clause_fields = set()
        if previous_attempt_cap and not candidates and (bare_cap := BARE_CAP.search(clause)):
            prefix = clause[:bare_cap.start()]
            if ("attempts" not in withheld and not UNRELATED_TIME_ROLE.search(prefix)
                    and not PAST.search(CURRENT.split(prefix)[-1])):
                record("attempts", _integer(bare_cap["number"]), bare_cap.start(), bare_cap.end("number"))
        previous_attempt_cap = False
        for index, (start, end, field, value, evidence_start) in enumerate(candidates):
            if field not in evidence:
                continue
            previous = candidates[index - 1] if index else None
            following = candidates[index + 1] if index + 1 < len(candidates) else None
            before, after = clause[:start], clause[end:]
            leading = clause[previous.end:start] if previous else before
            trailing = clause[end:following.start] if following else after
            context = CURRENT.split(before)[-1]
            if (
                field in withdrawn or field in withheld and not REPLACEMENT.search(leading)
                or NEGATED.search(leading) or UNRELATED_PREFIX.search(leading)
                or UNRELATED_SUFFIX.match(after) or PAST.search(context) or WITHDRAWN.match(after)
                or (
                    following and COMPOUND.fullmatch(trailing) and WITHDRAWN.match(clause[following.end:])
                )
                or (
                    previous and LINKED.fullmatch(leading) and NEGATED.search(clause[:previous.start])
                )
            ):
                continue
            if field == "minutes" and not _permission_time(
                clause, before, after, leading, trailing, previous, following,
            ):
                continue
            withheld.discard(field)
            clause_fields.add(field)
            if NON_CAP.search(leading) and not UPPER_BOUND.search(leading):
                value = None
            if BARE_BEFORE.search(leading) or BARE_AFTER.match(trailing):
                value = None
            neighbors = ((previous, leading), (following, trailing))
            for adjacent, separator in neighbors:
                if adjacent is None:
                    continue
                other_field = adjacent.field
                if PAIR.fullmatch(separator) and (
                    field == other_field or other_field == "other_time"
                    or not _joint_cutoff(clause, min(start, adjacent.start), separator)
                ):
                    value = None
                if field == "minutes" and other_field == "other_time" and COMPOUND.fullmatch(separator):
                    value = None
            record(field, value, evidence_start, end)
            for alternative in SOURCE_ALTERNATIVE.finditer(trailing):
                record(field, _integer(alternative["number"]), end + alternative.start(), end + alternative.end())
            # A following cap may omit its unit when it refers back to this one.
            if field == "attempts" and CAP_BEFORE_VALUE.search(before):
                previous_attempt_cap = not after.strip()
                if reference := REFERENCED_CAP.fullmatch(after):
                    record(field, _integer(reference["number"]), end + reference.start("number"),
                           end + reference.end("number"))
        if clause_fields:
            last_fields = clause_fields
    return evidence


def verify_budget_evidence(
    prompt: str, attempts: int | None, minutes: int | None,
) -> dict[str, list[Span]]:
    """Return original character spans for exact, unambiguous proposed budgets."""
    candidates = {"attempts": attempts, "minutes": minutes}
    if not any(type(value) is int for value in candidates.values()):
        return {field: [] for field in candidates}
    evidence = _evidence(prompt)
    return {
        field: sorted(evidence[field][value])
        if type(value) is int and evidence[field].keys() == {value} else []
        for field, value in candidates.items()
    }


def verify_budgets(
    prompt: str, attempts: int | None, minutes: int | None,
) -> tuple[int | None, int | None]:
    """Keep each model value only when the prompt supports that exact integer."""
    evidence = verify_budget_evidence(prompt, attempts, minutes)
    return (
        attempts if evidence["attempts"] else None,
        minutes if evidence["minutes"] else None,
    )
