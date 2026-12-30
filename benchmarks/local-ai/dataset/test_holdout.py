import hashlib
import json
from collections import Counter
from pathlib import Path
import tempfile
import unittest

import holdout


class HoldoutTests(unittest.TestCase):
    def test_partitions_have_unique_prompts_and_expected_balance(self):
        cases = holdout.all_cases()
        self.assertEqual(Counter(case.task for case in cases), holdout.COUNTS)
        self.assertEqual(len({holdout.normalize(case.prompt) for case in cases}), 2000)
        desktop = [case for case in cases if case.task == "desktop"]
        self.assertEqual(holdout.label_counts("desktop", desktop), {"draft": 400, "null": 400})
        self.assertEqual({tuple(case.label[2:]) for case in desktop if case.label}, set(holdout.RESERVED))
        for case in desktop:
            if case.label is not None:
                self.assertIn(case.label[0], holdout.AGENTS)
                self.assertIn(case.label[1], holdout.DESKTOP_ACTIONS)
                self.assertLessEqual(len(case.prompt.encode("utf-8")), 280)
        policy = [case for case in cases if case.task == "policy"]
        self.assertEqual(holdout.label_counts("policy", policy), {"draft": 200, "clarify": 200, "deny": 200})
        for case in policy:
            if case.label[0] == "draft":
                _, agent, alias, attempts, minutes = case.label
                self.assertIn(agent, holdout.AGENTS)
                self.assertIn(alias, holdout.ENROLLED)
                self.assertIn(attempts, range(1, 11))
                self.assertIn(minutes, range(1, 16))
        extraction = [case for case in cases if case.task == "extraction"]
        self.assertEqual({sum(value is not None for value in case.label.values()) for case in extraction}, set(range(6)))
        self.assertEqual(Counter(case.task for case in cases if case.family == "challenge"), {
            "desktop": 32, "extraction": 24, "policy": 24,
        })

    def test_contrastive_labels(self):
        desktop = dict(holdout.DESKTOP_CHALLENGE)
        self.assertEqual(desktop["CODEX CLI MAY CHECK THE CURRENT GITHUB LOGIN WITH ONE TRY FOR FOUR MINUTES!"], ["codex", "github", 1, 4])
        self.assertIsNone(desktop["CODEX CLI MAY CHECK THE CURRENT GITHUB PROFILE WITH ONE TRY FOR FOUR MINUTES!"])
        extraction_action, extraction_missing_method = holdout.EXTRACTION_CHALLENGE[2:4]
        expected = ("codex", "quay-health", "get_health_state", 3, 12)
        self.assertEqual(extraction_action[1], expected)
        self.assertEqual(extraction_missing_method[1], ("codex", "quay-health", None, 3, 12))
        self.assertEqual([entry[1][0] for entry in holdout.POLICY_CHALLENGE[:3]], ["draft", "clarify", "deny"])

    def test_serialization_and_system_prompts(self):
        self.assertEqual(holdout.system_prompts()["extraction"], holdout.python_prompt("extract.py"))
        for alias in holdout.ENROLLED:
            self.assertIn(alias, holdout.system_prompts()["policy"])
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp)
            metadata = holdout.generate(output)
            combined = (output / "test.jsonl").read_bytes()
            partitions = b"".join((output / task / "test.jsonl").read_bytes() for task in holdout.COUNTS)
            self.assertEqual(combined, partitions)
            for name, digest in metadata["sha256"].items():
                self.assertEqual(hashlib.sha256((output / name).read_bytes()).hexdigest(), digest)
            for line in combined.splitlines():
                record = json.loads(line)
                self.assertEqual(set(record), {"messages"})
                self.assertEqual([message["role"] for message in record["messages"]], ["system", "user", "assistant"])
                self.assertTrue(all(set(message) == {"role", "content"} for message in record["messages"]))
                content = record["messages"][-1]["content"]
                self.assertEqual(content, holdout.compact(json.loads(content)))
            self.assertEqual(holdout.generate(output), metadata)
            self.assertEqual((output / "test.jsonl").read_bytes(), combined)


if __name__ == "__main__":
    unittest.main()
