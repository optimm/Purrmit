from contextlib import redirect_stdout
from io import BytesIO, StringIO, TextIOWrapper
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from evaluate import Case, extract
from hybrid import assess, assess_advisory, main, replay_cache


PROMPT = "Allow Codex CLI to list only the OpenAI model IDs using credential alias models-key. At most two attempts for five minutes."
FACTS = dict(agent="codex", alias="models-key", action=extract.MODELS, attempts=2, minutes=5)
ENROLLMENT = [{field: FACTS[field] for field in ("agent", "alias", "action")}]


class HybridTests(unittest.TestCase):
    def test_opt_in_evidence_uses_original_character_offsets(self):
        prompt = "🔒 İntake\n" + PROMPT
        raw = json.dumps(FACTS)
        default = assess(prompt, raw)
        self.assertNotIn("evidence_spans", default)
        result = assess(prompt, raw, include_evidence=True)
        spans = result.pop("evidence_spans")
        self.assertEqual(result, default)
        self.assertEqual({field: [prompt[start:end] for start, end in offsets] for field, offsets in spans.items()}, {
            "agent": ["Codex CLI"], "alias": ["models-key"], "action": ["list only the OpenAI model IDs"],
            "attempts": ["two attempts"], "minutes": ["five minutes"],
        })
        for offsets in spans.values():
            self.assertTrue(all(0 <= start < end <= len(prompt) for start, end in offsets))

    def test_conflicts_mismatches_and_absent_candidates_have_no_evidence(self):
        prompt = PROMPT.replace("two attempts", "two or four attempts")
        result = assess(prompt, json.dumps(dict(FACTS, alias=None, minutes=6)), include_evidence=True)
        self.assertEqual(set(result["questions"]), {"alias", "attempts", "minutes"})
        self.assertEqual({field for field, spans in result["evidence_spans"].items() if spans}, {"agent", "action"})
        malformed = assess(prompt, "{}", include_evidence=True)
        self.assertEqual(malformed["status"], "retry_extraction")
        self.assertEqual(malformed["evidence_spans"], {field: [] for field in FACTS})

    def test_advisory_preserves_bounded_paraphrase_candidates_for_confirmation(self):
        prompt = PROMPT.replace("list only the OpenAI model IDs", "compile OpenAI's model catalog identifiers")
        raw = json.dumps(FACTS)
        self.assertIsNone(assess(prompt, raw)["verified_facts"]["action"])

        result = assess_advisory(prompt, raw, enrollment=ENROLLMENT)
        self.assertEqual(result["status"], "needs_confirmation")
        self.assertIsNone(result["selected_facts"])
        self.assertEqual(result["fields"]["action"]["status"], "needs_confirmation")
        self.assertEqual(result["fields"]["action"]["value"], extract.MODELS)
        self.assertTrue(result["fields"]["action"]["question"])
        for field in FACTS.keys() - {"action"}:
            self.assertEqual(result["fields"][field]["status"], "evidence_supported")
            self.assertEqual(result["fields"][field]["value"], FACTS[field])
        self.assertEqual(assess_advisory(PROMPT, raw, enrollment=ENROLLMENT)["status"], "needs_confirmation")

    def test_advisory_distinguishes_missing_invalid_and_out_of_policy_fields(self):
        raw = json.dumps(dict(agent="other-agent", action=extract.MODELS, attempts=True, minutes=16))
        fields = assess_advisory(PROMPT, raw, enrollment=ENROLLMENT)["fields"]
        self.assertEqual(fields["alias"]["status"], "missing")
        self.assertEqual(fields["action"]["status"], "evidence_supported")
        for field in ("agent", "attempts", "minutes"):
            self.assertEqual(fields[field]["status"], "invalid_or_out_of_policy")
            self.assertIsNone(fields[field]["value"])

    def test_advisory_withholds_uncorroborated_identity_and_unsafe_text(self):
        prompt = PROMPT.replace("Codex CLI", "the selected runner").replace("models-key", "configured later")
        fields = assess_advisory(prompt, json.dumps(FACTS), enrollment=ENROLLMENT)["fields"]
        for field in ("agent", "alias"):
            self.assertEqual(fields[field]["status"], "needs_confirmation")
            self.assertIsNone(fields[field]["value"])
        fields = assess_advisory(PROMPT, json.dumps(FACTS))["fields"]
        self.assertEqual(fields["alias"]["reason"], "enrollment_required")
        self.assertIsNone(fields["alias"]["value"])
        unsafe = "<img src=x onerror=alert(1)>"
        raw = json.dumps(dict(FACTS, agent=unsafe, alias=unsafe, action=unsafe))
        result = assess_advisory(PROMPT, raw, enrollment=ENROLLMENT)
        self.assertNotIn(unsafe, json.dumps(result))
        self.assertTrue(all(result["fields"][field]["value"] is None for field in ("agent", "alias", "action")))

    def test_advisory_rejects_unusable_model_object(self):
        for raw in (None, "[]", '{"agent":null,"agent":"claude"}', '{"selected_facts":{}}'):
            with self.subTest(raw=raw):
                result = assess_advisory(PROMPT, raw, enrollment=ENROLLMENT)
                self.assertEqual(result["status"], "retry_extraction")
                self.assertIsNone(result["selected_facts"])

    def test_advisory_requires_complete_explicit_and_enrolled_corrections(self):
        raw = json.dumps(dict(FACTS, agent=None, minutes=7))
        confirmed = dict(FACTS, attempts=1, minutes=15)
        result = assess_advisory(PROMPT, raw, enrollment=ENROLLMENT, choices=confirmed, include_evidence=True)
        self.assertEqual(result["status"], "human_review")
        self.assertEqual(result["selected_facts"], confirmed)
        for field in ("agent", "minutes"):
            self.assertEqual(result["evidence_spans"][field], [])
        for enrollment, choices, issues in (
            (None, confirmed, ["enrollment_required"]),
            (ENROLLMENT, {"minutes": 2}, ["agent", "alias", "action", "attempts"]),
            (ENROLLMENT, dict(confirmed, agent="claude"), ["scope_not_enrolled"]),
            (ENROLLMENT, dict(confirmed, alias="other-key"), ["scope_not_enrolled"]),
            (ENROLLMENT, dict(confirmed, action=extract.HEALTH), ["scope_not_enrolled"]),
            (ENROLLMENT, dict(confirmed, attempts=0, minutes=16), ["attempts", "minutes"]),
            (ENROLLMENT, dict(confirmed, attempts=True, minutes=5.0), ["attempts", "minutes"]),
        ):
            with self.subTest(choices=choices):
                result = assess_advisory(PROMPT, raw, enrollment=enrollment, choices=choices)
                self.assertEqual(result["status"], "needs_confirmation")
                self.assertIsNone(result["selected_facts"])
                self.assertEqual(result["choice_issues"], issues)

    def test_advisory_enforcement_uses_the_joint_scope(self):
        enrollment = [*ENROLLMENT, dict(agent="claude", alias="health-key", action=extract.HEALTH)]
        mixed = dict(FACTS, agent="claude", alias="health-key")
        result = assess_advisory(PROMPT, json.dumps(mixed), enrollment=enrollment, choices=mixed)
        self.assertEqual(result["choice_issues"], ["scope_not_enrolled"])
        for field in ("agent", "alias", "action"):
            self.assertEqual(result["fields"][field]["status"], "invalid_or_out_of_policy")
        self.assertEqual(result["fields"]["minutes"]["status"], "evidence_supported")

    def test_advisory_cli_reads_explicit_choices_separately_from_raw_prediction(self):
        with TemporaryDirectory() as tmp:
            candidate, enrollment, choices = (Path(tmp) / filename for filename in (
                "candidate.json", "enrollment.json", "choices.json",
            ))
            candidate.write_text(json.dumps(dict(FACTS, attempts=None)), encoding="utf-8")
            enrollment.write_text(json.dumps(ENROLLMENT), encoding="utf-8")
            choices.write_text(json.dumps(FACTS), encoding="utf-8")
            stdout = StringIO()
            with patch("sys.stdin", StringIO(PROMPT)), patch("hybrid.complete") as completion, redirect_stdout(stdout):
                main(["check", "--advisory", "--raw-output", str(candidate), "--enrollment", str(enrollment),
                      "--choices", str(choices)])
        result = json.loads(stdout.getvalue())
        self.assertEqual(result["status"], "human_review")
        self.assertEqual(result["fields"]["attempts"]["status"], "missing")
        self.assertEqual(result["selected_facts"], FACTS)
        completion.assert_not_called()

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
            with self.subTest(raw=raw), patch("hybrid.verify_scope_evidence") as scope, patch(
                "hybrid.verify_budget_evidence",
            ) as budgets:
                result = assess(PROMPT, raw)
                self.assertEqual(result["status"], "retry_extraction")
                self.assertEqual(result["verified_facts"], dict.fromkeys(FACTS))
                self.assertFalse(result["questions"])
                scope.assert_not_called()
                budgets.assert_not_called()

    def test_verified_budget_outside_review_limits_is_kept_and_questioned(self):
        prompt = PROMPT.replace("two attempts", "eleven attempts").replace("five minutes", "sixteen minutes")
        facts = dict(FACTS, attempts=11, minutes=16)
        result = assess(prompt, json.dumps(facts), include_evidence=True)
        self.assertEqual(result["status"], "needs_clarification")
        self.assertEqual(result["verified_facts"], facts)
        self.assertEqual(result["limit_violations"], {
            "attempts": {"minimum": 1, "maximum": 10}, "minutes": {"minimum": 1, "maximum": 15},
        })
        self.assertEqual(set(result["questions"]), {"attempts", "minutes"})
        for field, expected in (("attempts", "eleven attempts"), ("minutes", "sixteen minutes")):
            start, end = result["evidence_spans"][field][0]
            self.assertEqual(prompt[start:end], expected)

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
            prompt = "🔒 İntake\r\n" + PROMPT
            with TextIOWrapper(BytesIO(prompt.encode("utf-8")), encoding="utf-8") as stdin:
                with patch("sys.stdin", stdin), patch("hybrid.complete") as completion, redirect_stdout(offline):
                    main(["check", "--raw-output", str(path), "--evidence"])
            result = json.loads(offline.getvalue())
            self.assertEqual(result["status"], "human_review")
            self.assertEqual(set(result["evidence_spans"]), set(FACTS))
            self.assertTrue(all(isinstance(span, list) for spans in result["evidence_spans"].values() for span in spans))
            start, end = result["evidence_spans"]["agent"][0]
            self.assertEqual(prompt[start:end], "Codex CLI")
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
