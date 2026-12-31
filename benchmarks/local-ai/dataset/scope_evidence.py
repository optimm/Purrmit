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
    r"(?:comment|label|example|log)\s+(?:reads?|says?|mentions?|shows?)\b|"
    r"if\s+(?:we|you|it|the)\b)",
    re.IGNORECASE,
)
CHOICE_BEFORE = re.compile(
    r"\b(?:either|versus|vs\.?|between)\s+(?:\w+\s+){0,3}$|\bor\s+(?:\w+\s+){0,2}$",
    re.IGNORECASE,
)
END_MARKS = r"""[\s"'’`\])>]*"""
CHOICE_AFTER = re.compile(
    rf"{END_MARKS}(?:,\s*)?(?:\bor\b|\bversus\b|\bvs\b|/)",
    re.IGNORECASE,
)
REJECT_SUFFIX = re.compile(
    rf"{END_MARKS}(?:(?:is|was|are|were)\s+)?(?:not\b|isn['’]t\b|"
    r"(?:only\s+|as\s+)(?:an?\s+)?example\b|(?:excluded|forbidden|disallowed|unavailable)\b|"
    r"as\s+(?:the\s+|an?\s+)?(?:ticket\s+(?:reference|number)|file\s+name|host\s+name)\b)",
    re.IGNORECASE,
)
ALIAS_TOKEN = r"[A-Za-z0-9_]+(?:[.-]+[A-Za-z0-9_]+)*"
ALIAS_END = r"(?![\w-]|\.[\w.-])"
KNOWN_ALIAS = "(?-i:" + "|".join(re.escape(alias) for alias in sorted(run.ALIASES)) + ")" + ALIAS_END
ALIAS = re.compile(
    rf"""\b(?:alias|access\s+label|credentials?\s+(?:named|called|under|via))\b"""
    r"""(?:\s+(?:is|named|called))?(?:\s*[:=]\s*|\s+)["'’`\[]?"""
    rf"(?P<value>{ALIAS_TOKEN}){ALIAS_END}",
    re.IGNORECASE,
)
REVERSED_ALIAS = re.compile(
    rf"""(?<![\w.-])["'’`\[]?(?P<value>{ALIAS_TOKEN})"""
    r"""["'’`\]]?\s+as\s+(?:the\s+)?credential\s+alias\b""",
    re.IGNORECASE,
)
ENROLLED_ALIAS = re.compile(
    rf"\b(?:use|using|with|via|for|under|scope|draft|limit|needs?)\s+(?P<value>{KNOWN_ALIAS})"
    rf"|\b(?:Codex\s+CLI|Claude\s+Code)(?:\s*,\s*|\s+and\s+)"
    rf"(?P<entry>{KNOWN_ALIAS})(?=\s*,)",
    re.IGNORECASE,
)
ALIAS_NON_VALUE = frozenset(
    "a an and are blank candidate candidates choice either for from is later missing name not "
    "or pending slot still the to unknown unset unspecified was will with yet".split()
)
OTHER_ALIAS_KIND = re.compile(r"\b(?:ticket|host|hostname|shell|command|email|username|runner|display)\s+$", re.IGNORECASE)
ALIAS_LIST = re.compile(
    rf"""{END_MARKS}(?:,\s*|\band\s+)["'’`\[]?{ALIAS_TOKEN}"""
    rf"{END_MARKS}(?:$|[,;.!?]|\band\b)",
    re.IGNORECASE,
)
RUNNER_LIST = re.compile(rf"{END_MARKS}(?:,\s*)?and\s+[A-Z][\w-]*(?:\s+[A-Z][\w-]*)?", re.ASCII)
RUNNER_LIST_BEFORE = re.compile(
    r"\b(?i:use|select|choose|runner\s*:)\s+[A-Z][\w-]*(?:\s+[A-Z][\w-]*)?\s+and\s+$",
    re.ASCII,
)

URL_TOKEN = re.compile(r"""https?://[^\s<>"'’`\[\](),;]+""", re.IGNORECASE)
HTTP_REQUEST = re.compile(
    r"""\b(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS|TRACE|CONNECT)\s+"""
    r"""(?:requests?\s+|checks?\s+)?(?:(?:to|on|against)\s+)?["'’`<\[]?https?://""",
    re.IGNORECASE,
)
MODEL_IDS = r"(?:the\s+)?OpenAI\s+model\s+ID(?:s|\s+list)"
MODELS = re.compile(
    rf"\b(?:(?:list(?:ing)?|enumerate|show|return|retrieve)\s+(?:only\s+|just\s+)?{MODEL_IDS}"
    rf"(?:\s+only\b)?|(?:only\s+(?:need|want)|(?:need|want)\s+only)\s+{MODEL_IDS})\b",
    re.IGNORECASE,
)
OUTPUT_VERB = r"(?:return|show|report|read|keep|extract|expose|see|display|include)"
SCOPE_JOIN = (
    rf"(?:\s+(?:and|then)\s+{OUTPUT_VERB}\s+|"
    rf"\s*[,;.]\s*(?:(?:it\s+should\s+)?{OUTPUT_VERB}\s+|with\s+)?|"
    rf"\s+with\s+)"
)
BUDGET = (
    r"(?:(?:up\s+to|at\s+most|no\s+more\s+than)\s+)?"
    r"(?:(?:a\s+)?single|\d+|[a-z]+)(?:\s+|-)(?:attempts?|tries|requests?|minutes?)\b"
)
ACTION_TAIL = re.compile(
    rf"""[\t "'’`\])>]*(?:$|\n|[.!?;](?=\s|$)|(?:,\s*)?(?:"""
    rf"\b(?:using|under|via)\b|\bwith\s+(?:(?:the\s+)?(?:credential|alias)\b|{KNOWN_ALIAS}"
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
    rf"(?:headers?|body|payload|metadata|billing\s+records?|credentials?|details)\b"
    rf"|(?:[.;\n]|,\s+(?:and|then))\s*(?:please\s+)?(?:{OUTPUT_VERB}|fetch|download|call|list)\b",
    re.IGNORECASE,
)
OTHER_OPERATION = re.compile(
    r"\b(?:export|download|upload|delete|fetch|call|invoke|execute|send|reset)\s+"
    r"[\w-]+\b",
    re.IGNORECASE,
)
PRIOR_OUTPUT = re.compile(
    rf"\b{OUTPUT_VERB}\s+[^.;\n]+\s+and\s+(?:then\s+)?$", re.IGNORECASE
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
    matches = [
        match for pattern in (ALIAS, REVERSED_ALIAS) for match in pattern.finditer(prompt)
        if match["value"].lower() not in ALIAS_NON_VALUE
        and not OTHER_ALIAS_KIND.search(prompt[:match.start()])
    ]
    evidence = [(match["value"], match) for match in matches]
    evidence.extend(
        (match["value"] or match["entry"], match) for match in ENROLLED_ALIAS.finditer(prompt)
    )
    return {value for value, _ in evidence} == {alias} and all(
        _asserted(prompt, match) and not ALIAS_LIST.match(_context(prompt, match)[1])
        for _, match in evidence
    )


def _http_pattern(method: str, url: str, field: str) -> re.Pattern[str]:
    request = (
        rf"\b{method}\s+(?:requests?\s+|checks?\s+)?(?:(?:to|on|against)\s+)?"
        rf"""["'’`<\[]?(?-i:{re.escape(url)})(?=$|[\s>"'’`\])]|[.,;](?=\s|$))"""
        rf"""["'’`>\]]?"""
    )
    scope = (
        rf"(?:(?:only|just)\s+{field}|{field}\s+(?:only|alone)"
        rf"|{field}\s+as\s+the\s+only\s+(?:output|result|response))\b"
        rf"(?:\s+is\s+(?:needed|required))?"
    )
    credential = rf"(?:\s+(?:with|via|using|under)\s+(?:credential\s+alias\s+{ALIAS_TOKEN}|{KNOWN_ALIAS}))?"
    return re.compile(
        rf"(?:{request}{credential}{SCOPE_JOIN}{scope}|"
        rf"\b(?:(?:{OUTPUT_VERB}\s+)?{scope}|read\s+{field}|"
        rf"only\s+give\s+(?:Codex\s+CLI|Claude\s+Code)\s+{field})"
        rf"\s+(?:from|via|using)\s+{request})",
        re.IGNORECASE,
    )


HTTP_ACTIONS = {
    extract.HEALTH: (_http_pattern("GET", "https://api.example.com/health", r"(?:the\s+)?state(?:\s+field)?"),
                     "https://api.example.com/health"),
    extract.UPTIME: (_http_pattern("HEAD", "https://status.example.com/ping",
                                  r"(?:the\s+)?(?:HTTP\s+)?status(?:\s+code)?"),
                     "https://status.example.com/ping"),
}


def _action_supported(prompt: str, action: str) -> bool:
    urls = {match.group().removesuffix(".") for match in URL_TOKEN.finditer(prompt)}
    if action == extract.MODELS:
        if urls or HTTP_REQUEST.search(prompt):
            return False
        pattern = MODELS
    elif action in HTTP_ACTIONS:
        pattern, url = HTTP_ACTIONS[action]
        if urls != {url} or MODELS.search(prompt):
            return False
        if len(list(HTTP_REQUEST.finditer(prompt))) != 1:
            return False
    else:
        return False

    matches = list(pattern.finditer(prompt))
    if len(matches) != 1:
        return False
    match, = matches
    before = prompt[:match.start()]
    after = prompt[match.end():]
    return (
        _asserted(prompt, match)
        and not OTHER_OPERATION.search(before)
        and not PRIOR_OUTPUT.search(before)
        and not OTHER_OPERATION.search(after)
        and not ADDITIONAL_OUTPUT.search(after)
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
