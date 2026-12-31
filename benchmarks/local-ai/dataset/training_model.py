"""Pinned local models supported by the per-task trainer."""

import argparse
from dataclasses import dataclass
from pathlib import Path

from pilot import MODEL, PILOT
from pilot_model import FILES, MODEL_REPO, MODEL_REVISION, WEIGHTS, fetch_model, verify_model


@dataclass(frozen=True)
class ModelSpec:
    directory: Path
    repo: str
    revision: str
    files: dict
    layers: int

    def verify(self):
        verify_model(self.directory, files=self.files)

    def fetch(self):
        fetch_model(self.directory, repo=self.repo, revision=self.revision, files=self.files)
        self.verify()

    def provenance(self):
        return dict(model=self.repo, revision=self.revision, weights_sha256=self.files[WEIGHTS][1])


MODEL_SPECS = {
    "4b": ModelSpec(MODEL, MODEL_REPO, MODEL_REVISION, FILES, 32),
    "2b": ModelSpec(
        PILOT / "model-2b", "mlx-community/Qwen3.5-2B-4bit",
        "674aaa7240b91e8012fcad5d791b7dfe5ba90207",
        {
            "chat_template.jinja": (7755, "0ef09f214eaa6d9bca297988afc1454b5827b2c7"),
            "config.json": (3113, "6d901903a287e72c3677c1f8242a9f30c39dd117"),
            "model.safetensors.index.json": (81722, "2d9ef9d4c10685ab801a5d2011821d700b688d5f"),
            "tokenizer.json": FILES["tokenizer.json"],
            "tokenizer_config.json": FILES["tokenizer_config.json"],
            WEIGHTS: (1722271785, "713fe7e5d3c3965f7106b0d0ee17615f7869c23c8d327996df8c1196fbcf07d5"),
        },
        24,
    ),
}


def main():
    from train import pilot_lock
    from training_guard import TrainingGuard

    parser = argparse.ArgumentParser(description="Fetch and verify a pinned MLX base model")
    parser.add_argument("--model", choices=MODEL_SPECS, required=True)
    args = parser.parse_args()
    with pilot_lock():
        TrainingGuard().check(force=True)
        MODEL_SPECS[args.model].fetch()


if __name__ == "__main__":
    main()
