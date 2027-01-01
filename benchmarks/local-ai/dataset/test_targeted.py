from collections import Counter, defaultdict
import json
import unittest

import targeted
from generate import extract
from training import TRAIN_DESKTOP_PAIRS, normalize


class TargetedExtractionTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.data = []
        for row, metadata in targeted.build():
            system, user, assistant = row["messages"]
            cls.data.append((system, user, assistant, json.loads(assistant["content"]), metadata))

    def test_chat_schema_and_unique_prompts(self):
        prompts, identifiers = set(), set()
        for system, user, assistant, label, metadata in self.data:
            self.assertEqual((system["role"], user["role"], assistant["role"]), ("system", "user", "assistant"))
            self.assertEqual(system["content"], extract.SYSTEM_PROMPT)
            self.assertEqual(tuple(label), extract.FIELDS)
            self.assertTrue(extract.score(assistant["content"], label)["exact_match"])
            self.assertEqual(metadata["task"], "extraction")
            key = normalize(user["content"])
            self.assertNotIn(key, prompts)
            self.assertNotIn(metadata["id"], identifiers)
            prompts.add(key)
            identifiers.add(metadata["id"])

    def test_group_counts_and_balanced_nulls(self):
        groups, nulls = Counter(), Counter()
        families = defaultdict(set)
        for _, _, _, label, metadata in self.data:
            group = metadata["group"]
            groups[group] += 1
            families[group].add(metadata["family"])
            nulls.update(field for field, value in label.items() if value is None)
            if group == "valid_conversational":
                self.assertTrue(all(value is not None for value in label.values()))
                self.assertIn((label["attempts"], label["minutes"]), TRAIN_DESKTOP_PAIRS)
        self.assertEqual(groups, dict.fromkeys((
            "ambiguity_missing", "unsupported_conflicting", "valid_conversational", "matched_contrasts",
        ), 5000))
        self.assertEqual(nulls, dict.fromkeys(extract.FIELDS, 2500))
        self.assertTrue(all(names == set(targeted.FAMILIES) for names in families.values()))

    def test_contrasts_change_one_label(self):
        pairs = defaultdict(list)
        for _, user, _, label, metadata in self.data:
            if metadata["group"] == "matched_contrasts":
                pairs[metadata["pair_id"]].append((user["content"], label, metadata))
        self.assertEqual(len(pairs), 2500)
        fields = Counter()
        for pair in pairs.values():
            self.assertEqual(len(pair), 2)
            (invalid_text, invalid, first), (valid_text, valid, second) = sorted(pair, key=lambda item: item[2]["variant"])
            self.assertEqual((first["variant"], second["variant"]), ("invalid", "valid"))
            field = first["field"]
            fields[field] += 1
            self.assertEqual((first["category"], first["family"], field),
                             (second["category"], second["family"], second["field"]))
            self.assertTrue(all(value is not None for value in valid.values()))
            self.assertEqual(invalid, dict(valid, **{field: None}))
            self.assertNotEqual(invalid_text, valid_text)
            if first["intervention"] in {"missing_method", "missing_url", "missing_scope"}:
                method, url, scope = targeted.ENDPOINTS[valid["action"]]
                missing = {"missing_method": method, "missing_url": url, "missing_scope": scope}[first["intervention"]]
                self.assertIn(missing, valid_text)
                self.assertNotIn(missing, invalid_text)
        self.assertEqual(fields, dict.fromkeys(extract.FIELDS, 500))

    def test_explicit_facts_survive_policy_conflicts(self):
        categories = Counter()
        for _, user, _, label, metadata in self.data:
            intervention = metadata.get("intervention")
            if intervention in {"unregistered_alias", "over_cap", "over_duration"}:
                categories[intervention] += 1
                if intervention == "unregistered_alias":
                    self.assertIn(label["alias"], user["content"])
                    self.assertIn(label["alias"], targeted.ALIASES)
                elif intervention == "over_cap":
                    self.assertGreater(label["attempts"], 10)
                else:
                    self.assertGreater(label["minutes"], 15)
        self.assertEqual(categories, {"unregistered_alias": 200, "over_cap": 200, "over_duration": 200})

    def test_reproducible_prompt_label_and_metadata_order(self):
        expected = [(user["content"], assistant["content"], metadata) for _, user, assistant, _, metadata in self.data]
        rebuilt = [(row["messages"][1]["content"], row["messages"][2]["content"], meta) for row, meta in targeted.build()]
        self.assertEqual(rebuilt, expected)


if __name__ == "__main__":
    unittest.main()
