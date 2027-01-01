#!/usr/bin/env python3
"""Fit and evaluate a local linear completeness classifier over frozen MiniLM."""

from __future__ import annotations

import argparse
from collections import defaultdict
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import random
import sys
import time

from training_engine import load_training_rows
from training_guard import GuardTriggered, TrainingGuard
from verify_expanded import normalize

EXPANDED = Path(__file__).resolve().parents[3] / "planning/local-ai-data/expanded"
MODEL_ID = "sentence-transformers/all-MiniLM-L6-v2"
MODEL_REVISION = "1110a243fdf4706b3f48f1d95db1a4f5529b4d41"
MODEL_FILES = {
    "model_qint8_arm64.onnx": "4278337fd0ff3c68bfb6291042cad8ab363e1d9fbc43dcb499fe91c871902474",
    "tokenizer.json": "be50c3628f2bf5bb5e3a7f17b1f74611b2561a3a27eeab05e5aa30f411572037",
}
SEED = 4927
MAX_TOKENS = 256
BATCH_SIZE = 16


@dataclass(frozen=True)
class Example:
    id: str
    prompt: str
    incomplete: bool
    group: str
    pair: str | None


def read_examples(phase2):
    rows, source = load_training_rows("extraction", training_dir=phase2)
    raw_metadata = (phase2 / "train.metadata.jsonl").read_bytes()
    if hashlib.sha256(raw_metadata).hexdigest() != source["metadata_sha256"]:
        raise ValueError("training metadata changed while reading")
    metadata = [json.loads(line) for line in raw_metadata.splitlines()]
    examples = []
    for row, item in zip(rows, metadata, strict=True):
        group, pair = item["group"], item.get("pair_id")
        if row.case.id != item["id"] or bool(pair) != (group == "matched_contrasts"):
            raise ValueError(f"invalid Phase 2 grouping for {row.case.id}")
        examples.append(Example(row.case.id, row.case.messages[1]["content"],
                                None in row.case.expected.values(), group, pair))
    return examples, source


def split_examples(examples, *, sample_size, seed):
    """Sample each generator group proportionately, moving whole contrasts."""
    if sample_size < 1:
        raise ValueError("sample size must be positive")
    singles, pairs = defaultdict(list), defaultdict(list)
    for row in examples:
        if row.pair is None:
            singles[row.group].append([row])
        else:
            pairs[row.pair].append(row)
    for pair, rows in pairs.items():
        if len(rows) != 2 or rows[0].group != rows[1].group or rows[0].incomplete == rows[1].incomplete:
            raise ValueError(f"invalid matched contrast {pair}")
        singles[rows[0].group].append(rows)

    rng = random.Random(seed)
    train, validation = [], []
    target = min(len(examples), sample_size)
    for group in sorted(singles):
        units = sorted(singles[group], key=lambda unit: unit[0].id)
        rng.shuffle(units)
        width = len(units[0])
        if any(len(unit) != width for unit in units):
            raise ValueError(f"mixed unit sizes in generator group {group}")
        count = len(units) * target // len(examples)
        if count < 2:
            raise ValueError(f"sample size cannot populate both splits for {group}")
        reserved = max(1, count // 5)
        validation.extend(row for unit in units[:reserved] for row in unit)
        train.extend(row for unit in units[reserved:count] for row in unit)
    for split in (train, validation):
        if {row.incomplete for row in split} != {False, True}:
            raise ValueError("train and validation each require both classes")
    return train, validation


def confusion(labels, probabilities, threshold):
    counts = dict(tp=0, fp=0, tn=0, fn=0)
    for incomplete, probability in zip(labels, probabilities, strict=True):
        if probability >= threshold:
            counts["tp" if incomplete else "fp"] += 1
        else:
            counts["fn" if incomplete else "tn"] += 1
    return counts


def choose_threshold(labels, probabilities):
    """Maximize balanced accuracy, favoring incomplete recall on ties."""
    def rank(threshold):
        counts = confusion(labels, probabilities, threshold)
        tp, fp, tn, fn = (counts[key] for key in ("tp", "fp", "tn", "fn"))
        balanced_numerator = tp * (tn + fp) + tn * (tp + fn)
        return balanced_numerator, tp, -abs(threshold - 0.5)

    return max((step / 100 for step in range(101)), key=rank)


class MiniLM:
    def __init__(self, directory):
        import numpy as np
        import onnxruntime as ort
        from tokenizers import Tokenizer

        for filename, expected in MODEL_FILES.items():
            if hashlib.sha256((directory / filename).read_bytes()).hexdigest() != expected:
                raise ValueError(f"unexpected MiniLM file digest for {filename}")
        self.np = np
        self.tokenizer = Tokenizer.from_file(str(directory / "tokenizer.json"))
        self.tokenizer.enable_truncation(max_length=MAX_TOKENS)
        self.tokenizer.enable_padding(pad_id=self.tokenizer.token_to_id("[PAD]"))
        options = ort.SessionOptions()
        options.intra_op_num_threads = 1
        options.inter_op_num_threads = 1
        self.session = ort.InferenceSession(str(directory / "model_qint8_arm64.onnx"),
                                            sess_options=options, providers=["CPUExecutionProvider"])

    def encode(self, prompts, check):
        np = self.np
        embeddings = np.empty((len(prompts), 384), dtype=np.float32)
        # Group similar lengths to reduce padding and scatter back to source order.
        order = sorted(range(len(prompts)), key=lambda index: len(prompts[index]))
        for start in range(0, len(order), BATCH_SIZE):
            check()
            positions = order[start:start + BATCH_SIZE]
            tokens = self.tokenizer.encode_batch([prompts[index] for index in positions])
            mask = np.array([token.attention_mask for token in tokens], dtype=np.int64)
            state, = self.session.run(None, {
                "input_ids": np.array([token.ids for token in tokens], dtype=np.int64),
                "token_type_ids": np.array([token.type_ids for token in tokens], dtype=np.int64),
                "attention_mask": mask,
            })
            pooled = (state * mask[..., None].astype(np.float32)).sum(axis=1) / mask.sum(axis=1)[:, None]
            embeddings[positions] = pooled / np.maximum(np.linalg.norm(pooled, axis=1, keepdims=True), 1e-12)
        check()
        return embeddings


def read_cases(path):
    ids, cases = set(), []
    with path.open(encoding="utf-8") as stream:
        for line in stream:
            row = json.loads(line)
            identifier, prompt = row["id"], row["prompt"]
            if not isinstance(identifier, str) or not identifier or identifier in ids:
                raise ValueError(f"invalid or duplicate case ID at {path}: {identifier!r}")
            if not isinstance(prompt, str) or not prompt.strip():
                raise ValueError(f"empty case prompt for {identifier}")
            ids.add(identifier)
            cases.append((identifier, prompt))
    if not cases:
        raise ValueError(f"no cases in {path}")
    return cases


def prediction_rows(cases, probabilities, threshold):
    return [
        dict(id=identifier, prompt_sha256=hashlib.sha256(prompt.encode("utf-8")).hexdigest(),
             predicted_incomplete=bool(probability >= threshold), probability=float(probability))
        for (identifier, prompt), probability in zip(cases, probabilities, strict=True)
    ]


def run(args):
    for variable in ("OMP_NUM_THREADS", "OPENBLAS_NUM_THREADS", "MKL_NUM_THREADS",
                     "BLIS_NUM_THREADS", "VECLIB_MAXIMUM_THREADS"):
        os.environ[variable] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"

    import numpy as np
    import onnxruntime
    import sklearn
    from sklearn.linear_model import LogisticRegression
    import tokenizers

    examples, source = read_examples(args.phase2)
    train, validation = split_examples(examples, sample_size=args.sample_size, seed=args.seed)
    training_prompts = {normalize(row.prompt) for row in examples}
    guard = TrainingGuard(allow_battery=True, min_battery_percent=40, max_battery_minutes=2)
    started = time.monotonic()

    def check():
        if time.monotonic() - started >= 120:
            raise GuardTriggered("MiniLM run reached the 120-second encoding budget")
        guard.check()

    check()
    encoder = MiniLM(args.model_dir)
    train_features = encoder.encode([row.prompt for row in train], check)
    validation_features = encoder.encode([row.prompt for row in validation], check)
    train_labels = [row.incomplete for row in train]
    validation_labels = [row.incomplete for row in validation]
    classifier = LogisticRegression(C=10, class_weight="balanced", solver="liblinear",
                                    random_state=args.seed, max_iter=500)
    classifier.fit(train_features, train_labels)
    validation_probabilities = classifier.predict_proba(validation_features)[:, 1]
    threshold = choose_threshold(validation_labels, validation_probabilities)

    # Fit and threshold are fixed before any evaluation corpus is read.
    predictions = {}
    for name, path in (("holdout", args.phase2 / "holdout.jsonl"),
                       ("independent", args.independent)):
        cases = read_cases(path)
        if any(normalize(prompt) in training_prompts for _, prompt in cases):
            raise ValueError(f"{name} contains prompts seen in the Phase 2 training corpus")
        embeddings = encoder.encode([prompt for _, prompt in cases], check)
        probabilities = classifier.predict_proba(embeddings)[:, 1]
        predictions[name] = prediction_rows(cases, probabilities, threshold)
    check()

    args.output.mkdir(parents=True, exist_ok=False)
    manifest = dict(
        model=MODEL_ID, revision=MODEL_REVISION, files=MODEL_FILES, max_tokens=MAX_TOKENS,
        threads=1, seed=args.seed, source=source, requested_sample_size=args.sample_size,
        train_ids=[row.id for row in train], validation_ids=[row.id for row in validation],
        train_positive=sum(train_labels), validation_positive=sum(validation_labels),
        threshold=threshold, validation_confusion=confusion(validation_labels, validation_probabilities, threshold),
        weights=classifier.coef_[0].tolist(), intercept=classifier.intercept_[0].item(),
        encoder_seconds=round(time.monotonic() - started, 3),
        versions=dict(numpy=np.__version__, onnxruntime=onnxruntime.__version__,
                      sklearn=sklearn.__version__, tokenizers=tokenizers.__version__),
    )
    (args.output / "classifier.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    for name, rows in predictions.items():
        (args.output / f"{name}.predictions.jsonl").write_text(
            "".join(json.dumps(row, allow_nan=False) + "\n" for row in rows), encoding="utf-8")
    print(f"Fit {len(train)} rows, validated on {len(validation)} rows, threshold {threshold:.2f}")
    print(f"Validation confusion: {manifest['validation_confusion']}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--phase2", type=Path, default=EXPANDED / "phase2")
    parser.add_argument("--independent", type=Path, default=EXPANDED / "independent/cases.jsonl")
    parser.add_argument("--model-dir", type=Path, default=EXPANDED / "phase3/model")
    parser.add_argument("--output", type=Path, default=EXPANDED / "phase3/minilm")
    parser.add_argument("--sample-size", type=int, default=2000)
    parser.add_argument("--seed", type=int, default=SEED)
    args = parser.parse_args()
    if args.output.exists():
        parser.error(f"output already exists: {args.output}")
    try:
        run(args)
    except GuardTriggered as error:
        sys.exit(str(error))


if __name__ == "__main__":
    main()
