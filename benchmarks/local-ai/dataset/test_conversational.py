"""Offline checks for the optimizer-only conversational extraction corpus."""

from collections import Counter
from dataclasses import replace
from itertools import zip_longest
import json
from pathlib import Path
import random
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import conversational
from generate import Fact, Request
from training import COUNTS, DEFAULT_SEED, generate as generate_canonical, normalize
import training_engine


class ConversationalTests(unittest.TestCase):
    def test_render_keeps_alternatives_and_never_fills_http_gaps(self):
        request = Request(
            agent=Fact("Codex CLI", "codex"),
            alias=Fact("glacier-scan", "glacier-scan"),
            action=Fact("retrieve only the state field from https://api.example.com/health with a method to be chosen", None),
            attempts=Fact("3 tries or 4 requests; I haven't decided", None),
            minutes=Fact("six minutes", 6),
        )
        for seed in range(15):
            with self.subTest(seed=seed):
                prompt = conversational.render(request, "ambiguous_attempts", random.Random(seed))
                for text in ("3 tries", "4 requests", "Codex CLI", "glacier-scan", "six minutes"):
                    self.assertIn(text, prompt)
                variants = (
                    ("missing_method", request.action.text, ("https://api.example.com/health", "the state field"), "GET"),
                    ("missing_url", "make a GET request and return only the state field; I have yet to name the URL",
                     ("GET", "the state field"), "https://"),
                    ("missing_scope", "send GET to https://api.example.com/health; I haven't chosen what to return",
                     ("GET", "https://api.example.com/health"), "the state field"),
                )
                for category, action, retained, absent in variants:
                    http = replace(request, action=Fact(action, None), attempts=Fact("3 tries", 3))
                    prompt = conversational.render(http, category, random.Random(seed))
                    self.assertTrue(all(text in prompt for text in retained), prompt)
                    self.assertNotIn(absent, prompt)
                    self.assertIn("3 tries", prompt)

    def test_canonical_alignment_coverage_and_optimizer_only_selection(self):
        with TemporaryDirectory() as temp:
            root = Path(temp)
            source, output = root / "canonical", root / "conversational"
            generate_canonical(source, DEFAULT_SEED)
            result = conversational.generate(source, output)
            self.assertEqual(result, conversational.generate(source, root / "repeat"))
            self.assertEqual((output / "manifest.json").read_bytes(),
                             (root / "repeat" / "manifest.json").read_bytes())
            self.assertEqual((source / "train.metadata.jsonl").read_bytes(),
                             (output / "train.metadata.jsonl").read_bytes())
            for task in ("desktop", "policy"):
                self.assertEqual((source / task / "train.jsonl").read_bytes(),
                                 (output / task / "train.jsonl").read_bytes())
            for name in ("train.jsonl", "extraction/train.jsonl"):
                self.assertEqual((output / name).read_bytes(), (root / "repeat" / name).read_bytes())

            seen, changed_ids = set(), set()
            totals, changed = Counter(), Counter()
            with (source / "train.jsonl").open() as original, (output / "train.jsonl").open() as rewritten, (
                source / "train.metadata.jsonl"
            ).open() as metadata:
                for old, new, raw_meta in zip_longest(original, rewritten, metadata):
                    before, after, meta = json.loads(old), json.loads(new), json.loads(raw_meta)
                    self.assertEqual(before["messages"][::2], after["messages"][::2])
                    key = normalize(after["messages"][1]["content"])
                    self.assertNotIn(key, seen)
                    seen.add(key)
                    if meta["task"] == "extraction":
                        group = (meta["category"], meta["family"])
                        totals[group] += 1
                        if before != after:
                            changed[group] += 1
                            changed_ids.add(meta["id"])
                    else:
                        self.assertEqual(before, after)

            self.assertEqual(len(seen), sum(COUNTS.values()))
            self.assertEqual(len(changed_ids), result["rewritten_rows"])
            self.assertEqual({category for category, _ in totals}, set(result["rewritten_categories"]))
            for group, count in totals.items():
                self.assertEqual(changed[group], count // 2)

            config = training_engine.TrialConfig("extraction", Path("unused"), rank=2, learning_rate=1e-4,
                                                 validation_size=33, scenario_balanced=True)
            with patch.multiple(training_engine, TRAINING_FILE=source / "train.jsonl",
                                TRAINING_METADATA=source / "train.metadata.jsonl", CONVERSATIONAL_TRAIN_DIR=output):
                canonical, canonical_validation, _ = training_engine.prepare_training_data(config)
                optimizer, validation, provenance = training_engine.prepare_training_data(
                    replace(config, conversational_extraction=True),
                )
            self.assertEqual(validation, canonical_validation)
            self.assertEqual([row.case.id for row in canonical], [row.case.id for row in optimizer])
            self.assertEqual([row.assistant for row in canonical], [row.assistant for row in optimizer])
            self.assertTrue(changed_ids & {row.case.id for row in validation})
            self.assertTrue(changed_ids & {row.case.id for row in optimizer})
            validation_keys = {normalize(row.case.messages[1]["content"]) for row in validation}
            self.assertFalse(validation_keys & {normalize(row.case.messages[1]["content"]) for row in optimizer})
            self.assertEqual(provenance["training_file"], str(output / "train.jsonl"))
            self.assertEqual(provenance["canonical_validation_source"]["training_file"], str(source / "train.jsonl"))

    def test_optimizer_rejects_label_drift(self):
        from evaluate import Case
        from training_engine import ChatRow, TrialConfig

        rows = [
            ChatRow(Case(str(number), number, "extraction", stratum,
                         [{"content": "system"}, {"content": str(number)}], {}), {"content": "{}"})
            for number, stratum in enumerate(("complete", "partial") * 2, 1)
        ]
        drifted = [replace(rows[0], assistant={"content": '{"agent":"codex"}'}), *rows[1:]]
        config = TrialConfig("extraction", Path("unused"), rank=2, learning_rate=1e-4,
                             validation_size=2, conversational_extraction=True)
        with patch.object(training_engine, "load_training_rows", side_effect=[(rows, {}), (drifted, {})]):
            with self.assertRaisesRegex(ValueError, "labels must match canonical labels"):
                training_engine.prepare_training_data(config)


if __name__ == "__main__":
    unittest.main()
