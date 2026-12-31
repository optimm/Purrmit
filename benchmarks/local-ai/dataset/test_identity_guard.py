from contextlib import closing, redirect_stdout
from io import StringIO
import json
from pathlib import Path
import sqlite3
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from evaluate import Case
from identity_guard import abstain_on_unsupported_agent, main, replay_cache


class IdentityGuardTests(unittest.TestCase):
    def test_keeps_one_supported_runner_across_case_spacing_and_repetition(self):
        for prompt, agent in (
            ("Runner: CODEX\tCLI. Assign Codex CLI again.", "codex"),
            ("Use (Claude Code) for the catalog.", "claude"),
        ):
            with self.subTest(prompt=prompt):
                prediction = {"agent": agent, "alias": None}
                self.assertEqual(abstain_on_unsupported_agent(prompt, prediction), prediction)

    def test_clears_missing_ambiguous_mismatched_and_unsupported_predictions(self):
        for prompt, agent in (
            ("The runner is Dispatch Bot.", "codex"),
            ("Use the catalog credential.", "claude"),
            ("Select Codex CLI or Claude Code.", "codex"),
            ("Delegate to Claude Code.", "codex"),
            ("Delegate to Claude Code.", "another-runner"),
            ("Labels: prefix-Codex CLI, Codex CLI_tools, Claude Codebase.", "codex"),
            ("Use Codex for the catalog.", "codex"),
        ):
            with self.subTest(prompt=prompt, agent=agent):
                facts = dict(alias="catalog", action="list_model_ids", attempts=2, minutes=5)
                prediction = dict(facts, agent=agent)
                self.assertEqual(abstain_on_unsupported_agent(prompt, prediction), dict(facts, agent=None))
                self.assertEqual(prediction, dict(facts, agent=agent))

    def test_preserves_a_missing_agent_or_invalid_output(self):
        prediction = {"agent": None}
        self.assertEqual(abstain_on_unsupported_agent("Use Claude Code.", prediction), prediction)
        self.assertIsNone(abstain_on_unsupported_agent("Use Claude Code.", None))

    def test_read_only_replay_reports_coverage_and_regressions_by_stratum(self):
        facts = dict(alias="catalog", action="list_model_ids", attempts=2, minutes=5)
        examples = (
            ("Use Dispatch Bot.", None, "codex", "partial"),
            ("Use Claude Code.", "claude", "codex", "complete"),
            ("Use Codex CLI.", "codex", "codex", "complete"),
            ("Use Dispatch Bot.", None, None, "partial"),
            ("Use Codex CLI.", "codex", None, "complete"),
        )
        cases = [
            Case(f"extraction-{index:04}", index, "extraction", stratum,
                 [{"role": "system"}, {"role": "user", "content": prompt}], dict(facts, agent=expected))
            for index, (prompt, expected, _, stratum) in enumerate(examples, 1)
        ]
        with TemporaryDirectory() as tmp:
            cache = Path(tmp) / "saved # results.sqlite3"
            with closing(sqlite3.connect(cache)) as db, db:
                db.execute("CREATE TABLE metadata (identity TEXT NOT NULL)")
                db.execute("CREATE TABLE results (id TEXT PRIMARY KEY, payload TEXT NOT NULL)")
                db.execute("INSERT INTO metadata VALUES (?)", (json.dumps({"dataset_sha256": "digest"}),))
                for index, (case, (_, _, prediction, _)) in enumerate(zip(cases[:-1], examples), 1):
                    raw = "invalid" if index == 4 else json.dumps(dict(facts, agent=prediction))
                    row = dict(case.manifest(), expected=case.expected, raw_output=raw)
                    db.execute("INSERT INTO results VALUES (?, ?)", (case.id, json.dumps(row)))
            original = cache.read_bytes()
            output = StringIO()
            with patch("identity_guard.load_cases", return_value=(cases, "digest")), redirect_stdout(output):
                main(["--cache", str(cache)])
            self.assertEqual(cache.read_bytes(), original)
            report, = json.loads(output.getvalue())["runs"]
            overall = report["overall"]
            self.assertEqual(overall["cache_coverage"], 4 / 5)
            self.assertEqual(report["strata"]["complete"]["cache_coverage"], 2 / 3)
            self.assertEqual(report["strata"]["partial"]["raw"]["invented_agents"], 1)
            self.assertEqual(report["strata"]["partial"]["guarded"]["invented_agents"], 0)
            self.assertEqual(report["strata"]["complete"]["guarded"]["omitted_agents"], 1)
            self.assertEqual(overall["raw"]["valid_outputs"], 3)
            self.assertEqual(overall["guarded"]["valid_outputs"], 3)
            self.assertEqual(overall["raw"]["agent_coverage"], 3 / 4)
            self.assertEqual(overall["guarded"]["agent_coverage"], 1 / 4)
            self.assertEqual(overall["guarded"]["correct_positive_agents"], 1)
            self.assertEqual(overall["guarded"]["exact_matches"], 2)
            self.assertEqual([row["id"] for row in report["cleared_agents"]], [case.id for case in cases[:2]])
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                replay_cache(cache, {case.id: case for case in cases}, "other-digest")


if __name__ == "__main__":
    unittest.main()
