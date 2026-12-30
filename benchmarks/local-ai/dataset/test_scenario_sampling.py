"""Offline regression tests for scenario-balanced extraction sampling."""

from pathlib import Path
import unittest
from unittest.mock import patch

from evaluate import Case
from training_engine import ChatRow, TrialConfig, partition_rows, training_schedule


def rows_by_category(count=8):
    rows = []
    for category in ("complete", "partial", "missing"):
        for index in range(count):
            identifier = f"{category}-{index}"
            case = Case(identifier, len(rows) + 1, "extraction", category, [], {}, ())
            rows.append(ChatRow(case, {}, category=category))
    return rows


class ScenarioSamplingTests(unittest.TestCase):
    def config(self, **overrides):
        values = dict(task="extraction", output=Path("unused"), rank=4, learning_rate=1e-5,
                      seed=42, steps=500, eval_every=100, validation_size=120, patience=5,
                      scenario_balanced=True)
        values.update(overrides)
        return TrialConfig(**values)

    def test_every_training_interval_covers_categories_without_repeats(self):
        rows = rows_by_category(40)
        config = self.config(validation_size=12, eval_every=6)
        optimizer, _ = partition_rows(rows, config)
        schedule = list(training_schedule(optimizer, config, 24))
        self.assertEqual(schedule, list(training_schedule(optimizer, config, 24)))
        for start in range(0, 24, config.eval_every):
            interval = schedule[start:start + config.eval_every]
            self.assertEqual({row.category for row in interval}, {"complete", "partial", "missing"})
            self.assertEqual(len({row.case.id for row in interval}), len(interval))

    def test_partition_is_deterministic_disjoint_and_keeps_category_coverage(self):
        rows = rows_by_category(12)
        first = partition_rows(rows, self.config(validation_size=12))
        second = partition_rows(rows[::-1], self.config(validation_size=12))
        self.assertEqual(first, second)
        optimizer, validation = first
        self.assertFalse({row.case.id for row in optimizer} & {row.case.id for row in validation})
        self.assertEqual({row.category for row in optimizer}, {"complete", "partial", "missing"})
        self.assertEqual({row.category for row in validation}, {"complete", "partial", "missing"})

    def test_rejects_infeasible_category_split(self):
        with self.assertRaisesRegex(ValueError, "category|scenario|optimizer|validation"):
            partition_rows(rows_by_category(1), self.config(validation_size=3))

    def test_rejects_interval_too_short_for_category_coverage(self):
        rows = rows_by_category(8)
        config = self.config(validation_size=6, eval_every=2)
        optimizer, _ = partition_rows(rows, config)
        with self.assertRaisesRegex(ValueError, "eval_every|scenario category"):
            list(training_schedule(optimizer, config, 6))

    def test_non_balanced_partition_preserves_existing_stratum_mode(self):
        rows = rows_by_category(8)
        rows = [ChatRow(Case(row.case.id, row.case.row, "extraction",
                             "partial" if row.category != "complete" else "complete", [], {}, ()), {})
                for row in rows]
        old_config = self.config(scenario_balanced=False, validation_size=4)
        with patch("training_engine.random.Random") as rng:
            rng.return_value.shuffle.side_effect = lambda pool: None
            optimizer, validation = partition_rows(rows, old_config)
        self.assertEqual(len(validation), 4)
        self.assertEqual({row.case.stratum for row in optimizer}, {"complete", "partial"})
        self.assertEqual({row.case.stratum for row in validation}, {"complete", "partial"})


if __name__ == "__main__":
    unittest.main()
