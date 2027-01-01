"""Offline checks of the classifier split, calibration and replay contract."""

import hashlib
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from minilm_ambiguity import (
    Example, choose_threshold, confusion, prediction_rows, read_cases, split_examples,
)


class MiniLMAmbiguityTests(unittest.TestCase):
    def test_split_is_deterministic_and_keeps_matched_contrasts_whole(self):
        examples = []
        for number in range(15):
            for group, incomplete in (("valid_conversational", False), ("ambiguity_missing", True)):
                identifier = f"{group}-{number}"
                examples.append(Example(identifier, identifier, incomplete, group, None))
            pair = f"contrast-{number}"
            for incomplete in (False, True):
                identifier = f"{pair}-{incomplete}"
                examples.append(Example(identifier, identifier, incomplete, "matched_contrasts", pair))

        train, validation = split_examples(examples, sample_size=40, seed=5)
        self.assertEqual((32, 8), (len(train), len(validation)))
        self.assertEqual((train, validation), split_examples(examples, sample_size=40, seed=5))
        self.assertFalse({row.id for row in train} & {row.id for row in validation})
        self.assertFalse({row.pair for row in train if row.pair} & {row.pair for row in validation if row.pair})
        for split in (train, validation):
            for pair in {row.pair for row in split if row.pair}:
                self.assertEqual({False, True}, {row.incomplete for row in split if row.pair == pair})

    def test_split_rejects_one_sided_contrasts(self):
        row = Example("a", "prompt", False, "matched_contrasts", "pair")
        with self.assertRaisesRegex(ValueError, "invalid matched contrast"):
            split_examples([row], sample_size=10, seed=5)

    def test_threshold_favors_incomplete_recall_when_balanced_accuracy_ties(self):
        labels = [False, True, False, True]
        probabilities = [0.1, 0.4, 0.6, 0.9]
        threshold = choose_threshold(labels, probabilities)
        self.assertEqual(0.4, threshold)
        self.assertEqual(dict(tp=2, fp=1, tn=1, fn=0), confusion(labels, probabilities, threshold))

    def test_replay_contract_hashes_exact_prompt_without_reading_gold(self):
        with TemporaryDirectory() as directory:
            path = Path(directory) / "cases.jsonl"
            path.write_text('{"id": "one", "prompt": "  Å?  ", "expected": "unused"}\n', encoding="utf-8")
            cases = read_cases(path)
        prompts = [("one", "  Å?  ")]
        self.assertEqual(prompts, cases)
        self.assertEqual([{
            "id": "one",
            "prompt_sha256": hashlib.sha256("  Å?  ".encode("utf-8")).hexdigest(),
            "predicted_incomplete": True,
            "probability": 0.4,
        }], prediction_rows(cases, [0.4], 0.4))


if __name__ == "__main__":
    unittest.main()
