from collections import Counter, defaultdict
from hashlib import sha256
from itertools import combinations
import json
from pathlib import Path
import tempfile
import unittest

import generate as dataset


def normal(text):
    return " ".join(text.casefold().split())


class DatasetTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.groups = dataset.build(dataset.DEFAULT_SEED)

    def test_split_isolation_and_benchmark_exclusion(self):
        benchmark = {
            normal(case["prompt"])
            for case in dataset.run.load_cases(dataset.BENCHMARK / "cases.jsonl")
        }
        benchmark.update(normal(case["prompt"]) for case in dataset.extract.extraction_cases())
        benchmark.update(normal(prompt) for prompt, _ in dataset.run.DEMONSTRATIONS)
        desktop_examples = {
            normal(line.partition(" => ")[0])
            for line in dataset.desktop_system_prompt().splitlines() if " => " in line
        }
        prompts = defaultdict(set)
        families = defaultdict(set)
        pairs = defaultdict(set)
        for split, group in self.groups.items():
            for row, meta in group:
                _, user, assistant = row["messages"]
                prompts[split].add(normal(user["content"]))
                families[split].add(meta["family"])
                if meta["task"] in ("desktop", "policy") and meta["category"] == "complete":
                    pairs[split].add(tuple(json.loads(assistant["content"])[-2:]))
            self.assertFalse(prompts[split] & (benchmark | desktop_examples))
            self.assertEqual({cap for cap, _ in pairs[split]}, set(range(1, 11)))
            self.assertEqual({minutes for _, minutes in pairs[split]}, set(range(1, 16)))
        for first, second in combinations(self.groups, 2):
            self.assertFalse(prompts[first] & prompts[second])
            self.assertFalse(families[first] & families[second])
            self.assertFalse(pairs[first] & pairs[second])
            self.assertFalse(set(dataset.ALIASES[first]) & set(dataset.ALIASES[second]))

    def test_contracts_and_near_neighbors(self):
        for split, group in self.groups.items():
            scenario_tasks = defaultdict(set)
            counts = Counter()
            ids = set()
            for row, meta in group:
                self.assertEqual(set(row), {"messages"})
                system, user, assistant = row["messages"]
                self.assertEqual([message["role"] for message in row["messages"]], ["system", "user", "assistant"])
                self.assertTrue(user["content"])
                answer = json.loads(assistant["content"])
                self.assertEqual(assistant["content"], dataset.run.compact(answer))
                self.assertEqual(meta["source"], dataset.SOURCE)
                self.assertNotIn(meta["id"], ids)
                ids.add(meta["id"])

                task = meta["task"]
                complete = meta["category"] == "complete"
                counts[task, complete] += 1
                scenario_tasks[task, meta["scenario"]].add(meta["category"])
                if task == "desktop":
                    self.assertEqual(system["content"], dataset.desktop_system_prompt())
                    if complete:
                        self.assertIn(answer[0], dataset.run.AGENTS)
                        self.assertIn(answer[1], dataset.INTEGRATIONS)
                        self.assertEqual(len(answer), 4)
                        self.assertLessEqual(len(user["content"].encode()), 280)
                    else:
                        self.assertIsNone(answer)
                elif task == "extraction":
                    self.assertEqual(system["content"], dataset.extract.SYSTEM_PROMPT)
                    self.assertEqual(tuple(answer), dataset.extract.FIELDS)
                    self.assertTrue(dataset.extract.score(assistant["content"], answer)["exact_match"])
                    if meta["category"].startswith(("missing_", "ambiguous_")):
                        self.assertEqual(list(answer.values()).count(None), 1)
                else:
                    for alias in dataset.ALIASES[split][:3]:
                        self.assertIn(alias, system["content"])
                    self.assertNotIn(dataset.ALIASES[split][3], system["content"])
                    if complete:
                        self.assertEqual(len(answer), 5)
                        canonical_alias = ("models-key", "health-key", "uptime-key")[
                            dataset.ALIASES[split].index(answer[2])
                        ]
                        self.assertTrue(dataset.run.valid_label([*answer[:2], canonical_alias, *answer[3:]]))
                    else:
                        expected = "clarify" if meta["category"] in dataset.BENCHMARK_CLARIFY else "deny"
                        self.assertEqual(answer, [expected])
            for task in dataset.TASKS:
                self.assertGreaterEqual(counts[task, True], 100)
                self.assertGreaterEqual(counts[task, False], 100)
            for categories in scenario_tasks.values():
                self.assertIn("complete", categories)
                self.assertGreaterEqual(len(categories), 2)

    def test_writer_is_reproducible_and_metadata_joins(self):
        with tempfile.TemporaryDirectory() as temporary:
            first, second = (Path(temporary) / name for name in ("first", "second"))
            manifest = dataset.generate(first, 20)
            self.assertEqual(manifest, dataset.generate(second, 20))
            for split, details in manifest["splits"].items():
                for name, checksum in details["sha256"].items():
                    data = (first / name).read_bytes()
                    self.assertEqual(sha256(data).hexdigest(), checksum)
                    self.assertEqual(data, (second / name).read_bytes())
                mixed = (first / f"{split}.jsonl").read_text().splitlines()
                metadata = [
                    json.loads(line) for line in (first / f"{split}.metadata.jsonl").read_text().splitlines()
                ]
                tasks = {
                    task: (first / task / f"{split}.jsonl").read_text().splitlines()
                    for task in dataset.TASKS
                }
                self.assertEqual(len(mixed), len(metadata))
                self.assertEqual(len(mixed), details["rows"])
                for index, meta in enumerate(metadata, 1):
                    self.assertEqual(meta["line"], index)
                    self.assertEqual(mixed[index - 1], tasks[meta["task"]][meta["task_line"] - 1])


if __name__ == "__main__":
    unittest.main()
