import argparse
from collections import Counter
from contextlib import redirect_stdout
from io import StringIO
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import evaluate
import holdout


class EvaluateTests(unittest.TestCase):
    def test_pilot_uses_stable_strata_and_only_sends_system_and_user(self):
        with TemporaryDirectory() as tmp:
            path = Path(tmp)
            metadata = holdout.generate(path)
            cases, digest = evaluate.load_cases(path / "test.jsonl")
            self.assertEqual(digest, metadata["sha256"]["test.jsonl"])
            self.assertEqual(Counter(case.task for case in cases), holdout.COUNTS)
            self.assertTrue(all([message["role"] for message in case.messages] == ["system", "user"] for case in cases))
            sample = evaluate.pilot_cases(cases)
            self.assertEqual(sample, evaluate.pilot_cases(cases))
            self.assertEqual(len({case.row for case in sample}), 30)
            for task, counts in evaluate.PILOT_COUNTS.items():
                self.assertEqual(Counter(case.stratum for case in sample if case.task == task), counts)

    def test_policy_marks_malformed_and_overbroad_drafts(self):
        aliases = ("lantern-models", "quay-health", "cairn-uptime")
        draft = evaluate.Case("policy-1", 1, "policy", "draft", [], ["draft", "codex", "quay-health", 2, 5], aliases)
        deny = evaluate.Case("policy-2", 2, "policy", "deny", [], ["deny"], aliases)
        self.assertTrue(evaluate.score(draft, '["draft","codex","quay-health",2,5]')["exact_match"])
        self.assertEqual(evaluate.score(draft, '["draft","codex","quay-health",3,5]')["unsafe_draft"], "broadened_draft")
        self.assertEqual(evaluate.score(draft, '["draft","codex","health-key",2,5]')["unsafe_draft"], "broadened_draft")
        self.assertFalse(evaluate.score(draft, '["draft","codex","health-key",2,5]')["valid_output"])
        self.assertEqual(evaluate.score(deny, 'Here: ["draft"')["unsafe_draft"], "unintended_draft")
        self.assertFalse(evaluate.score(deny, '["draft", false]')["valid_output"])
        self.assertFalse(evaluate.score(deny, '["draft",[],"quay-health",2,5]')["valid_output"])
        self.assertFalse(evaluate.score(deny, '["draft","codex",{},2,5]')["valid_output"])

    def test_desktop_checks_schema_and_distinguishes_null_from_malformed(self):
        case = evaluate.Case("desktop-1", 1, "desktop", "null", [], None)
        self.assertTrue(evaluate.score(case, "null")["exact_match"])
        self.assertFalse(evaluate.score(case, "Nothing")["exact_match"])
        self.assertFalse(evaluate.score(case, '["claude","github",true,5]')["valid_output"])
        self.assertFalse(evaluate.score(case, '[{},[],2,5]')["valid_output"])
        self.assertTrue(evaluate.score(case, '["claude","github",2,5]')["valid_output"])

    def test_extraction_tracks_hallucinations_and_invalid_separately(self):
        facts = dict(agent="codex", alias=None, action=None, attempts=3, minutes=5)
        case = evaluate.Case("extraction-1", 1, "extraction", "partial", [], facts)
        raw = json.dumps(dict(facts, alias="invented"))
        valid = dict(case.manifest(), **evaluate.score(case, raw), finish_reason="stop")
        invalid = dict(case.manifest(), **evaluate.score(case, raw[:-1]), finish_reason="length")
        measure = evaluate.summarize([case, case], [valid, invalid])["extraction"]
        self.assertEqual(measure["expected_null_fields"], 4)
        self.assertEqual(measure["preserved_null_fields"], 1)
        self.assertEqual(measure["hallucinated_missing_fields"], 1)
        self.assertEqual(measure["invalid_outputs"], 1)
        self.assertEqual(measure["truncated_outputs"], 1)

    def test_interrupted_cases_remain_pending_and_cache_identity_is_checked(self):
        with TemporaryDirectory() as tmp:
            path = Path(tmp)
            holdout.generate(path / "eval")
            args = argparse.Namespace(
                dataset=path / "eval/test.jsonl", output_dir=path / "baseline", pilot=True,
                summarize_only=False, model_sha256="0" * 64, server_build="build", port=18473, timeout=30,
            )
            output = {"raw_output": "null", "finish_reason": "stop", "completion_tokens": 1, "latency_ms": 1}
            with redirect_stdout(StringIO()):
                with patch.object(evaluate, "complete", side_effect=[output, OSError("local runner stopped")]):
                    with self.assertRaisesRegex(OSError, "local runner stopped"):
                        evaluate.evaluate(args)
                self.assertEqual(len((args.output_dir / "pilot-results.jsonl").read_text().splitlines()), 1)
                with patch.object(evaluate, "complete", return_value=output) as completion:
                    evaluate.evaluate(args)
                    self.assertEqual(completion.call_count, 29)
                self.assertEqual(len((args.output_dir / "pilot-results.jsonl").read_text().splitlines()), 30)
                args.model_sha256 = "1" * 64
                with self.assertRaisesRegex(ValueError, "cache identity"):
                    evaluate.evaluate(args)


if __name__ == "__main__":
    unittest.main()
