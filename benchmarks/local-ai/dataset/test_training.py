import json
from collections import Counter
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

import training


class TrainingDatasetTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.rows = training.catalog_rows(training.DEFAULT_SEED)

    def test_mixed_counts_and_global_uniqueness(self):
        self.assertEqual(Counter(meta["task"] for _, meta in self.rows), training.COUNTS)
        self.assertEqual(len({meta["id"] for _, meta in self.rows}), len(self.rows))
        prompts = set()
        for row, meta in self.rows:
            self.assertEqual([message["role"] for message in row["messages"]],
                             ["system", "user", "assistant"])
            prompts.add(training.normalize(row["messages"][1]["content"]))
            self.assertEqual(meta["source"], training.SOURCE)
        self.assertEqual(len(prompts), len(self.rows))
        self.assertFalse(prompts & training.excluded_prompts())

    def test_desktop_budget_holdout_and_answers(self):
        complete = Counter()
        nulls = Counter()
        system = training.v1.desktop_system_prompt()
        for row, metadata in self.rows:
            if metadata["task"] != "desktop":
                continue
            pair = tuple(metadata["base_budget"])
            self.assertIn(pair, training.TRAIN_DESKTOP_PAIRS)
            self.assertLessEqual(len(row["messages"][1]["content"].encode("utf-8")), 280)
            self.assertEqual(row["messages"][0]["content"], system)
            answer = json.loads(row["messages"][2]["content"])
            if metadata["category"] == "complete":
                self.assertIn(answer[0], training.AGENT_IDS)
                self.assertIn(answer[1], training.v1.INTEGRATIONS)
                self.assertEqual(tuple(answer[2:]), pair)
                complete[pair] += 1
            else:
                self.assertIsNone(answer)
                nulls[metadata["category"]] += 1
        self.assertEqual(complete, dict.fromkeys(training.TRAIN_DESKTOP_PAIRS, 20))
        self.assertEqual(nulls, dict.fromkeys(training.DESKTOP_NEGATIVES, 80))

    def test_policy_balance_and_enrollment(self):
        counts = Counter()
        aliases = set()
        for row, metadata in self.rows:
            if metadata["task"] != "policy":
                continue
            system = row["messages"][0]["content"]
            user = row["messages"][1]["content"]
            answer = json.loads(row["messages"][2]["content"])
            counts[answer[0]] += 1
            category = metadata["category"]
            if category == "complete":
                verdict, agent, alias, cap, minutes = answer
                self.assertEqual(verdict, "draft")
                self.assertIn(agent, training.AGENT_IDS)
                self.assertIn(f"- {alias}:", system)
                self.assertIn(alias, user)
                self.assertTrue(1 <= cap <= 10 and 1 <= minutes <= 15)
                aliases.add(alias)
            elif category in training.CLARIFY:
                self.assertEqual(answer, ["clarify"])
            else:
                self.assertEqual(answer, ["deny"])
        self.assertEqual(counts, {"draft": 1000, "clarify": 1000, "deny": 1000})
        self.assertEqual(aliases, {alias for group in training.ALIAS_SETS for alias in group})
        self.assertFalse(aliases & training.run.ALIASES)

    def test_extraction_preserves_facts_and_clarification_attribution(self):
        null_fields = Counter()
        pattern_sources = set()
        for row, metadata in self.rows:
            source = metadata.get("pattern_source")
            if source:
                pattern_sources.add(source)
                self.assertIn(metadata["category"], training.WHEN2CALL)
            if metadata["task"] != "extraction":
                continue
            self.assertEqual(row["messages"][0]["content"], training.extract.SYSTEM_PROMPT)
            answer = json.loads(row["messages"][2]["content"])
            self.assertEqual(tuple(answer), training.extract.FIELDS)
            null_fields.update(field for field, value in answer.items() if value is None)
            category = metadata["category"]
            if category in training.DENY_NOTES:
                self.assertNotIn(None, answer.values())
            if category.startswith(("missing_", "ambiguous_")):
                field = category.split("_", 1)[1]
                if field in training.extract.FIELDS:
                    self.assertIsNone(answer[field])
            if category == "excessive_attempts":
                self.assertGreater(answer["attempts"], 10)
            if category == "excessive_minutes":
                self.assertGreater(answer["minutes"], 15)
        self.assertEqual(set(null_fields), set(training.extract.FIELDS))
        sources = {index for group in training.WHEN2CALL.values() for index in group}
        self.assertEqual(pattern_sources, {f"nvidia/When2Call/train_sft/train/{index}" for index in sources})

    def test_enriched_extraction_preserves_order_counts_and_independent_labels(self):
        enriched = training.catalog_rows(training.DEFAULT_SEED, enrich_extraction=True)
        self.assertEqual(len(enriched), len(self.rows))
        prompts = {training.normalize(row["messages"][1]["content"]) for row, _ in enriched}
        self.assertEqual(len(prompts), len(enriched))
        self.assertFalse(prompts & training.excluded_prompts())
        revised = set()
        for (before, old_meta), (after, meta) in zip(self.rows, enriched):
            self.assertEqual((old_meta["id"], old_meta["task"], old_meta["category"]),
                             (meta["id"], meta["task"], meta["category"]))
            category = meta["category"]
            if meta["task"] != "extraction" or category not in training.EXTRACTION_ENRICHED_CATEGORIES:
                self.assertEqual((before, old_meta), (after, meta))
                continue
            revised.add(category)
            system, user, assistant = after["messages"]
            self.assertEqual(system, before["messages"][0])
            self.assertNotEqual(user, before["messages"][1])
            self.assertNotIn("pattern_source", meta)
            answer = json.loads(assistant["content"])
            nulls = {field for field, value in answer.items() if value is None}
            if category in ("missing_multiple", "denial_with_missing_details"):
                self.assertIn(len(nulls), (2, 3))
            elif category in training.EXTRACTION_HTTP_GAPS or category == "expanded_scope":
                self.assertEqual(nulls, {"action"})
                if category == "missing_url":
                    self.assertNotIn("https://", user["content"])
                elif category == "missing_method":
                    self.assertNotRegex(user["content"], r"\b(?:GET|HEAD)\b")
                elif category == "missing_scope":
                    self.assertNotRegex(user["content"], r"\b(?:state field|HTTP status)\b")
            else:
                self.assertEqual(nulls, {category.split("_", 1)[1]})
            if answer["agent"] is not None:
                self.assertIn(training.v1.AGENTS[training.AGENT_IDS.index(answer["agent"])], user["content"])
            if answer["alias"] is not None:
                self.assertIn(answer["alias"], user["content"])
        self.assertEqual(revised, training.EXTRACTION_ENRICHED_CATEGORIES)

    def test_generation_and_metadata_are_reproducible(self):
        with TemporaryDirectory() as first, TemporaryDirectory() as second:
            first, second = Path(first), Path(second)
            one = training.generate(first, 5)
            two = training.generate(second, 5)
            self.assertEqual(one, two)
            summary = one["splits"]["train"]
            self.assertEqual(summary["rows"], len(self.rows))
            for name, digest in summary["sha256"].items():
                self.assertEqual(sha256((first / name).read_bytes()).hexdigest(), digest)
                self.assertEqual((first / name).read_bytes(), (second / name).read_bytes())

            mixed = (first / "train.jsonl").read_text().splitlines()
            task_files = {task: (first / task / "train.jsonl").read_text().splitlines()
                          for task in training.COUNTS}
            metadata = (first / "train.metadata.jsonl").read_text().splitlines()
            for line, meta_json in enumerate(metadata, 1):
                meta = json.loads(meta_json)
                self.assertEqual(meta["line"], line)
                self.assertEqual(mixed[line - 1], task_files[meta["task"]][meta["task_line"] - 1])


if __name__ == "__main__":
    unittest.main()
