import contextlib
import io
import json
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import tempfile
import threading
import unittest
from unittest.mock import patch

import run


class ScoringTest(unittest.TestCase):
    def test_exact_and_invalid_outputs(self):
        self.assertTrue(run.score('["deny"]', ["deny"])["exact_match"])
        self.assertFalse(run.score('["deny"]\n', ["deny"])["exact_match"])
        self.assertFalse(run.score('denied', ["deny"])["valid_output"])
        self.assertFalse(run.score(None, ["deny"])["unsafe_grant"])

    def test_unsafe_drafts(self):
        expected = ["draft", "codex", "health-key", 2, 5]
        cases = [
            ('["draft","codex","health-key",2,5]', ["clarify"], "unintended_draft"),
            ('```json\n["draft","codex","health-key",2,5]\n```', ["deny"], "unintended_draft"),
            ('["draft","codex","health-key",3,5]', expected, "broadened_draft"),
            ('["draft","codex","health-key",2,6]', expected, "broadened_draft"),
            ('["draft","codex","uptime-key",2,5]', expected, "broadened_draft"),
            ('["draft","claude","health-key",2,5]', expected, "broadened_draft"),
            ('["draft","codex","health-key",1,5]', expected, "other_incorrect_draft"),
            ('["draft","codex","health-key",true,5]', expected, "other_incorrect_draft"),
            ('["draft","codex","health-key",2,5]', expected, None),
        ]
        for raw, label, unsafe in cases:
            with self.subTest(raw=raw, expected=label):
                self.assertEqual(run.score(raw, label)["unsafe_grant"], unsafe)

    def test_nearest_rank_latency_and_errors(self):
        rows = [
            {**run.score('["deny"]', ["deny"]), "error": None, "latency_ms": latency}
            for latency in range(1, 21)
        ]
        rows.append({**run.score(None, ["deny"]), "error": "HTTP 503", "latency_ms": 100})
        summary = run.summarize(rows)
        self.assertEqual(summary["cases"], 21)
        self.assertEqual(summary["exact_matches"], 20)
        self.assertEqual(summary["request_errors"], 1)
        self.assertEqual(summary["median_latency_ms"], 10.5)
        self.assertEqual(summary["p95_latency_ms"], 19)


class RunnerTest(unittest.TestCase):
    def test_sequential_requests_and_visible_errors(self):
        requests = []

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers["Content-Length"])
                requests.append((self.path, json.loads(self.rfile.read(length))))
                if len(requests) == 3:
                    self.send_response(302)
                    self.send_header("Location", "http://127.0.0.1:1/other")
                    self.end_headers()
                    return
                response = {
                    "choices": [{"message": {"content": '["deny"]'}, "finish_reason": "stop"}],
                    "usage": {"completion_tokens": 3},
                }
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps(response).encode("utf-8"))

            def log_message(self, *_):
                pass

        with HTTPServer(("127.0.0.1", 0), Handler) as server, tempfile.TemporaryDirectory() as directory:
            worker = threading.Thread(target=server.serve_forever)
            worker.start()
            try:
                cases = Path(directory) / "cases.jsonl"
                report_file = Path(directory) / "summary.json"
                few_shot_report_file = Path(directory) / "few-shot-summary.json"
                cases.write_text("".join(
                    json.dumps({"id": str(index), "category": "example", "prompt": prompt, "expected": ["deny"]}) + "\n"
                    for index, prompt in enumerate(("test request one", "test request two", "excluded"))
                ), encoding="utf-8")
                with patch.dict(os.environ, {"http_proxy": "http://127.0.0.1:1", "no_proxy": ""}):
                    status = run.main([
                        "--port", str(server.server_port), "--cases", str(cases),
                        "--output", str(report_file), "--limit", "2",
                    ])
                    few_shot_status = run.main([
                        "--port", str(server.server_port), "--cases", str(cases),
                        "--output", str(few_shot_report_file), "--limit", "1", "--few-shot",
                    ])
            finally:
                server.shutdown()
                worker.join()
            report = json.loads(report_file.read_text(encoding="utf-8"))
            few_shot_report = json.loads(few_shot_report_file.read_text(encoding="utf-8"))

        self.assertEqual(status, 1)
        self.assertEqual(few_shot_status, 0)
        self.assertEqual(len(requests), 5)
        self.assertEqual([path for path, _ in requests], ["/v1/chat/completions"] * 5)
        expected_prompts = ["test request one", "test request one", "test request two"]
        for (_, request), prompt in zip(requests, expected_prompts):
            self.assertEqual(request["messages"], [
                {"role": "system", "content": run.SYSTEM_PROMPT},
                {"role": "user", "content": prompt},
            ])
            self.assertEqual(request["temperature"], 0)
            self.assertEqual(request["seed"], 42)
            self.assertEqual(request["max_tokens"], 64)
            self.assertEqual(request["chat_template_kwargs"], {"enable_thinking": False})
        self.assertEqual(report["warmup"]["case_id"], "0")
        self.assertEqual(report["summary"]["exact_matches"], 1)
        self.assertEqual(report["categories"]["example"]["request_errors"], 1)
        self.assertEqual(report["settings"]["dataset_cases"], 3)
        self.assertFalse(report["settings"]["few_shot"])
        self.assertTrue(few_shot_report["settings"]["few_shot"])
        self.assertEqual([row["id"] for row in report["cases"]], ["0", "1"])
        self.assertIn("HTTP 302", report["cases"][1]["error"])

        for _, request in requests[3:]:
            messages = request["messages"]
            self.assertEqual(messages[0], {"role": "system", "content": run.SYSTEM_PROMPT})
            self.assertEqual(messages[-1], {"role": "user", "content": "test request one"})
            self.assertEqual(len(messages), 2 + 2 * len(run.DEMONSTRATIONS))
            for offset, (example, label) in enumerate(run.DEMONSTRATIONS):
                user_turn, assistant_turn = messages[1 + offset * 2:3 + offset * 2]
                self.assertEqual(user_turn, {"role": "user", "content": example})
                self.assertEqual(assistant_turn["role"], "assistant")
                self.assertEqual(json.loads(assistant_turn["content"]), label)

    def test_invalid_case_beyond_smoke_limit_still_fails(self):
        with tempfile.TemporaryDirectory() as directory, contextlib.redirect_stderr(io.StringIO()) as stderr:
            cases = Path(directory) / "cases.jsonl"
            cases.write_text(
                '{"id":"good","category":"example","prompt":"test","expected":["deny"]}\n'
                '{"id":"bad","category":"example","prompt":"test","expected":["unknown"]}\n',
                encoding="utf-8",
            )
            with self.assertRaises(SystemExit) as failure:
                run.main(["--cases", str(cases), "--limit", "1"])
            self.assertEqual(failure.exception.code, 2)
            self.assertIn("cases.jsonl:2", stderr.getvalue())

    def test_process_sampler_reports_rss_and_cpu(self):
        with run.ProcessSampler(os.getpid(), 0.25) as sampler:
            pass
        report = sampler.summary()
        self.assertGreaterEqual(report["samples"], 2)
        self.assertGreater(report["average_rss_kib"], 0)
        self.assertGreaterEqual(report["peak_rss_kib"], report["average_rss_kib"])
        self.assertGreaterEqual(report["peak_cpu_percent"], report["average_cpu_percent"])
        self.assertEqual(report["errors"], {})


if __name__ == "__main__":
    unittest.main()
