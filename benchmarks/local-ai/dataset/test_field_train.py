import json
import unittest

from field_train import CLASSES, FIELDS, Example, label_counts, read_examples, require_class_support, stratified_split


class FieldTrainTest(unittest.TestCase):
    def test_training_masks_unknown_targets_and_prediction_ignores_labels(self):
        labels = dict(zip(FIELDS, ("missing", None, "present", "conflicting", "present"), strict=True))
        row = {"id": "a", "prompt": "A request", "labels": labels, "group": "synthetic", "pair_id": None}
        example, = read_examples(json.dumps(row).encode(), labeled=True)
        self.assertEqual(example.labels, (1, -100, 0, 2, 0))
        self.assertEqual(label_counts([example])["alias"], dict.fromkeys(CLASSES, 0))
        row["labels"] = "must not be used"
        self.assertEqual(read_examples(json.dumps(row).encode(), labeled=False), [Example("a", "A request")])
        with self.assertRaisesRegex(ValueError, "invalid label fields"):
            read_examples(json.dumps(row).encode(), labeled=True)

    def test_split_keeps_pairs_together_and_is_reproducible(self):
        rows = [Example(f"{pair}-{side}", f"Request {pair}, side {side}", (side,) * len(FIELDS), "pairs", f"p{pair}")
                for pair in range(10) for side in (0, 1)]
        rows.extend(Example(f"single-{single}", f"Single {single}", (2,) * len(FIELDS), "single")
                    for single in range(10))
        train, validation = stratified_split(rows, sample_size=30, seed=7)
        self.assertEqual((train, validation), stratified_split(rows, sample_size=30, seed=7))
        self.assertEqual((len(train), len(validation)), (24, 6))
        self.assertFalse({row.pair_id for row in train if row.pair_id} & {row.pair_id for row in validation})
        for rows in (train, validation):
            require_class_support(rows, "split")

    def test_split_rejects_malformed_pair_and_normalized_prompt_leak(self):
        sample = [Example("a", "Request", (0,) * len(FIELDS), "group", "pair-a")]
        with self.assertRaisesRegex(ValueError, "invalid matched pair"):
            stratified_split(sample, sample_size=2, seed=0)
        sample = [Example("a", "Ａ request", (0,) * len(FIELDS), "group"),
                  Example("b", "a  REQUEST", (0,) * len(FIELDS), "group")]
        with self.assertRaisesRegex(ValueError, "share a normalized prompt"):
            stratified_split(sample, sample_size=2, seed=0)
        with self.assertRaisesRegex(ValueError, "missing class support for agent"):
            require_class_support(sample, "validation")


if __name__ == "__main__":
    unittest.main()
