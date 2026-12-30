import argparse
import unittest
from unittest.mock import patch

import extract
from run import compact


class ExtractionTests(unittest.TestCase):
    def test_fixture_labels_preserve_missing_details(self):
        cases = {case["id"]: case for case in extract.extraction_cases()}
        self.assertEqual(len(cases), 31)
        self.assertIsNone(cases["ambiguous-09"]["expected"]["action"])
        self.assertIsNone(cases["ambiguous-10"]["expected"]["action"])
        self.assertIsNone(cases["novel-05"]["expected"]["alias"])
        self.assertTrue(all(None in case["expected"].values()
                            for case in cases.values() if case["category"] != "draft"))

    def test_strict_output(self):
        expected = extract.extraction_cases()[0]["expected"]
        self.assertTrue(extract.score(compact(expected), expected)["exact_match"])
        self.assertTrue(extract.score('{ "agent": 1, "agent": 2 }', expected)["malformed_json"])
        self.assertTrue(extract.score('{"attempts":NaN}', expected)["malformed_json"])
        self.assertFalse(extract.score(compact({**expected, "attempts": True}), expected)["valid_output"])
        self.assertFalse(extract.score(compact({**expected, "extra": 0}), expected)["valid_output"])

    def test_report_counts_errors_and_hallucinations(self):
        case = next(case for case in extract.extraction_cases() if case["id"] == "ambiguous-02")
        incorrect = compact({**case["expected"], "alias": "models-key", "attempts": 2})
        outputs = [
            {"raw_output": incorrect, "error": None, "latency_ms": 21},
            {"raw_output": compact(case["expected"]), "error": None, "latency_ms": 61},
            {"raw_output": 'oops', "error": None, "latency_ms": 30},
            {"raw_output": '[]', "error": None, "latency_ms": 31},
            {"raw_output": None, "error": "timeout", "latency_ms": 100},
        ]
        with patch.object(extract, "request_completion", side_effect=outputs) as request:
            report = extract.run([case] * 5, argparse.Namespace())
        summary = report["summary"]
        self.assertEqual(summary["requests"], request.call_count)
        self.assertEqual(summary["exact_matches"], 1)
        self.assertEqual(summary["per_field"]["alias"]["accuracy"], 0.2)
        self.assertEqual(summary["missing_fields"], {"expected": 10, "detected": 3, "detection_rate": 0.3})
        self.assertEqual(summary["hallucinations"], {"total": 2, "filled_nulls": 1, "wrong_non_null": 1})
        self.assertEqual(summary["malformed_json"], 1)
        self.assertEqual(summary["invalid_schema"], 1)
        self.assertEqual(summary["request_errors"], 1)
        self.assertEqual(summary["p95_latency_ms"], 61)
        self.assertEqual(report["cases"][0]["raw_output"], incorrect)


if __name__ == "__main__":
    unittest.main()
