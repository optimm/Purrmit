import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest

from pilot import LORA
from pilot_model import fetch_model
from train import parse_args
from training_engine import TrialConfig, add_trial_lora, save_best
from training_model import MODEL_SPECS


class TrainingModelTests(unittest.TestCase):
    def test_model_default_and_2b_opt_in(self):
        self.assertEqual(parse_args(["--task", "extraction"]).model, "4b")
        self.assertEqual(parse_args(["--task", "extraction", "--model", "2b"]).model, "2b")
        config = dict(task="extraction", output=Path("unused"), rank=4, learning_rate=1e-5)
        self.assertEqual(TrialConfig(**config).model, "4b")
        with self.assertRaisesRegex(ValueError, "unknown training model"):
            TrialConfig(**config, model="remote")

    def test_lora_uses_the_last_2b_layer(self):
        blocks = [SimpleNamespace(is_linear=index % 4 != 3) for index in range(MODEL_SPECS["2b"].layers)]
        included = [
            f"language_model.model.layers.23.{target}.{leaf}"
            for target in LORA["keys"] for leaf in ("lora_a", "lora_b")
        ]
        model = SimpleNamespace(layers=blocks, freeze=lambda: None,
                                trainable_parameters=lambda: [(name, object()) for name in included])
        self.assertEqual(list(add_trial_lora(model, 1, LORA, lambda *_: None, list)), included)
        blocks[-1].is_linear = True
        with self.assertRaisesRegex(ValueError, "unexpected Qwen3.5 attention types"):
            add_trial_lora(model, 1, LORA, lambda *_: None, list)

    def test_saved_adapter_records_2b_provenance(self):
        model = MODEL_SPECS["2b"]
        with TemporaryDirectory() as directory:
            output = Path(directory)
            save_best(output, "step-000100", lambda path: path.write_bytes(b"test"), LORA,
                      provenance=model.provenance())
            adapter = output / "adapter"
            config = json.loads((adapter / "adapter_config.json").read_text())
            self.assertEqual(config, dict(num_layers=1, lora_parameters=LORA, **model.provenance()))
            self.assertEqual(adapter.readlink(), Path("checkpoints/step-000100"))

    def test_fetch_rejects_a_symlink_at_the_download_path(self):
        with TemporaryDirectory() as directory:
            model = Path(directory)
            outside = model / "outside"
            outside.write_text("must be preserved")
            (model / "weights.part").symlink_to(outside)
            with self.assertRaisesRegex(ValueError, "invalid temporary model file"):
                fetch_model(model, files={"weights": (5, "checksum")})
            self.assertEqual(outside.read_text(), "must be preserved")


if __name__ == "__main__":
    unittest.main()
