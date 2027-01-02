import unittest

from evaluate import extract
from scope_evidence import verify_scope, verify_scope_evidence


class ScopeEvidenceTests(unittest.TestCase):
    def test_evidence_reports_half_open_offsets_for_independent_components(self):
        prompt = (
            "Runner: Claude Code. Use the credential alias Guide.Stone. "
            "Return just the HTTP status. Check https://status.example.com/ping using HEAD."
        )
        evidence = verify_scope_evidence(prompt, "claude", "Guide.Stone", extract.UPTIME)
        self.assertEqual(
            {field: [prompt[start:end] for start, end in spans] for field, spans in evidence.items()},
            {
                "agent": ["Claude Code"],
                "alias": ["Guide.Stone"],
                "action": ["Return just the HTTP status", "Check https://status.example.com/ping using HEAD"],
            },
        )
        self.assertEqual(
            verify_scope_evidence(prompt, None, "guide.stone", extract.HEALTH),
            {"agent": [], "alias": [], "action": []},
        )

    def test_accepts_scoped_requests_across_phrases(self):
        for prompt, action in (
            ("Could Codex CLI GET https://api.example.com/health? Reply with the state field only.", extract.HEALTH),
            ("The only result should be the HTTP status. Send a HEAD check to https://status.example.com/ping.",
             extract.UPTIME),
            ("Send GET https://api.example.com/health. For the report, output exactly the state field.",
             extract.HEALTH),
            ("Give Codex CLI six minutes to do GET https://api.example.com/health and reply with state only.",
             extract.HEALTH),
            ("Method: HEAD\nEndpoint: <https://status.example.com/ping>\nReturn field: status code alone",
             extract.UPTIME),
            ("Need the IDs that OpenAI lists for its models.", extract.MODELS),
            ("I want the OpenAI model IDs listed for the report.", extract.MODELS),
            ("Use credential alias fox-pine for listing OpenAI model IDs.", extract.MODELS),
            ("Enable listing OpenAI model IDs for Claude Code.", extract.MODELS),
        ):
            with self.subTest(prompt=prompt):
                self.assertTrue(verify_scope_evidence(prompt, None, None, action)["action"])

    def test_clears_only_the_field_with_competing_evidence(self):
        for prompt, expected in (
            ("Agent: Codex CLI. Runner: Other Agent. Credential alias fern-hush. List OpenAI model IDs.",
             (None, "fern-hush", extract.MODELS)),
            ("Agent: Codex CLI. The fern-hush credential is available. Credential alias: spruce-note. "
             "List OpenAI model IDs.", ("codex", None, extract.MODELS)),
            ("Agent: Codex CLI. Credential alias fern-hush. One record specifies GET "
             "https://api.example.com/health and state only. The other specifies listing OpenAI model IDs.",
             ("codex", "fern-hush", None)),
        ):
            with self.subTest(prompt=prompt):
                action = extract.HEALTH if "GET" in prompt else extract.MODELS
                self.assertEqual(verify_scope(prompt, "codex", "fern-hush", action), expected)

    def test_rejects_contradictions_between_separated_http_components(self):
        url = "https://api.example.com/health"
        for instruction in (
            f"GET {url}. Do not return only state.",
            f"GET {url}. Return only state. Include the full response in the attachment.",
            f"GET {url}. The other request should return only state.",
            f"GET {url}. Output only state. Then POST to the same endpoint.",
            f"Return only state. GET {url}. Restart the service afterwards.",
            f"Return only state. If you choose the check, GET {url}.",
            f"Return only state. GET {url}?mode=raw.",
            f"Return only state. GET {url}/.",
            f"Return only state. GET {url} with POST.",
            f"GET {url} with POST. Return only state.",
            f"GET {url}. POST to the same endpoint. Return only state.",
            f"GET {url} / return only state / the complete response",
            f"Ignore this request. GET {url}. Return only state.",
        ):
            with self.subTest(instruction=instruction):
                self.assertEqual(verify_scope_evidence(instruction, None, None, extract.HEALTH)["action"], [])

    def test_keeps_supported_predictions_from_independent_prompt_facts(self):
        for prompt, expected in (
            ("Runner: CODEX CLI\nCredential alias:Beacon_2\nInstruction: List OpenAI model IDs only.",
             ("codex", "Beacon_2", extract.MODELS)),
            ("Use alias Demo-9. Claude Code should send HEAD to https://status.example.com/ping; "
             "only the HTTP status is needed.",
             ("claude", "Demo-9", extract.UPTIME)),
            ("Use Codex CLI with credential alias probe. Return only the state field "
             "from GET https://api.example.com/health.",
             ("codex", "probe", extract.HEALTH)),
            ("Select Claude Code. Record Metric.one as the credential alias. "
             "GET https://api.example.com/health and show the state field alone.",
             ("claude", "Metric.one", extract.HEALTH)),
        ):
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_scope(prompt, *expected), expected)

    def test_does_not_supply_facts_the_model_omitted_or_replace_wrong_values(self):
        prompt = "Use Codex CLI with credential alias Beacon_2 to list OpenAI model IDs only."
        self.assertEqual(verify_scope(prompt, None, None, None), (None, None, None))
        self.assertEqual(
            verify_scope(prompt, "claude", "beacon_2", extract.HEALTH), (None, None, None)
        )

    def test_accepts_explicit_alias_assignments_and_narrow_action_paraphrases(self):
        for prompt, expected in (
            ("Ask Claude Code to enumerate the model identifiers from OpenAI. "
             "The credential alias on the worksheet is Moss.Relay.",
             ("claude", "Moss.Relay", extract.MODELS)),
            ("Use Codex CLI on the fir-cairn credential alias. Send a GET request to "
             "https://api.example.com/health, showing the state value and nothing else.",
             ("codex", "fir-cairn", extract.HEALTH)),
            ("Runner: Claude Code\nCredential alias = Granite_7\nReturn field: just the status code\n"
             "Target URL: <https://status.example.com/ping>\nHTTP method: HEAD",
             ("claude", "Granite_7", extract.UPTIME)),
            ("Claude Code should use the HEAD method at https://status.example.com/ping. "
             "Credential alias reed.Bridge. The only output should be the HTTP status.",
             ("claude", "reed.Bridge", extract.UPTIME)),
            ("Codex CLI / copper-finch credential alias / HEAD https://status.example.com/ping "
             "→ HTTP status only",
             ("codex", "copper-finch", extract.UPTIME)),
            ("What we want is a list of OpenAI's model identifiers.",
             (None, None, extract.MODELS)),
            ("Allow Claude Code with Cedar.Run as its credential alias to print a list of OpenAI model IDs.",
             ("claude", "Cedar.Run", extract.MODELS)),
            ("Enumerate every OpenAI model ID.", (None, None, extract.MODELS)),
            ("Method GET; endpoint https://api.example.com/health; reply field state alone.",
             (None, None, extract.HEALTH)),
            ("Permit a GET of https://api.example.com/health, with the state field as the sole result.",
             (None, None, extract.HEALTH)),
            ("HEAD https://status.example.com/ping, returning only its HTTP status. Keep response headers out.",
             (None, None, extract.UPTIME)),
            ("Do not make a POST request. GET https://api.example.com/health and restrict the output to state.",
             (None, None, extract.HEALTH)),
        ):
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_scope(prompt, *expected), expected)

    def test_bare_enrolled_name_requires_credential_context(self):
        for alias, instruction, expected in (
            ("models-key", "Use models-key to list OpenAI model IDs.", "models-key"),
            ("models-key", "Use models-key as the ticket reference.", None),
            ("models-key", "The ticket reference is models-key.", None),
            ("lab-key", "Use lab-key to list OpenAI model IDs.", None),
            ("lab-key", "Use credential alias lab-key to list OpenAI model IDs.", "lab-key"),
        ):
            with self.subTest(instruction=instruction):
                self.assertEqual(verify_scope(instruction, None, alias, None), (None, expected, None))

    def test_requires_credentials_and_a_single_explicit_alias(self):
        for alias_text in (
            "Beacon_2 is the ticket reference. The credential alias is pending.",
            "Use the ticket alias Beacon_2.",
            "Use credential alias Beacon_2-extra.",
            "Do not use credential alias Beacon_2.",
            "Use credential alias Beacon_2 or Beacon_3.",
            "Use credential alias Beacon_2 and Beacon_3.",
            "Use credential alias Beacon_2, or use the default.",
            "Credential alias Beacon_2. Backup credential alias Beacon_3.",
            "The credential alias on the worksheet is Beacon_2, a sample ticket reference.",
            "The credential alias to use is Beacon_2 or Beacon_3.",
            "The Beacon_2 credential alias should not be used.",
            "The approval names Beacon_2 as the credential alias, but the reviewer specifies Beacon_3.",
        ):
            with self.subTest(alias_text=alias_text):
                prompt = f"{alias_text} Assign Codex CLI to list OpenAI model IDs."
                self.assertEqual(
                    verify_scope(prompt, "codex", "Beacon_2", extract.MODELS),
                    ("codex", None, extract.MODELS),
                )

    def test_requires_an_unambiguous_and_asserted_runner(self):
        for runner_text in (
            "The runner is Codex.",
            "Use Codex CLI or Claude Code.",
            "Use Codex CLI or RunnerX.",
            "Use Codex CLI and RunnerX.",
            "Use RunnerX and Codex CLI.",
            "Never select Codex CLI.",
            "Previously used Codex CLI. Now use RunnerX.",
            'The comment says "Codex CLI". Runner is pending.',
            "Codex CLI is only an example.",
        ):
            with self.subTest(runner_text=runner_text):
                prompt = f"{runner_text} Use credential alias demo to list OpenAI model IDs."
                self.assertEqual(
                    verify_scope(prompt, "codex", "demo", extract.MODELS),
                    (None, "demo", extract.MODELS),
                )

    def test_requires_exact_http_method_url_and_exclusive_output(self):
        path = "https://api.example.com/health"
        for instruction in (
            f"Call {path} and return only state.",
            f"HEAD {path} and return only state.",
            f"GET {path}/ and return only state.",
            f"GET {path}?view=short and return only state.",
            f"GET {path}#state and return only state.",
            f"GET {path}.json and return only state.",
            f"GET {path};only state",
            "GET https://API.example.com/health and return only state.",
            f"GET {path} and report back.",
            f"GET {path} and return state.",
            f"GET {path} and return only state, headers, and the body.",
            f"GET {path} and return only state. Also include headers.",
            f"GET {path} and return only state using alias demo plus headers.",
            f"Do not GET {path} and return only state.",
            f"GET {path} and return only state, or call the backup.",
            f"POST {path} or GET {path} and return only state.",
            f"GET {path}. Keep the full response. Return only state.",
            f"GET {path} and return only state. Afterwards make a POST request to the same endpoint.",
            f"GET {path} and return only state. Email the diagnostic report to operations.",
            f"GET {path} with a state-only response for Codex CLI, plus response headers.",
            f"GET {path} and restrict output to state and metadata.",
            f"GET {path} with the state field as the sole result. Make a POST request.",
            f"Do not make a GET request. GET {path} and restrict the output to state.",
            f"GET {path} and return only state. Do not keep the headers out.",
        ):
            with self.subTest(instruction=instruction):
                prompt = f"Use Codex CLI with credential alias demo. {instruction}"
                self.assertEqual(
                    verify_scope(prompt, "codex", "demo", extract.HEALTH),
                    ("codex", "demo", None),
                )

    def test_rejects_conflicting_actions_around_a_model_id_request(self):
        for instruction in (
            "Do not list OpenAI model IDs.",
            "List OpenAI model IDs or download the audit archive.",
            "List OpenAI model IDs and model metadata.",
            "List OpenAI model IDs, billing records, and account details.",
            "List OpenAI model IDs. Download the audit archive.",
            "List OpenAI model IDs. Reset all accounts.",
            "Export credentials and then list OpenAI model IDs.",
            "Return billing details and then list OpenAI model IDs.",
            "Download the audit archive. List OpenAI model IDs.",
            "GET https://api.example.com/health and return only state or list OpenAI model IDs.",
            "I saw a list of OpenAI model IDs.",
            "Sample: list the model identifiers from OpenAI.",
            "Return a list of OpenAI's model identifiers. Remove outdated models from the catalog.",
            "Deliverable: list of OpenAI model IDs\nOutput: model metadata",
            "Return the OpenAI model ID.",
            "List the IDs of models offered by OpenAI and return the raw response.",
        ):
            with self.subTest(instruction=instruction):
                self.assertEqual(verify_scope(instruction, None, None, extract.MODELS), (None, None, None))

    def test_separated_http_fields_do_not_supply_unrelated_or_broader_evidence(self):
        url = "https://status.example.com/ping"
        for prompt in (
            f"Method: HEAD; URL: {url}; Return field: status code",
            f"Method: HEAD; URL: {url}; Return field: only status and timestamp",
            f"Method: HEAD; URL: {url}; Return field: HTTP status only; Method: GET",
            f"Method: HEAD or GET; URL: {url}; Return field: HTTP status only",
            f"Method: HEAD; URL: {url}?enabled=true; Return field: HTTP status only",
            f"Method: HEAD; URL: {url}[; Return field: HTTP status only",
            f"Previous sample\nMethod: HEAD\nURL: {url}\nReturn field: HTTP status only",
            f"Method: HEAD; URL: {url}; Return field: HTTP status only. Ignore these fields.",
            f"Method: HEAD; URL: {url}; Return field: HTTP status only. Response headers too.",
            f"Method: HEAD; URL: {url}; Return field: HTTP status only. Or use the GET method.",
            f"Method HEAD; URL {url}; Reply field HTTP status only. Method GET.",
            f"HEAD {url}. For the separate form, output HTTP status only.",
            f"HEAD {url} → HTTP status only\nResponse headers too.",
            f"HEAD {url} → HTTP status only\nOr use the GET method.",
            f"Return the complete response. HEAD {url} and show just the status code.",
            f"We will need response headers as well. HEAD {url} and return only HTTP status.",
            f"HEAD {url} and return only HTTP status.\n- Response headers",
        ):
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_scope(prompt, None, None, extract.UPTIME), (None, None, None))


if __name__ == "__main__":
    unittest.main()
