"""Conservative evidence checks for the three non-budget extraction fields."""

from __future__ import annotations

import re

from evaluate import extract, run
from identity_guard import RUNNER_NAMES, abstain_on_unsupported_agent

CLAUSE_BREAK = re.compile(r"(?<!e\.g)[.!?](?=\s|$)|[;\n]|,\s*(?:but|while)\s+", re.IGNORECASE)
NON_ASSERTION = re.compile(
    r"\b(?:never|don['’]t|do\s+not|not\s+(?!only\b)|no\s+longer|instead\s+of|"
    r"rather\s+than|avoid|exclude|without|for\s+example|e\.g\.|such\s+as|"
    r"hypothetical(?:ly)?|previously\b|(?:last\s+time|historical(?:ly)?)\b|say\s+only|"
    r"(?:comment|label|example|log|template|sample)\s+(?:reads?|says?|mentions?|shows?)\b|"
    r"(?:example|sample|template|documentation)\s*:|"
    r"if\s+(?:we|you|it|the)\b)",
    re.IGNORECASE,
)
CHOICE_BEFORE = re.compile(
    r"\b(?:either|versus|vs\.?|between)\s+(?:\w+\s+){0,3}$|\bor\s+(?:\w+\s+){0,2}$",
    re.IGNORECASE,
)
END_MARKS = r"""[\s"'’”`\])>]*"""
LABELED_SEPARATOR = (
    r"/\s+(?:(?:credential(?:\s+alias)?|alias|runner|agent|executor)\b|"
    r"[\w.-]+\s+(?:\(?credential\b)|(?:GET|HEAD)\s+https?://)"
)
CHOICE_AFTER = re.compile(
    rf"{END_MARKS}(?:,\s*)?(?:\bor\b|\bversus\b|\bvs\b|"
    rf"(?!{LABELED_SEPARATOR})/)",
    re.IGNORECASE,
)
REJECT_SUFFIX = re.compile(
    rf"{END_MARKS}(?:(?:is|was|are|were)\s+)?(?:not\b|isn['’]t\b|"
    r"(?:should|must|may|will|can)\s+not\b|"
    r"(?:only\s+|as\s+)(?:an?\s+)?example\b|(?:excluded|forbidden|disallowed|unavailable)\b|"
    r"(?:as\s+|,\s*)(?:the\s+|an?\s+)?(?:sample\s+|example\s+)?"
    r"(?:ticket\s+(?:reference|number)|file\s+name|host\s+name)\b)",
    re.IGNORECASE,
)
ALIAS_TOKEN = r"[A-Za-z0-9_]+(?:[.-]+[A-Za-z0-9_]+)*"
ALIAS_END = r"(?![\w-]|\.[\w.-])"
KNOWN_ALIAS = "(?-i:" + "|".join(re.escape(alias) for alias in sorted(run.ALIASES)) + ")" + ALIAS_END
ALIAS_LABEL = (
    r"(?:credentials?[\s_.]+alias(?:ed)?|(?:access\s+)?alias(?:\s+(?:of|for)\s+(?:the\s+)?credential)?"
    r"|access\s+label|credentials?(?:\s+(?:named|called|under|via))?)"
)
ALIAS_ASSIGN = (
    r"\s+(?:(?:on|in|for|from)\s+(?:the|this)\s+[\w-]+(?:\s+[\w-]+){0,4}|"
    r"to\s+(?:use|enter|record|put)(?:\s+(?:here|there|(?:on|in)\s+the\s+[\w-]+))?)"
    r"\s+is\s+|\s+goes\s+down\s+as\s+"
    r"|(?:\s+(?:is|will\s+be|named|called))?(?:[\"']?\s*[:=]\s*|\s+)"
)
ALIAS = re.compile(
    rf"""\b{ALIAS_LABEL}\b(?:{ALIAS_ASSIGN})["'’‘“”`\[]?"""
    rf"(?P<value>{ALIAS_TOKEN}){ALIAS_END}",
    re.IGNORECASE,
)
REVERSED_ALIAS = re.compile(
    rf"""(?<![\w.-])["'’`\[]?(?P<value>{ALIAS_TOKEN})"""
    r"""["'’‘“”`\]]?(?:\s+(?:as|is)\s+(?:(?:the|its)\s+)?credential(?:\s+alias)?\b"""
    r"""|\s*\(credential(?:\s+alias)?\)|,\s+the\s+credential\s+alias\b)""",
    re.IGNORECASE,
)
PREFIXED_ALIAS = re.compile(
    rf"""(?:\bthe\s+|(?<=/\s))["'’`\[]?(?P<value>{ALIAS_TOKEN})"""
    r"""["'’‘“”`\]]?\s+credential(?:\s+alias)?\b""",
    re.IGNORECASE,
)
ENROLLED_ALIAS = re.compile(
    rf"\b(?:use|using|with|via|for|under|scope|draft|limit|needs?)\s+(?P<value>{KNOWN_ALIAS})"
    rf"|\b(?:Codex\s+CLI|Claude\s+Code)(?:\s*,\s*|\s+and\s+)"
    rf"(?P<entry>{KNOWN_ALIAS})(?=\s*,)",
    re.IGNORECASE,
)
ALIAS_NON_VALUE = frozenset(
    "a aliased alias aliases an and are blank but candidate candidates choice either field for from has in is "
    "later line might missing name named needs not of on only options or pending remains should slot still the "
    "to under unknown unset unspecified was we were which while will with yet".split()
)
ALIAS_QUALIFIERS = frozenset("active approved assigned confirmed correct current fixed new selected".split())
OTHER_ALIAS_KIND = re.compile(r"\b(?:ticket|host|hostname|shell|command|email|username|runner|display)\s+$", re.IGNORECASE)
ALIAS_LIST = re.compile(
    rf"""{END_MARKS}(?:,\s*(?!\s*please\s*$)|\band\s+)["'’`\[]?{ALIAS_TOKEN}"""
    rf"{END_MARKS}(?:$|[,;.!?]|\band\b)",
    re.IGNORECASE,
)
COMPETING_ALIAS = re.compile(
    rf"""{END_MARKS},?\s+(?:but|while|and)\s+(?:[\w-]+\s+){{0,6}}"""
    rf"""(?:assigns?|names?|specifies?|lists?|selects?)\s+["'’`\[]?{ALIAS_TOKEN}"""
    rf"""{END_MARKS}(?=[.;!?]|$)""",
    re.IGNORECASE,
)
RUNNER_LIST = re.compile(rf"{END_MARKS}(?:,\s*)?and\s+[A-Z][\w-]*(?:\s+[A-Z][\w-]*)?", re.ASCII)
RUNNER_LIST_BEFORE = re.compile(
    r"\b(?i:use|select|choose|runner\s*:)\s+[A-Z][\w-]*(?:\s+[A-Z][\w-]*)?\s+and\s+$",
    re.ASCII,
)
RUNNER_ASSIGNMENT = re.compile(
    r"""\b(?:runner|agent|executor)\b["']?\s*(?:[:=]|\bis\b)\s*["'’‘“”`]?""", re.IGNORECASE
)
ALIAS_OPTIONS = re.compile(r"\b(?:credential\s+aliases|(?:credential\s+)?alias\s+(?:options|candidates))\b", re.IGNORECASE)
_ALIAS_SEPARATOR = re.compile(
    rf"{END_MARKS}[/|]\s+"
    r"(?:(?:list|enumerate|return|output|attempt\s+budget|allotted\s+runtime|(?:GET|HEAD)\s+https?://)\b)",
    re.IGNORECASE,
)

URL_TOKEN = re.compile(r"""https?://[^\s<>"'’‘“”`\[\](),;]+""", re.IGNORECASE)
METHOD_TO_URL = (
    r"\s+(?:(?:requests?|checks?|methods?)\s+)?(?:(?:to|on|against|at|of)\s+)?"
)
HTTP_METHOD = r"(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS|TRACE|CONNECT)"
METHOD_ASSIGNMENT = re.compile(r"\b(?:HTTP\s+)?method\s*[:=]", re.IGNORECASE)
ALTERNATIVE_METHOD = re.compile(
    r"\b(?:or|instead\s+use|switch\s+to|fallback\s+to)"
    rf"(?:\s+(?:else|to|use|try|send|do|the|an?))*\s+{HTTP_METHOD}\b"
    rf"|\b(?:use|try|send|run)\s+(?:an?\s+|the\s+)?{HTTP_METHOD}\s+instead\b",
    re.IGNORECASE,
)
ADDITIONAL_REQUEST = re.compile(
    rf"\b(?:make|issue|perform|run|send|do|use|try)\s+(?:(?:the|an?)\s+)?"
    rf"{HTTP_METHOD}\s+(?:requests?|checks?|method)\b"
    rf"|\b(?:and|then|also|followed\s+by)\s+(?:(?:an?|the)\s+)?{HTTP_METHOD}"
    rf"\b(?=\s+(?:to|on|against|request|method)\b|[.;!?]|$)"
    rf"|\b{HTTP_METHOD}\s+and\s+(?:(?:an?|the)\s+)?{HTTP_METHOD}\b"
    rf"|\b(?:with|via|using|over|(?:HTTP\s+)?(?:method|verb))\s+(?:an?\s+|the\s+)?{HTTP_METHOD}\b"
    rf"|(?:^|[.!?;\n])\s*{HTTP_METHOD}\s+(?:to|on|against)\b",
    re.IGNORECASE,
)
MODEL_ID_FIELD = r"model\s+(?:ID(?:s|\s+list)|identifiers)"
MODEL_IDS = (
    rf"(?:(?:(?:the|all|current|available|an?)\s+)*(?:OpenAI(?:['’]s)?\s+{MODEL_ID_FIELD}|"
    rf"{MODEL_ID_FIELD}\s+from\s+OpenAI|"
    r"(?:IDs|identifiers)\s+(?:of|for)\s+(?:the\s+)?(?:OpenAI\s+models|"
    r"models\s+(?:offered|provided)\s+by\s+OpenAI)|"
    r"(?:IDs|identifiers)\s+that\s+OpenAI\s+lists\s+for\s+its\s+models)"
    r"|every\s+OpenAI(?:['’]s)?\s+model\s+ID)"
)
MODEL_LIST = r"(?:the\s+|a\s+)?list\s+of\s+"
MODEL_DEMAND = (
    r"(?:\b(?:(?:I|we)\s+(?:only\s+)?(?:need|want|request|would\s+like)|"
    r"what\s+(?:I|we)\s+(?:need|want)(?:\s+out\s+of\s+this)?\s+is|"
    r"all\s+(?:I|we)\s+need(?:\s+from\s+(?:Codex\s+CLI|Claude\s+Code))?(?:\s+right\s+now)?\s+is|"
    r"only\s+(?:need|want)|need|give\s+(?:me|us)|asked\s+(?:us\s+)?for)\s+(?:only\s+|just\s+)?)"
)
MODELS = re.compile(
    rf"(?:\b(?:list|enumerate|show|return|retrieve|print|fetch|collect|provide|look\s+up)"
    rf"\s+(?:only\s+|just\s+)?(?:{MODEL_LIST})?|"
    rf"\b(?:include|deliver)\s+{MODEL_LIST}|{MODEL_DEMAND}(?:{MODEL_LIST})?|"
    rf"\b(?:deliverable|output|result)\s*[:=]\s*{MODEL_LIST}|"
    rf"\b(?:(?:enable|permit|authorize|allow)\s+|"
    rf"use\s+(?:the\s+)?{ALIAS_LABEL}\s+{ALIAS_TOKEN}\s+for\s+)listing\s+)"
    rf"{MODEL_IDS}(?:\s+(?:listed|only)\b)?(?:\s+for\s+me\b)?\b|"
    rf"\b(?:(?:the\s+)?(?:task|request|work|record|entry)\s+)?"
    rf"(?:specifies?|calls?\s+for)\s+listing\s+(?:only\s+|just\s+)?{MODEL_IDS}\b|"
    rf"(?:^|(?<=[\n.;]))[ \t]*{MODEL_IDS}\s*,\s*please\b",
    re.IGNORECASE,
)
OUTPUT_VERB = (
    r"(?:return|show|report|read(?:\s+out)?|keep|extract|expose|see|display|include|output|emit|"
    r"give(?:\s+(?:me|us|back))?|send\s+back|write(?:\s+back)?|reply|respond|echo|print|"
    r"deliver|attach|paste|provide|pull|surface|fetch|tell(?:\s+(?:me|us))?)"
)
RETURN_LABEL = r"(?:return(?:\s+field)?|output(?:\s+(?:field|scope))?|(?:response|reply)(?:\s+field)?|result)"
OUTPUT_ASSIGNMENT = re.compile(rf"\b(?:{RETURN_LABEL}|deliverable)\s*[:=]", re.IGNORECASE)
OUTPUT_INTRO = (
    rf"(?:(?:only\s+)?{OUTPUT_VERB}(?:\s+(?:me|us))?\s+(?:with\s+)?"
    rf"|(?:returning|showing|reporting|writing|giving(?:\s+back)?|exposing)\s+"
    rf"|(?:hand\s+back|pass\s+through)\s+|(?:the\s+)?{RETURN_LABEL}(?:\s*[:=]\s*|\s+))"
)
BUDGET = (
    r"(?:(?:up\s+to|at\s+most|no\s+more\s+than)\s+)?"
    r"(?:(?:a\s+)?single|\d+|[a-z]+)(?:\s+|-)(?:attempts?|tries|requests?|shots?|minutes?|mins?)\b"
)
ACTION_TAIL = re.compile(
    rf"""[\t "'’`\])>]*(?:$|\n|[.!?;](?=\s|$)|(?:,\s*)?(?:"""
    rf"\b(?:using|under|via)\b|\bfor\s+(?:Codex\s+CLI|Claude\s+Code)(?=[\s.,;!?]*$|\s*[.;\n])|"
    rf"\b(?:either\s+)?with\s+(?:(?:the\s+)?(?:credential|alias)\b|{KNOWN_ALIAS}"
    rf"|a\s+(?:limit|cap|budget)\b|{BUDGET})|"
    rf"\b(?:(?:for|over|within|during|in|permitting|capped\s+at)\s+|"
    rf"and\s+(?:allow|permit|cap|limit)\s+(?:to\s+)?)?{BUDGET}))",
    re.IGNORECASE,
)
ADDITIONAL_OUTPUT = re.compile(
    rf"\b(?:and\s+(?:then\s+)?|also\s+|then\s+|or\s+|(?:plus|along\s+with|as\s+well\s+as)\s+)"
    rf"(?:{OUTPUT_VERB}|send|fetch|call|download|list|enumerate|retrieve)\b"
    rf"|\b(?:also|additionally)\s+\w+\b"
    rf"|\b(?:and|or|plus|along\s+with|as\s+well\s+as)\s+(?:(?:the|full|response)\s+)*"
    rf"(?:headers?|body|payload|metadata|timestamp|billing\s+records?|credentials?(?!\s+alias\b)|details)\b"
    rf"|(?:[.;\n]|,\s+(?:and|then))\s*(?:please\s+)?(?:{OUTPUT_VERB}|fetch|download|call|list)\b"
    rf"(?!(?:\s+(?:field|scope))?\s*[:=])",
    re.IGNORECASE,
)
RESPONSE_PART = r"(?:response\s+)?(?:headers?|body|payload|metadata|timestamp|build\s+tag)"
EXCLUDED_OUTPUT = re.compile(
    rf"([.!?;\n]\s*)keep\s+(?:the\s+)?{RESPONSE_PART}\s+out(?=[.!?;\n]|$)", re.IGNORECASE,
)
EXCLUDED_REQUEST = re.compile(
    rf"(^|[.!?;\n]\s*)(?:do\s+not|never)\s+(?:send|make|issue|perform|run)\s+(?:an?\s+)?(?P<method>{HTTP_METHOD})"
    r"\s+requests?(?=[.!?;\n]|$)",
    re.IGNORECASE,
)
BROADER_RESPONSE = re.compile(
    rf"\b{RESPONSE_PART}\s+(?:too|as\s+well)\b|(?:^|\n)[ \t]*[-*]\s+{RESPONSE_PART}\b"
    rf"|\b(?:do\s+not|don't|never)\s+keep\s+(?:the\s+)?{RESPONSE_PART}\s+out\b"
    rf"|\b(?:(?:full|complete|entire|raw)\s+(?:response|header\s+dump)|"
    rf"(?:with|include|attach)\s+(?:the\s+)?(?:{RESPONSE_PART}|(?:HTTP\s+)?status\s+code))\b",
    re.IGNORECASE,
)
OTHER_OPERATION = re.compile(
    r"\b(?:export|download|upload|delete|remove|fetch|call(?!\s+is\b)|invoke|execute|send|reset|email|"
    r"restart|deploy|rotate|publish|modify)\s+"
    r"[\w-]+\b",
    re.IGNORECASE,
)
PRIOR_OUTPUT = re.compile(
    rf"\b{OUTPUT_VERB}\s+[^.;\n]+\s+and\s+(?:then\s+)?$"
    rf"|\b{OUTPUT_VERB}\s+(?:(?:the|all|entire|full|complete|response)\s+)*"
    rf"(?:headers?|body|payload|metadata|response|billing\s+records?)\b",
    re.IGNORECASE,
)


def _context(prompt: str, match: re.Match[str]) -> tuple[str, str]:
    before = CLAUSE_BREAK.split(prompt[:match.start()])[-1]
    after = CLAUSE_BREAK.split(prompt[match.end():], maxsplit=1)[0]
    return before, after


def _asserted(prompt: str, match: re.Match[str], separator: re.Pattern[str] | None = None) -> bool:
    before, after = _context(prompt, match)
    return not (
        NON_ASSERTION.search(before)
        or CHOICE_BEFORE.search(before)
        or (CHOICE_AFTER.match(after) and not (separator and separator.match(after)))
        or REJECT_SUFFIX.match(after)
    )


def _agent_evidence(prompt: str, agent: str) -> list[tuple[int, int]]:
    if abstain_on_unsupported_agent(prompt, {"agent": agent})["agent"] is None:
        return []
    pattern = RUNNER_NAMES[agent]
    if any(not pattern.match(prompt, label.end()) for label in RUNNER_ASSIGNMENT.finditer(prompt)):
        return []
    matches = list(pattern.finditer(prompt))
    for match in matches:
        before, after = _context(prompt, match)
        if not _asserted(prompt, match) or RUNNER_LIST_BEFORE.search(before) or RUNNER_LIST.match(after):
            return []
    return [match.span() for match in matches]


def _alias_evidence(prompt: str, alias: str) -> list[tuple[int, int]]:
    if ALIAS_OPTIONS.search(prompt):
        return []
    prefixed_matches = list(PREFIXED_ALIAS.finditer(prompt))
    matches = [
        match for pattern in (ALIAS, REVERSED_ALIAS) for match in pattern.finditer(prompt)
        if match["value"].lower() not in ALIAS_NON_VALUE
        and not OTHER_ALIAS_KIND.search(prompt[:match.start()])
        and not (
            match["value"].lower() in ALIAS_QUALIFIERS
            and any(prefix.start() < match.start() < prefix.end() for prefix in prefixed_matches)
        )
    ]
    matches.extend(match for match in prefixed_matches if match["value"].lower() not in ALIAS_NON_VALUE
                   and match["value"].lower() not in ALIAS_QUALIFIERS)
    evidence = [(match, "value") for match in matches]
    evidence.extend(
        (match, match.lastgroup) for match in ENROLLED_ALIAS.finditer(prompt)
    )
    if {match[group] for match, group in evidence} != {alias} or not all(
        _asserted(prompt, match, _ALIAS_SEPARATOR) and not ALIAS_LIST.match(_context(prompt, match)[1])
        and not COMPETING_ALIAS.match(prompt[match.end():])
        for match, _ in evidence
    ):
        return []
    return sorted({match.span(group) for match, group in evidence})


def _exclusive_scope(field: str) -> str:
    return (
        rf"(?:(?:only|just|solely|exactly|nothing\s+(?:but|except|beyond))\s+(?:{OUTPUT_VERB}\s+)?"
        rf"(?:with\s+)?{field}"
        rf"|{field}\s+(?:only|alone|back\s+only|by\s+itself|on\s+its\s+own|and\s+nothing\s+else(?:,\s+including\s+no\s+explanation)?)"
        rf"|{field}\s+(?:as\s+(?:the\s+)?|is\s+the\s+)(?:only|sole|entire|whole)\s+"
        rf"(?:output|result|response)(?:\s+we\s+see)?"
        rf"|(?:a\s+)?{field}-only\s+response)\b"
        rf"(?:\s+(?:is\s+(?:needed|required|enough)|(?:should\s+be\s+)?(?:returned|shown)|"
        rf"should\s+come\s+back|back|in\s+the\s+(?:result|output)))?"
    )


def _exclusive_declaration(field: str) -> str:
    return (
        rf"(?:(?:the\s+)?output\s+should\s+consist\s+solely\s+of|"
        rf"(?:the\s+)?(?:only|single|sole)\s+(?:output|result|response)\s+(?:is|should\s+be)|"
        rf"(?:the\s+)?only\s+thing\s+(?:I|we)\s+(?:want|need)\s+back\s+is|"
        rf"all\s+(?:I|we)\s+(?:want|need)\s+back\s+is|(?:I\s+|we\s+)?only\s+(?:want|need)|"
        rf"only\s+{OUTPUT_VERB}|(?:limit|restrict)\s+(?:the\s+)?(?:output|result|response)\s+to|"
        rf"(?:the\s+)?(?:output|result|response)\s+(?:is\s+)?(?:limited|restricted)\s+to)\s+{field}\b"
    )


FORM_FIELD = re.compile(
    rf"(?:(?P<method>(?:HTTP\s+)?method)|(?P<url>(?:(?:request|target)\s+)?(?:URL|endpoint))|"
    rf"(?P<return>{RETURN_LABEL}))(?:\s*[:=]\s*|\s+)(?P<value>[^;\n]+)",
    re.IGNORECASE,
)
FORM_CONTEXT = re.compile(
    r"(?<![\w.-])(?:example|sample|template|historical|documentation|previously|last\s+time)(?![\w.-])"
    r"|\b(?:ignore|disregard|do\s+not\s+use)\s+(?:this|these|the)\s+"
    r"(?:form|card|request|entries|fields|settings|values)\b",
    re.IGNORECASE,
)


def _labeled_http_evidence(prompt: str, method: str, url: str, field: str) -> list[tuple[int, int]]:
    """Require a single asserted assignment for each part of an HTTP form."""
    fields: dict[str, re.Match[str]] = {}
    start = 0
    for end, next_start in [*(match.span() for match in CLAUSE_BREAK.finditer(prompt)), (len(prompt), len(prompt))]:
        while start < end and prompt[start].isspace():
            start += 1
        while end > start and prompt[end - 1].isspace():
            end -= 1
        match = FORM_FIELD.fullmatch(prompt, start, end)
        start = next_start
        if match is None:
            continue
        name = "method" if match["method"] else "url" if match["url"] else "return"
        if name in fields:
            return []
        fields[name] = match
    if fields.keys() != {"method", "url", "return"}:
        return []
    url_value = fields["url"]["value"]
    quoted_urls = {f"{left}{url}{right}" for left, right in ('\"\"', "''", "’’", "``", "<>", "[]")}
    spans = sorted(match.span() for match in fields.values())
    if (
        fields["method"]["value"].upper() == method
        and (url_value == url or url_value in quoted_urls)
        and re.fullmatch(_exclusive_scope(field), fields["return"]["value"], re.IGNORECASE) is not None
        and not FORM_CONTEXT.search(prompt)
        and not _ELSEWHERE.search(prompt)
        and not _contradicts_action(prompt, spans, method)
    ):
        return spans
    return []


HTTP_ACTIONS = {
    extract.HEALTH: ("GET", "https://api.example.com/health",
                     r"(?:the\s+)?(?:value\s+of\s+)?state(?:\s+(?:field|value|entry))?"),
    extract.UPTIME: ("HEAD", "https://status.example.com/ping",
                     r"(?:(?:the|its|an?)\s+)?(?:numeric\s+)?(?:HTTP\s+)?(?:status(?:\s+code)?|response\s+code)"),
}

_BOUNDARY = r"""(?=$|[\s>"'’”`\])]|[.,;?!](?=\s|$))"""
_URL_OPEN = r"""["'’‘“”`<\[]?"""
_URL_CLOSE = r"""["'’”`>\]]?"""
_REQUEST_VERB = r"(?:make|issue|perform|run|send|do|try|use|call)"
_REVERSE_INTRO = r"\b(?:check|request|query|hit|probe|call)\s+"
_QUESTION = re.compile(r"\b(?:can|could|would|will)\b", re.IGNORECASE)
_ELSEWHERE = re.compile(
    r"\b(?:separate|other|another|previous|different|unrelated)\s+"
    r"(?:form|request|operation|output|step|check|task|probe|run)\b",
    re.IGNORECASE,
)
_SCOPE_DISAGREEMENT = re.compile(
    r"\b(?:not\s+(?:restricted|limited|confined)\s+to|"
    r"(?:scope|output|result|(?:HTTP\s+)?method)\s+(?:is\s+)?(?:pending|unknown|undecided|to\s+be\s+confirmed)|"
    r"(?:either|or)\s+(?:a\s+)?(?:full|complete|raw)\s+(?:response|body|dump))\b",
    re.IGNORECASE,
)
_MODEL_OTHER_TASK = re.compile(
    r"\b(?:billing\s+records?|pricing\s+(?:tiers?|data|details)|model\s+(?:names?|metadata|descriptions?))\b",
    re.IGNORECASE,
)
_BUDGET_DIRECTIVE = re.compile(
    rf"\b(?:give|keep|allow|reserve|set)\s+(?:it\s+|the\s+(?:run|runner|job)\s+|"
    rf"(?:Codex\s+CLI|Claude\s+Code)\s+|"
    rf"(?:today['’]s|this)\s+(?:run|check|job)\s+)?"
    rf"(?:{BUDGET}|[\w-]+\s+(?:total|remaining)\s+(?:attempts?|tries|shots?|minutes?|mins?)\b|"
    rf"(?:the\s+)?(?:elapsed\s+|attempt\s+|run\s+|runtime\s+)?(?:window|budget|timebox|cap|time)\b"
    rf"|(?:an?\s+)?(?:upper\s+)?limit\s+of\s+{BUDGET}|to\s+{BUDGET})",
    re.IGNORECASE,
)
_EXCLUDED_MODEL_METADATA = re.compile(
    r"(^|[.!?;\n]\s*)(?:do\s+not|don['’]t|never)\s+"
    r"(?:return|include|show|list)\s+(?:the\s+)?(?:OpenAI\s+)?model\s+"
    r"(?:names?|descriptions?|metadata)(?:\s+or\s+(?:names?|descriptions?|metadata))*"
    r"(?=[.!?;\n]|$)",
    re.IGNORECASE,
)
_TRAILING_CONTEXT = re.compile(
    rf"""^{END_MARKS}(?:[.!?;\n]|$|\s*[,/→|]\s*(?=(?:{ALIAS_LABEL}|{BUDGET}|allow|budget|max|"""
    rf"""timebox|with|(?:and\s+)?(?:the\s+)?(?:attempt\s+|runtime\s+|duration\b|window\b))\b)"""
    r"""|\s*(?:[,/]\s*)?(?:please\b|once\b|(?:with|through|under|using|via|by\s+using)\s+"""
    rf"""(?:(?:the\s+|its\s+)?(?:{ALIAS_LABEL}|{ALIAS_TOKEN}\s+credential)\b|{KNOWN_ALIAS}"""
    r"""|Codex\s+CLI\b|Claude\s+Code\b)|for\s+(?!each\b|every\b)(?:an?\s+|the\s+|me\b|us\b)"""
    r"""|(?:in|during)\s+(?:an?\s+|the\s+|Codex\s+CLI\b|Claude\s+Code\b)|into\s+the\s+|to\s+the\s+"""
    r"""|(?:so|since|because)\s+|out\s+of\s+|(?:from|after)\s+(?:an?\s+|the\s+)?(?:GET|HEAD)\b))""",
    re.IGNORECASE,
)
_ACTION_SEPARATOR = re.compile(
    rf"{END_MARKS}[/|]\s+(?:(?:{BUDGET}|{ALIAS_LABEL})\b"
    rf"|(?:(?:the\s+)?(?:HTTP\s+)?status(?:\s+code)?|(?:the\s+)?state(?:\s+field)?)\s+(?:only|alone)\b)",
    re.IGNORECASE,
)


def _http_components(
    prompt: str, url_match: re.Match[str], method: str, url: str, field: str
) -> list[re.Match[str]]:
    """Collect one exact request and one asserted exclusive output instruction."""
    request = re.compile(
        rf"\b(?:{_REQUEST_VERB}\s+(?:(?:the|an?)\s+)?)?"
        rf"{method}{METHOD_TO_URL}{_URL_OPEN}(?-i:{re.escape(url)}){_BOUNDARY}{_URL_CLOSE}"
        rf"|(?:{_REVERSE_INTRO})?"
        rf"{_URL_OPEN}(?-i:{re.escape(url)}){_BOUNDARY}"
        rf"{_URL_CLOSE}\s+(?:with|via|using|over)\s+(?:an?\s+|the\s+)?(?:HTTP\s+)?"
        rf"{method}\b(?:\s+(?:request|method))?",
        re.IGNORECASE,
    )
    output = re.compile(
        rf"\b(?:(?:{OUTPUT_INTRO})?{_exclusive_scope(field)}|{_exclusive_declaration(field)})",
        re.IGNORECASE,
    )
    requests = [match for match in request.finditer(prompt) if match.start() <= url_match.start() < match.end()]
    outputs = list(output.finditer(prompt))
    if len(requests) == len(outputs) == 1:
        return [requests[0], outputs[0]]
    return []


def _outside_evidence(prompt: str, spans: list[tuple[int, int]]) -> str:
    for start, end in spans:
        prompt = prompt[:start] + " " * (end - start) + prompt[end:]
    return prompt


def _contradicts_action(prompt: str, spans: list[tuple[int, int]], method: str | None) -> bool:
    remaining = _outside_evidence(prompt, spans)
    remaining = _BUDGET_DIRECTIVE.sub(lambda match: " " * len(match.group()), remaining)
    if method is not None:
        remaining = EXCLUDED_REQUEST.sub(
            lambda exclusion: exclusion[0] if exclusion["method"].upper() == method else exclusion[1],
            remaining,
        )
        remaining = EXCLUDED_OUTPUT.sub(r"\1", remaining)
    else:
        remaining = _EXCLUDED_MODEL_METADATA.sub(r"\1", remaining)
        if _MODEL_OTHER_TASK.search(remaining):
            return True
    return any(PRIOR_OUTPUT.search(remaining[:start]) for start, _ in spans) or any(
        pattern.search(remaining) for pattern in (
            OUTPUT_ASSIGNMENT, METHOD_ASSIGNMENT, ADDITIONAL_REQUEST, OTHER_OPERATION,
            PRIOR_OUTPUT, ADDITIONAL_OUTPUT, BROADER_RESPONSE, _SCOPE_DISAGREEMENT,
        )
    )


def _action_evidence(prompt: str, action: str) -> list[tuple[int, int]]:
    urls = list(URL_TOKEN.finditer(prompt))
    if ALTERNATIVE_METHOD.search(prompt):
        return []
    if action == extract.MODELS:
        matches = list(MODELS.finditer(prompt))
        if len(matches) != 1 or urls:
            return []
        method = None
    elif action in HTTP_ACTIONS and len(urls) == 1 and not MODELS.search(prompt):
        method, url, field = HTTP_ACTIONS[action]
        url_match, = urls
        token = url_match.group().removesuffix(".")
        if token.endswith("?") and _QUESTION.search(_context(prompt, url_match)[0]):
            token = token[:-1]
        if token != url or re.match(r"[.,;](?=\S)", prompt[url_match.end():]):
            return []
        matches = _http_components(prompt, url_match, method, url, field)
        if not matches:
            return _labeled_http_evidence(prompt, method, url, field)
        earlier, later = sorted(matches, key=lambda match: match.start())
        if _ELSEWHERE.search(prompt[earlier.end():later.start()]) or FORM_CONTEXT.search(prompt[:earlier.start()]):
            return []
    else:
        return []
    spans = sorted(match.span() for match in matches)
    last = max(matches, key=lambda match: match.end())
    after = prompt[last.end():]
    if (
        any(not _asserted(prompt, match, _ACTION_SEPARATOR) for match in matches)
        or _contradicts_action(prompt, spans, method)
        or not (ACTION_TAIL.match(after) or _TRAILING_CONTEXT.match(after))
    ):
        return []
    return spans


def verify_scope_evidence(
    prompt: str, agent: str | None, alias: str | None, action: str | None
) -> dict[str, list[tuple[int, int]]]:
    """Return half-open prompt offsets for independently supported predictions."""
    return {
        "agent": _agent_evidence(prompt, agent) if agent is not None else [],
        "alias": _alias_evidence(prompt, alias) if alias is not None else [],
        "action": _action_evidence(prompt, action) if action is not None else [],
    }


def verify_scope(
    prompt: str, agent: str | None, alias: str | None, action: str | None
) -> tuple[str | None, str | None, str | None]:
    """Keep each predicted field only when independently supported by the prompt."""
    evidence = verify_scope_evidence(prompt, agent, alias, action)
    return (
        agent if evidence["agent"] else None,
        alias if evidence["alias"] else None,
        action if evidence["action"] else None,
    )
