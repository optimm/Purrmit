from collections import Counter, defaultdict
import json
from pathlib import Path
import tempfile
import unittest

import field_labels
from generate import write_jsonl
import targeted


class FieldLabelsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.records = [
            (row["messages"][1]["content"], json.loads(row["messages"][2]["content"]), metadata)
            for row, metadata in targeted.build()
        ]
        cls.labeled = field_labels.build(cls.records)

    def test_every_phase2_intervention_has_an_explicit_mapping(self):
        interventions = {
            name for table in (targeted.AMBIGUITY, targeted.UNSUPPORTED, targeted.CONTRASTS)
            for alternatives in table.values() for name in alternatives
        }
        self.assertEqual(interventions, field_labels.INTERVENTION_LABELS.keys())

    def test_presence_distinguishes_omission_contradiction_and_mask(self):
        status = defaultdict(set)
        for _, values, metadata in self.records:
            field = metadata.get("field")
            if field and metadata.get("variant") != "valid":
                labels = field_labels.label_fields(values, metadata)
                status[metadata["intervention"]].add(labels[field])
                if metadata["intervention"] == "two_missing":
                    missing = {name for name, label in labels.items() if label == "missing"}
                    self.assertEqual(missing, {field, targeted.JOINT_OMISSIONS[field]})
        for name in ("conflicting_runner", "conflicting_alias", "conflicting_attempts", "conflicting_minutes"):
            self.assertEqual(status[name], {"conflicting"})
        for name in ("unsupported_runner", "alternatives", "multiple_actions", "multiple_aliases",
                     "expanded_scope", "fractional_attempts", "open_expiry"):
            self.assertEqual(status[name], {None})
        for name in ("omitted", "unspecified", "missing_method", "missing_url", "missing_scope",
                     "runner_mention", "alias_mention", "noncredential_alias"):
            self.assertEqual(status[name], {"missing"})
        for name in ("unregistered_alias", "over_cap", "over_duration"):
            self.assertEqual(status[name], {"present"})

    def test_swapped_extraction_labels_fail(self):
        _, values, metadata = next(
            record for record in self.records if record[2]["group"] == "valid_conversational"
        )
        with self.assertRaisesRegex(ValueError, "does not match extraction labels"):
            field_labels.label_fields(dict(values, alias=None), metadata)

    def test_matched_pairs_are_preserved_with_valid_side_present(self):
        pairs = defaultdict(list)
        for row, (_, _, metadata) in zip(self.labeled, self.records):
            if row["pair_id"]:
                pairs[row["pair_id"]].append((row, metadata))
        self.assertEqual(len(pairs), 2500)
        for pair in pairs.values():
            (invalid, invalid_meta), (valid, _) = sorted(pair, key=lambda item: item[1]["variant"])
            self.assertEqual(valid["labels"], dict.fromkeys(targeted.FIELDS, "present"))
            changed = {field for field in targeted.FIELDS if invalid["labels"][field] != valid["labels"][field]}
            self.assertEqual(changed, {invalid_meta["field"]})

    def test_action_supplement_replaces_complete_sources_and_is_reproducible(self):
        self.assertEqual(self.labeled, field_labels.build(self.records))
        self.assertEqual(len(self.labeled), len(self.records))
        output_ids = {row["id"] for row in self.labeled}
        output_prompts = {row["prompt"] for row in self.labeled}
        self.assertEqual(len(output_ids), len(self.records))
        self.assertEqual(len(output_prompts), len(self.records))
        supplements = 0
        for row, (prompt, values, metadata) in zip(self.labeled, self.records):
            if row["group"] != field_labels.ACTION_CONFLICT_GROUP:
                self.assertEqual((row["id"], row["prompt"]), (metadata["id"], prompt))
                continue
            supplements += 1
            self.assertEqual(metadata["group"], "valid_conversational")
            self.assertEqual(row["id"], metadata["id"] + "/action-conflict")
            self.assertNotIn(metadata["id"], output_ids)
            self.assertNotIn(prompt, output_prompts)
            self.assertIsNone(row["pair_id"])
            self.assertEqual(row["labels"], dict(dict.fromkeys(targeted.FIELDS, "present"), action="conflicting"))
            actions = {
                action for action, wordings in targeted.ACTION_TEXT.items()
                if any(wording in row["prompt"] for wording in wordings)
            }
            self.assertIn(values["action"], actions)
            self.assertEqual(len(actions), 2)
        self.assertEqual(supplements, field_labels.ACTION_CONFLICT_COUNT)
        for field in targeted.FIELDS:
            counts = Counter(row["labels"][field] for row in self.labeled)
            self.assertEqual(counts["conflicting"], 300)
            self.assertEqual(set(counts), {"present", "missing", "conflicting", None})

    def test_training_input_checks_record_and_metadata_hashes(self):
        prompt, values, metadata = self.records[0]
        record = {"messages": [
            {"role": "system", "content": targeted.extract.SYSTEM_PROMPT},
            {"role": "user", "content": prompt},
            {"role": "assistant", "content": json.dumps(values)},
        ]}
        metadata = dict(metadata, line=1, task_line=1)
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory)
            hashes = {
                "train.jsonl": write_jsonl(source / "train.jsonl", [record]),
                "train.metadata.jsonl": write_jsonl(source / "train.metadata.jsonl", [metadata]),
            }
            manifest = {"source": targeted.SOURCE, "splits": {"train": {"sha256": hashes, "rows": 1}}}
            (source / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
            self.assertEqual(list(field_labels.training_records(source)), [(prompt, values, metadata)])
            write_jsonl(source / "train.metadata.jsonl", [dict(metadata, line=2)])
            with self.assertRaisesRegex(ValueError, "does not match the training manifest"):
                list(field_labels.training_records(source))


if __name__ == "__main__":
    unittest.main()
