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
END_MARKS = r"""[\s"'’`\])>]*"""
CHOICE_AFTER = re.compile(
    rf"{END_MARKS}(?:,\s*)?(?:\bor\b|\bversus\b|\bvs\b|"
    rf"/(?!\s+(?:[\w.-]+\s+credential\s+alias\b|(?:GET|HEAD)\s+https?://)))",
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
ALIAS_LABEL = r"(?:credential\s+alias|alias|access\s+label|credentials?\s+(?:named|called|under|via))"
ALIAS_ASSIGN = (
    r"\s+(?:(?:on|in|for)\s+(?:the|this)\s+[\w-]+|"
    r"to\s+(?:use|enter|record|put)(?:\s+(?:here|there|(?:on|in)\s+the\s+[\w-]+))?)"
    r"\s+is\s+"
    r"|(?:\s+(?:is|will\s+be|named|called))?(?:\s*[:=]\s*|\s+)"
)
ALIAS = re.compile(
    rf"""\b{ALIAS_LABEL}\b(?:{ALIAS_ASSIGN})["'’`\[]?"""
    rf"(?P<value>{ALIAS_TOKEN}){ALIAS_END}",
    re.IGNORECASE,
)
REVERSED_ALIAS = re.compile(
    rf"""(?<![\w.-])["'’`\[]?(?P<value>{ALIAS_TOKEN})"""
    r"""["'’`\]]?\s+as\s+(?:(?:the|its)\s+)?credential\s+alias\b""",
    re.IGNORECASE,
)
PREFIXED_ALIAS = re.compile(
    rf"""(?:\bthe\s+|(?<=/\s))["'’`\[]?(?P<value>{ALIAS_TOKEN})"""
    r"""["'’`\]]?\s+credential\s+alias\b""",
    re.IGNORECASE,
)
ENROLLED_ALIAS = re.compile(
    rf"\b(?:use|using|with|via|for|under|scope|draft|limit|needs?)\s+(?P<value>{KNOWN_ALIAS})"
    rf"|\b(?:Codex\s+CLI|Claude\s+Code)(?:\s*,\s*|\s+and\s+)"
    rf"(?P<entry>{KNOWN_ALIAS})(?=\s*,)",
    re.IGNORECASE,
)
ALIAS_NON_VALUE = frozenset(
    "a an and are blank candidate candidates choice either for from has in is later line missing name "
    "not on or pending slot still the to unknown unset unspecified was will with yet".split()
)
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

URL_TOKEN = re.compile(r"""https?://[^\s<>"'’`\[\](),;]+""", re.IGNORECASE)
METHOD_TO_URL = (
    r"\s+(?:(?:requests?|checks?|methods?)\s+)?(?:(?:to|on|against|at|of)\s+)?"
)
HTTP_REQUEST = re.compile(
    rf"""\b(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS|TRACE|CONNECT){METHOD_TO_URL}["'’`<\[]?https?://""",
    re.IGNORECASE,
)
HTTP_METHOD = r"(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS|TRACE|CONNECT)"
METHOD_ASSIGNMENT = re.compile(r"\b(?:HTTP\s+)?method\s*[:=]", re.IGNORECASE)
ALTERNATIVE_METHOD = re.compile(
    r"\b(?:or|instead\s+use|switch\s+to|fallback\s+to)"
    rf"(?:\s+(?:else|to|use|try|send|do|the|an?))*\s+{HTTP_METHOD}\b",
    re.IGNORECASE,
)
ADDITIONAL_REQUEST = re.compile(
    rf"\b(?:make|issue|perform|run|send|do|use|try)\s+(?:(?:the|an?)\s+)?"
    rf"{HTTP_METHOD}\s+(?:requests?|checks?|method)\b",
    re.IGNORECASE,
)
MODEL_ID_FIELD = r"model\s+(?:ID(?:s|\s+list)|identifiers)"
MODEL_IDS = (
    rf"(?:(?:(?:the|all)\s+)?(?:OpenAI(?:['’]s)?\s+{MODEL_ID_FIELD}|"
    rf"{MODEL_ID_FIELD}\s+from\s+OpenAI|"
    r"(?:IDs|identifiers)\s+(?:of|for)\s+(?:OpenAI\s+models|models\s+(?:offered|provided)\s+by\s+OpenAI))"
    r"|every\s+OpenAI(?:['’]s)?\s+model\s+ID)"
)
MODELS = re.compile(
    rf"\b(?:(?:list(?:ing)?|enumerate|show|return|retrieve)\s+(?:only\s+|just\s+)?"
    rf"|(?:(?:deliverable|output|result)\s*[:=]\s*(?:a\s+)?"
    rf"|(?:(?:I|we)\s+(?:need|want|request|would\s+like)"
    rf"|what\s+(?:I|we)\s+(?:need|want)(?:\s+out\s+of\s+this)?\s+is"
    rf"|give\s+(?:me|us))\s+a\s+|(?:print|fetch|retrieve)\s+(?:a|the)\s+)list\s+of\s+"
    rf"|(?:only\s+(?:need|want)|(?:need|want)\s+only)\s+)"
    rf"{MODEL_IDS}(?:\s+only\b)?(?:\s+for\s+me\b)?\b",
    re.IGNORECASE,
)
OUTPUT_VERB = r"(?:return|show|report|read|keep|extract|expose|see|display|include|output|emit)"
RETURN_LABEL = r"(?:return(?:\s+field)?|output(?:\s+(?:field|scope))?|(?:response|reply)(?:\s+field)?|result)"
OUTPUT_ASSIGNMENT = re.compile(rf"\b(?:{RETURN_LABEL}|deliverable)\s*[:=]", re.IGNORECASE)
OUTPUT_INTRO = (
    rf"(?:(?:only\s+)?{OUTPUT_VERB}(?:\s+(?:me|us))?\s+|(?:returning|showing|reporting)\s+|"
    rf"(?:hand\s+back|pass\s+through|exposing)\s+|{RETURN_LABEL}\s*[:=]\s*)"
)
SCOPE_JOIN = (
    rf"(?:\s*(?:[,;.]|\n|\s[/→]\s)\s*|\s+)"
    rf"(?:(?:and|then|with|for|to)\s+)?(?:it\s+should\s+)?"
)
ALIAS_CLAUSE = (
    rf"""(?:\s*\.\s+{ALIAS_LABEL}\b(?:{ALIAS_ASSIGN})["'’`\[]?{ALIAS_TOKEN}["'’`\]]?)?"""
)
BUDGET = (
    r"(?:(?:up\s+to|at\s+most|no\s+more\s+than)\s+)?"
    r"(?:(?:a\s+)?single|\d+|[a-z]+)(?:\s+|-)(?:attempts?|tries|requests?|minutes?)\b"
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
    rf"(?:headers?|body|payload|metadata|timestamp|billing\s+records?|credentials?|details)\b"
    rf"|(?:[.;\n]|,\s+(?:and|then))\s*(?:please\s+)?(?:{OUTPUT_VERB}|fetch|download|call|list)\b"
    rf"(?!(?:\s+(?:field|scope))?\s*[:=])",
    re.IGNORECASE,
)
RESPONSE_PART = r"(?:response\s+)?(?:headers?|body|payload|metadata|timestamp)"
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
    rf"|\b(?:do\s+not|don't|never)\s+keep\s+(?:the\s+)?{RESPONSE_PART}\s+out\b",
    re.IGNORECASE,
)
OTHER_OPERATION = re.compile(
    r"\b(?:export|download|upload|delete|remove|fetch|call(?!\s+is\b)|invoke|execute|send|reset|email)\s+"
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


def _asserted(prompt: str, match: re.Match[str]) -> bool:
    before, after = _context(prompt, match)
    return not (
        NON_ASSERTION.search(before)
        or CHOICE_BEFORE.search(before)
        or CHOICE_AFTER.match(after)
        or REJECT_SUFFIX.match(after)
    )


def _agent_supported(prompt: str, agent: str) -> bool:
    if abstain_on_unsupported_agent(prompt, {"agent": agent})["agent"] is None:
        return False
    for match in RUNNER_NAMES[agent].finditer(prompt):
        before, after = _context(prompt, match)
        if not _asserted(prompt, match) or RUNNER_LIST_BEFORE.search(before) or RUNNER_LIST.match(after):
            return False
    return True


def _alias_supported(prompt: str, alias: str) -> bool:
    prefixed_matches = list(PREFIXED_ALIAS.finditer(prompt))
    matches = [
        match for pattern in (ALIAS, REVERSED_ALIAS) for match in pattern.finditer(prompt)
        if match["value"].lower() not in ALIAS_NON_VALUE
        and not OTHER_ALIAS_KIND.search(prompt[:match.start()])
        and not (
            match["value"].lower() in {"assigned", "confirmed", "correct", "fixed", "selected"}
            and any(prefix.start() < match.start() < prefix.end() for prefix in prefixed_matches)
        )
    ]
    matches.extend(prefixed_matches)
    evidence = [(match["value"], match) for match in matches]
    evidence.extend(
        (match["value"] or match["entry"], match) for match in ENROLLED_ALIAS.finditer(prompt)
    )
    return {value for value, _ in evidence} == {alias} and all(
        _asserted(prompt, match) and not ALIAS_LIST.match(_context(prompt, match)[1])
        and not COMPETING_ALIAS.match(prompt[match.end():])
        for _, match in evidence
    )


def _http_pattern(method: str, url: str, field: str) -> re.Pattern[str]:
    request = (
        rf"\b(?:(?:make|issue|perform|run|send|do)\s+(?:an?\s+)?)?"
        rf"{method}{METHOD_TO_URL}"
        rf"""["'’`<\[]?(?-i:{re.escape(url)})(?=$|[\s>"'’`\])]|[.,;](?=\s|$))"""
        rf"""["'’`>\]]?"""
    )
    scope = _exclusive_scope(field)
    credential = rf"(?:\s+(?:with|via|using|under)\s+(?:(?:the\s+)?credential\s+alias\s+{ALIAS_TOKEN}|{KNOWN_ALIAS}))?"
    return re.compile(
        rf"(?:{request}{credential}{ALIAS_CLAUSE}{SCOPE_JOIN}"
        rf"(?:(?:{OUTPUT_INTRO})?{scope}|{_exclusive_declaration(field)})|"
        rf"\b(?:(?:{OUTPUT_INTRO})?{scope}|read\s+{field}|{_exclusive_declaration(field)}|"
        rf"only\s+give\s+(?:Codex\s+CLI|Claude\s+Code)\s+{field})"
        rf"\s+(?:from|via|using|after)\s+(?:an?\s+)?{request})",
        re.IGNORECASE,
    )


def _exclusive_scope(field: str) -> str:
    return (
        rf"(?:(?:only|just|nothing\s+(?:but|except|beyond))\s+(?:{OUTPUT_VERB}\s+)?{field}"
        rf"|{field}\s+(?:only|alone|and\s+nothing\s+else(?:,\s+including\s+no\s+explanation)?)"
        rf"|{field}\s+(?:as\s+(?:the\s+)?|is\s+the\s+)(?:only|sole|entire|whole)\s+"
        rf"(?:output|result|response)(?:\s+we\s+see)?"
        rf"|(?:a\s+)?{field}-only\s+response)\b"
        rf"(?:\s+(?:is\s+(?:needed|required)|returned|in\s+the\s+(?:result|output)))?"
    )


def _exclusive_declaration(field: str) -> str:
    return (
        rf"(?:(?:the\s+)?output\s+should\s+consist\s+solely\s+of|"
        rf"(?:the\s+)?only\s+output\s+should\s+be|"
        rf"all\s+(?:I|we)\s+(?:want|need)\s+back\s+is|"
        rf"only\s+{OUTPUT_VERB}|(?:limit|restrict)\s+(?:the\s+)?(?:output|result|response)\s+to)\s+{field}\b"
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


def _labeled_http_supported(prompt: str, method: str, url: str, field: str) -> bool:
    """Require a single asserted assignment for each part of an HTTP form."""
    clauses = [part.strip() for part in CLAUSE_BREAK.split(prompt)]
    fields: dict[str, str] = {}
    for clause in clauses:
        match = FORM_FIELD.fullmatch(clause)
        if match is None:
            continue
        name = "method" if match["method"] else "url" if match["url"] else "return"
        if name in fields:
            return False
        fields[name] = match["value"]
    if fields.keys() != {"method", "url", "return"}:
        return False
    url_value = fields["url"]
    quoted_urls = {f"{left}{url}{right}" for left, right in ('\"\"', "''", "’’", "``", "<>", "[]")}
    return (
        fields["method"].upper() == method
        and (url_value == url or url_value in quoted_urls)
        and re.fullmatch(_exclusive_scope(field), fields["return"], re.IGNORECASE) is not None
        and len(list(OUTPUT_ASSIGNMENT.finditer(prompt))) <= 1
        and len(list(METHOD_ASSIGNMENT.finditer(prompt))) <= 1
        and not ADDITIONAL_REQUEST.search(prompt)
        and not OTHER_OPERATION.search(prompt)
        and not ADDITIONAL_OUTPUT.search(prompt)
        and not FORM_CONTEXT.search(prompt)
    )


HTTP_ACTIONS = {
    extract.HEALTH: ("GET", "https://api.example.com/health",
                     r"(?:the\s+)?(?:value\s+of\s+)?state(?:\s+(?:field|value))?"),
    extract.UPTIME: ("HEAD", "https://status.example.com/ping",
                     r"(?:(?:the|its)\s+)?(?:numeric\s+)?(?:HTTP\s+)?(?:status(?:\s+code)?|response\s+code)"),
}
HTTP_PATTERNS = {action: _http_pattern(*parts) for action, parts in HTTP_ACTIONS.items()}


def _action_supported(prompt: str, action: str) -> bool:
    urls = [match.group().removesuffix(".") for match in URL_TOKEN.finditer(prompt)]
    if ALTERNATIVE_METHOD.search(prompt) or BROADER_RESPONSE.search(prompt):
        return False
    if action == extract.MODELS:
        if urls or METHOD_ASSIGNMENT.search(prompt):
            return False
        pattern = MODELS
    elif action in HTTP_ACTIONS:
        parts = HTTP_ACTIONS[action]
        if urls != [parts[1]] or MODELS.search(prompt):
            return False
        requests = list(HTTP_REQUEST.finditer(prompt))
        if not requests:
            return _labeled_http_supported(prompt, *parts)
        if len(requests) != 1 or METHOD_ASSIGNMENT.search(prompt):
            return False
        pattern = HTTP_PATTERNS[action]
    else:
        return False

    matches = list(pattern.finditer(prompt))
    if len(matches) != 1:
        return False
    match, = matches
    before = prompt[:match.start()]
    after = prompt[match.end():]
    before_operations = before
    after_output = after
    if action in HTTP_ACTIONS:
        method = HTTP_ACTIONS[action][0]
        before_operations = EXCLUDED_REQUEST.sub(
            lambda exclusion: exclusion[0] if exclusion["method"].upper() == method else exclusion[1],
            before,
        )
        after_output = EXCLUDED_OUTPUT.sub(r"\1", after)
    return (
        _asserted(prompt, match)
        and not OUTPUT_ASSIGNMENT.search(before)
        and not OUTPUT_ASSIGNMENT.search(after)
        and not ADDITIONAL_REQUEST.search(before_operations)
        and not ADDITIONAL_REQUEST.search(after)
        and not OTHER_OPERATION.search(before_operations)
        and not PRIOR_OUTPUT.search(before)
        and not OTHER_OPERATION.search(after)
        and not ADDITIONAL_OUTPUT.search(after_output)
        and ACTION_TAIL.match(after) is not None
    )


def verify_scope(
    prompt: str, agent: str | None, alias: str | None, action: str | None
) -> tuple[str | None, str | None, str | None]:
    """Keep each predicted field only when independently supported by the prompt."""
    return (
        agent if agent is not None and _agent_supported(prompt, agent) else None,
        alias if alias is not None and _alias_supported(prompt, alias) else None,
        action if action is not None and _action_supported(prompt, action) else None,
    )
