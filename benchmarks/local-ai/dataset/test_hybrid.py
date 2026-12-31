from contextlib import redirect_stdout
from io import StringIO
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from evaluate import Case, extract
from hybrid import assess, main, replay_cache


PROMPT = "Allow Codex CLI to list only the OpenAI model IDs using credential alias models-key. At most two attempts for five minutes."
FACTS = dict(agent="codex", alias="models-key", action=extract.MODELS, attempts=2, minutes=5)


class HybridTests(unittest.TestCase):
    def test_ambiguous_or_wrong_candidate_clears_only_unverified_fields(self):
        prompt = PROMPT.replace("Codex CLI", "Codex CLI or Claude Code")
        prediction = dict(FACTS, minutes=6)
        result = assess(prompt, json.dumps(prediction))
        self.assertEqual(result["status"], "needs_clarification")
        self.assertEqual(result["verified_facts"], dict(FACTS, agent=None, minutes=None))
        self.assertEqual(set(result["questions"]), {"agent", "minutes"})

    def test_does_not_promote_a_fact_missing_from_model(self):
        result = assess(PROMPT, json.dumps(dict(FACTS, alias=None)))
        self.assertEqual(result["status"], "needs_clarification")
        self.assertIsNone(result["verified_facts"]["alias"])
        self.assertEqual(set(result["questions"]), {"alias"})

    def test_clarification_checks_the_full_revised_request(self):
        prompt = PROMPT.replace("five minutes", "five or six minutes")
        first = assess(prompt, json.dumps(FACTS))
        self.assertEqual(set(first["questions"]), {"minutes"})
        with_choice = dict(FACTS, minutes=6)
        second = assess(prompt.replace("five or six minutes", "six minutes"), json.dumps(with_choice))
        self.assertEqual(second["status"], "human_review")
        self.assertEqual(second["verified_facts"], with_choice)

    def test_malformed_or_wrong_schema_never_reaches_evidence_layer(self):
        serialized = json.dumps(FACTS)
        for raw in (
            None, "[]", "```json\n{}\n```", serialized.replace('"codex"', '"claude", "agent": "codex"'),
            json.dumps(dict(FACTS, attempts=True)), json.dumps(dict(FACTS, minutes=5.0)),
            json.dumps(dict(FACTS, extra=None)), serialized.replace('"minutes": 5', '"minutes": NaN'),
        ):
            with self.subTest(raw=raw), patch("hybrid.verify_scope") as scope, patch("hybrid.verify_budgets") as budgets:
                result = assess(PROMPT, raw)
                self.assertEqual(result["status"], "retry_extraction")
                self.assertEqual(result["verified_facts"], dict.fromkeys(FACTS))
                self.assertFalse(result["questions"])
                scope.assert_not_called()
                budgets.assert_not_called()

    def test_verified_budget_outside_review_limits_is_kept_and_questioned(self):
        prompt = PROMPT.replace("two attempts", "eleven attempts").replace("five minutes", "sixteen minutes")
        facts = dict(FACTS, attempts=11, minutes=16)
        result = assess(prompt, json.dumps(facts))
        self.assertEqual(result["status"], "needs_clarification")
        self.assertEqual(result["verified_facts"], facts)
        self.assertEqual(result["limit_violations"], {
            "attempts": {"minimum": 1, "maximum": 10}, "minutes": {"minimum": 1, "maximum": 15},
        })
        self.assertEqual(set(result["questions"]), {"attempts", "minutes"})

    def test_explicit_limits_allow_human_review_and_only_human_review(self):
        for attempts, minutes in ((1, 1), (10, 15)):
            with self.subTest(attempts=attempts, minutes=minutes):
                facts = dict(FACTS, attempts=attempts, minutes=minutes)
                prompt = PROMPT.replace("two", str(attempts)).replace("five", str(minutes))
                self.assertEqual(assess(prompt, json.dumps(facts)), {
                    "status": "human_review", "verified_facts": facts, "questions": {}, "limit_violations": {},
                })

    def test_cli_uses_stdin_and_explicit_local_source(self):
        with TemporaryDirectory() as tmp:
            path = Path(tmp) / "completion.json"
            path.write_text(json.dumps(FACTS), encoding="utf-8")
            offline = StringIO()
            with patch("sys.stdin", StringIO(PROMPT)), patch("hybrid.complete") as completion, redirect_stdout(offline):
                main(["check", "--raw-output", str(path)])
            self.assertEqual(json.loads(offline.getvalue())["status"], "human_review")
            completion.assert_not_called()

        for reason, status in (("stop", "human_review"), ("length", "retry_extraction")):
            with self.subTest(reason=reason):
                result = StringIO()
                with patch("sys.stdin", StringIO(PROMPT)), redirect_stdout(result), patch(
                    "evaluate.http.client.HTTPConnection",
                ) as connect:
                    connection = connect.return_value
                    response = connection.getresponse.return_value.__enter__.return_value
                    response.status = 200
                    response.read.return_value = json.dumps({"choices": [{
                        "message": {"content": json.dumps(FACTS)}, "finish_reason": reason,
                    }]}).encode()
                    main(["check", "--port", "8000"])
                self.assertEqual(json.loads(result.getvalue())["status"], status)
                connect.assert_called_once_with("127.0.0.1", 8000, timeout=60)
                self.assertEqual(connection.request.call_args.args, ("POST", "/v1/chat/completions"))
                payload = json.loads(connection.request.call_args.kwargs["body"])
                self.assertEqual(payload["messages"], [
                    {"role": "system", "content": extract.SYSTEM_PROMPT}, {"role": "user", "content": PROMPT},
                ])

    def test_replay_exposes_false_readiness_regressions_and_clarification(self):
        no_runner = PROMPT.replace("Codex CLI", "the selected runner")
        examples = (
            (PROMPT, FACTS, FACTS),
            (no_runner, dict(FACTS, agent=None), FACTS),
            (PROMPT.replace("credential alias models-key", "a configured credential"), FACTS, FACTS),
            (PROMPT, FACTS, None),
            (PROMPT, FACTS, dict(FACTS, attempts=1)),
        )
        cases = {}
        cached = []
        for number, (prompt, expected, parsed) in enumerate(examples, 1):
            case_id = f"extraction-{number:04}"
            stratum = "partial" if None in expected.values() else "complete"
            case = Case(case_id, number, "extraction", stratum, [{}, {"content": prompt}], expected)
            cases[case_id] = case
            cached.append((case, json.dumps(parsed)))
        with patch("hybrid.load_cached_extractions", return_value=({"phase": "base"}, cached)):
            overall = replay_cache(Path("saved.sqlite3"), cases, "digest")["overall"]
        self.assertEqual(overall["raw"]["false_ready"], 2)
        self.assertEqual(overall["guarded"]["false_ready"], 0)
        self.assertEqual(overall["guarded"]["valid_outputs"], 4)
        self.assertEqual(overall["raw"]["per_field"]["agent"]["filled_null"], 1)
        self.assertEqual(overall["guarded"]["per_field"]["attempts"]["omitted"], 2)
        self.assertEqual(overall["regressions"]["exact_match_ids"], ["extraction-0003"])
        self.assertEqual(overall["regressions"]["correct_review_ready_ids"], ["extraction-0003"])
        self.assertEqual(overall["regressions"]["correct_values_cleared_by_field"]["alias"], 1)
        self.assertEqual(overall["clarification"]["retry_extraction_rows"], 1)
        self.assertEqual(overall["clarification"]["raw_rows"], 0)
        self.assertEqual(overall["clarification"]["rows"], 3)
        self.assertEqual(overall["clarification"]["questions_by_field"]["agent"], 1)


if __name__ == "__main__":
    unittest.main()
