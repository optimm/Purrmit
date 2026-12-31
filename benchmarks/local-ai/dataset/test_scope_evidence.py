import unittest

from evaluate import extract
from scope_evidence import verify_scope


class ScopeEvidenceTests(unittest.TestCase):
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
        ):
            with self.subTest(instruction=instruction):
                self.assertEqual(verify_scope(instruction, None, None, extract.MODELS), (None, None, None))


if __name__ == "__main__":
    unittest.main()
