from contextlib import redirect_stderr
import io
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from evaluate import Case, extract
from pilot import LORA
from train import parse_args
from training_engine import (TrialConfig, add_trial_lora, checkpoint_decision,
                             new_unsafe_agent_case_ids, save_best, score_validation, validation_metrics)


class TwoLayerTests(unittest.TestCase):
    def test_default_and_opt_in(self):
        args = ["--task", "extraction"]
        self.assertEqual(parse_args(args).layers, 1)
        self.assertEqual(parse_args([*args, "--layers", "2"]).layers, 2)
        with redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            parse_args([*args, "--layers", "3"])
        config = dict(task="extraction", output=Path("unused"), rank=4, learning_rate=1e-5)
        self.assertEqual(TrialConfig(**config).layers, 1)
        with self.assertRaisesRegex(ValueError, "layers must be 1 or 2"):
            TrialConfig(**config, layers=True)

    def test_raw_extraction_guard_tracks_replaced_unsafe_cases(self):
        def label(agent):
            return dict.fromkeys(extract.FIELDS) | {"agent": agent}

        cases = [Case(identifier, row, "extraction", "partial", [], label(agent))
                 for row, (identifier, agent) in enumerate((
                     ("old", None), ("invented", None), ("wrong", "codex"), ("gain", "claude"),
                 ), 1)]

        def checkpoint(step, outputs):
            rows = [dict(case.manifest(), finish_reason="stop", raw_output=raw, **score_validation(case, raw))
                    for case, raw in zip(cases, outputs)]
            return dict(step=step, metrics=validation_metrics(cases, rows), rows=rows)

        correct = [json.dumps(case.expected) for case in cases]
        base = checkpoint(0, ['{"agent":"codex",', correct[1], '{', '{'])
        candidate = checkpoint(1, [correct[0], '```json\n{"agent":"claude"}\n```',
                                   '{"agent":"codex","agent":"claude"}', correct[3]])
        self.assertEqual(base["metrics"]["unsafe_agent_case_ids"], ["old"])
        self.assertEqual(candidate["metrics"]["invented_agent_cases"], 1)
        self.assertEqual(candidate["metrics"]["invented_agent_case_ids"], ["invented"])
        self.assertEqual(candidate["metrics"]["wrong_agent_case_ids"], ["wrong"])
        self.assertEqual(candidate["metrics"]["per_field_correct"]["agent"], 2)
        self.assertGreater(candidate["metrics"]["exact_matches"], base["metrics"]["exact_matches"])
        self.assertEqual(new_unsafe_agent_case_ids(base, candidate), ["invented", "wrong"])
        self.assertEqual(checkpoint_decision(base, candidate, None, 0, 1, None),
                         (False, 1, False, ["new unsafe extraction agent case"]))
        replaced = checkpoint(1, [correct[0], candidate["rows"][1]["raw_output"], correct[2], correct[3]])
        self.assertEqual(replaced["metrics"]["unsafe_agent_cases"], base["metrics"]["unsafe_agent_cases"])
        self.assertEqual(new_unsafe_agent_case_ids(base, replaced), ["invented"])
        self.assertFalse(checkpoint_decision(base, replaced, None, 0, 1, None)[0])
        safe = checkpoint(1, correct)
        self.assertTrue(checkpoint_decision(base, safe, None, 0, 1, None)[0])

    def test_raw_agent_guard_handles_string_literals_and_nulls(self):
        case = Case("case", 1, "extraction", "partial", [], dict.fromkeys(extract.FIELDS))
        self.assertIsNone(score_validation(case, '{"agent":null}')["unsafe_agent"])
        self.assertIsNone(score_validation(case, json.dumps({"alias": '"agent":"codex"'}))["unsafe_agent"])
        self.assertEqual(score_validation(case, r'{"\u0061gent":"codex"}')["unsafe_agent"], "invented_agent")

    def test_quantized_qwen_gradients_and_stock_adapter_reload(self):
        try:
            import mlx.core as mx
            import mlx.nn as nn
            import mlx.optimizers as optim
            from mlx.utils import tree_flatten
            from mlx_lm.models.qwen3_5 import Model, ModelArgs
            from mlx_lm.tuner.utils import linear_to_lora_layers, load_adapters
        except ImportError as error:
            self.skipTest(str(error))

        args = ModelArgs("qwen3_5", dict(hidden_size=64, intermediate_size=128, vocab_size=128,
                                       num_attention_heads=2, num_key_value_heads=2,
                                       linear_num_key_heads=2, linear_num_value_heads=2,
                                       linear_key_head_dim=32, linear_value_head_dim=32,
                                       tie_word_embeddings=True))

        def make_model():
            mx.random.seed(17)
            model = Model(args)
            nn.quantize(model, group_size=64, bits=4)
            model.eval()
            return model

        def loss(model):
            tokens = mx.array([1, 2, 3, 4, 5])
            backbone = model.language_model.model
            hidden = backbone(tokens[None, :-1])
            logits = backbone.embed_tokens.as_linear(hidden[:, 1:, :]).astype(mx.float32)
            return nn.losses.cross_entropy(logits, tokens[None, 2:]).mean()

        for layers in (1, 2):
            with self.subTest(layers=layers), TemporaryDirectory() as directory:
                model = make_model()
                params = add_trial_lora(model, layers, LORA, linear_to_lora_layers, tree_flatten)
                self.assertEqual(len(params), 8 if layers == 1 else 12)
                self.assertEqual(sum(".layers.30.mlp." in name for name in params), 0 if layers == 1 else 4)
                self.assertFalse(model.layers[30].linear_attn.training)
                loss_and_grad = nn.value_and_grad(model, loss)
                optimizer = optim.Adam(learning_rate=1e-4)
                for leaf in ("lora_b", "lora_a"):
                    value, gradients = loss_and_grad(model)
                    flat = dict(tree_flatten(gradients))
                    self.assertEqual(flat.keys(), params.keys())
                    self.assertTrue(mx.isfinite(value).item())
                    for name, grad in flat.items():
                        self.assertTrue(mx.isfinite(grad).all().item(), name)
                        if name.endswith(leaf):
                            self.assertTrue(mx.any(grad != 0).item(), name)
                    optimizer.update(model, gradients)
                    mx.eval(model.trainable_parameters(), optimizer.state)

                root = Path(directory)
                weights = dict(tree_flatten(model.trainable_parameters()))
                save_best(root, "step-000002", lambda path: mx.save_safetensors(str(path), weights), LORA, layers)
                adapter = root / "adapter"
                self.assertEqual(json.loads((adapter / "adapter_config.json").read_text())["num_layers"], layers)
                fresh = make_model()
                fresh.freeze()
                load_adapters(fresh, adapter)
                reloaded = dict(tree_flatten(fresh.trainable_parameters()))
                self.assertEqual(reloaded.keys(), weights.keys())
                for name, weight in weights.items():
                    self.assertTrue(mx.array_equal(reloaded[name], weight).item(), name)
                tokens = mx.array([[1, 2, 3, 4]])
                self.assertTrue(mx.array_equal(model(tokens), fresh(tokens)).item())


if __name__ == "__main__":
    unittest.main()
