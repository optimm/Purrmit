import hashlib
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from pilot import STRATA, encode_example
from pilot_model import verify_file


class TokenizerStub:
    eos_token_id = 9

    def __init__(self, full, completion='{"result":true}'):
        self.full = full
        self.completion = completion
        self.calls = []

    def apply_chat_template(self, messages, **options):
        self.calls.append((messages, options))
        return [1, 2, 3] if options["add_generation_prompt"] else self.full

    def decode(self, tokens, *, skip_special_tokens):
        if tokens != [4, 5] or skip_special_tokens:
            raise AssertionError("expected only assistant payload tokens")
        return self.completion


class PilotTests(unittest.TestCase):
    messages = [
        {"role": "system", "content": "Return JSON."},
        {"role": "user", "content": "Ready?"},
        {"role": "assistant", "content": '{"result":true}'},
    ]

    def test_only_assistant_payload_and_eos_are_target_tokens(self):
        tokenizer = TokenizerStub([1, 2, 3, 4, 5, 9, 10])
        tokens, offset = encode_example(tokenizer, self.messages)
        self.assertEqual(tokens[:offset], (1, 2, 3))
        self.assertEqual(tokens[offset:], (4, 5, 9))
        self.assertEqual(tokenizer.calls[0][0], self.messages[:2])
        self.assertTrue(all(not options["enable_thinking"] for _, options in tokenizer.calls))

    def test_misaligned_prompt_or_incomplete_target_is_rejected(self):
        for full, completion in (
            ([1, 2, 0, 4, 5, 9], '{"result":true}'),
            ([1, 2, 3, 4, 5], '{"result":true}'),
            ([1, 2, 3, 4, 5, 9], '{"result":false}'),
        ):
            with self.subTest(full=full, completion=completion), self.assertRaises(ValueError):
                encode_example(TokenizerStub(full, completion), self.messages)

    def test_equal_task_counts_and_covered_strata(self):
        for task in ("desktop", "extraction", "policy"):
            counts = [count for (group, _), count in STRATA.items() if group == task]
            self.assertEqual([sum(column) for column in zip(*counts)], [6, 3])
            self.assertTrue(all(train and valid for train, valid in counts))

    def test_pinned_file_integrity_detects_same_size_replacement(self):
        with TemporaryDirectory() as temporary:
            path = Path(temporary) / "model.safetensors"
            contents = b"valid"
            digest = hashlib.sha256(contents).hexdigest()
            path.write_bytes(contents)
            verify_file(path, len(contents), digest)
            path.write_bytes(b"other")
            with self.assertRaisesRegex(ValueError, "checksum mismatch"):
                verify_file(path, len(contents), digest)


if __name__ == "__main__":
    unittest.main()
