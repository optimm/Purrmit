#!/usr/bin/env python3
"""Compare a five-field head on frozen MiniLM and a tuned final block."""

from __future__ import annotations

import argparse
from collections import Counter, defaultdict
from dataclasses import dataclass
import hashlib
import json
import math
import os
from pathlib import Path
import random
import time

from training_guard import GuardTriggered, TrainingGuard
from verify_expanded import normalize

FIELDS = ("agent", "alias", "action", "attempts", "minutes")
CLASSES = ("present", "missing", "conflicting")
MODEL_ID = "sentence-transformers/all-MiniLM-L6-v2"
MODEL_REVISION = "1110a243fdf4706b3f48f1d95db1a4f5529b4d41"
MODEL_FILES = {
    "config.json": "953f9c0d463486b10a6871cc2fd59f223b2c70184f49815e7efbcab5d8908b41",
    "model.safetensors": "53aa51172d142c89d9012cce15ae4d6cc0ca6895895114379cacb4fab128d9db",
    "tokenizer.json": "be50c3628f2bf5bb5e3a7f17b1f74611b2561a3a27eeab05e5aa30f411572037",
}
HEAD_LR = 0.02
BLOCK_LR = 0.00003
MAX_TOKENS = 256
BATCH_SIZE = 16


@dataclass(frozen=True)
class Example:
    id: str
    prompt: str
    labels: tuple[int, ...] = ()
    group: str = ""
    pair_id: str | None = None


def sha256(value):
    return hashlib.sha256(value).hexdigest()


def prompt_key(prompt):
    return sha256(normalize(prompt).encode("utf-8"))


def read_examples(raw, *, labeled):
    examples = []
    ids = set()
    for line in raw.splitlines():
        row = json.loads(line)
        case_id, prompt = row["id"], row["prompt"]
        if not isinstance(case_id, str) or not case_id or case_id in ids:
            raise ValueError(f"invalid or duplicate example ID {case_id!r}")
        if not isinstance(prompt, str) or not normalize(prompt):
            raise ValueError(f"invalid prompt for {case_id}")
        ids.add(case_id)
        if not labeled:
            examples.append(Example(case_id, prompt))
            continue
        labels = row["labels"]
        group, pair = row["group"], row["pair_id"]
        if not isinstance(labels, dict) or set(labels) != set(FIELDS):
            raise ValueError(f"invalid label fields for {case_id}")
        if not isinstance(group, str) or not group or (pair is not None and (not isinstance(pair, str) or not pair)):
            raise ValueError(f"invalid group or pair for {case_id}")
        try:
            encoded = tuple(-100 if labels[field] is None else CLASSES.index(labels[field]) for field in FIELDS)
        except ValueError as error:
            raise ValueError(f"invalid label class for {case_id}") from error
        if all(value == -100 for value in encoded):
            raise ValueError(f"no supervised fields for {case_id}")
        examples.append(Example(case_id, prompt, encoded, group, pair))
    if not examples:
        raise ValueError("empty example file")
    return examples


def stratified_split(examples, sample_size, seed):
    units, groups = defaultdict(list), defaultdict(list)
    for example in examples:
        key = ("row", example.id) if example.pair_id is None else ("pair", example.pair_id)
        units[key].append(example)
    for (kind, identifier), members in sorted(units.items()):
        if kind == "pair" and (len(members) != 2 or members[0].group != members[1].group):
            raise ValueError(f"invalid matched pair {identifier}")
        groups[members[0].group, len(members)].append(members)

    train, validation = [], []
    rng = random.Random(seed)
    sample_size = min(sample_size, len(examples))
    for key, members in sorted(groups.items()):
        rng.shuffle(members)
        count = len(members) * sample_size // len(examples)
        if count < 2:
            raise ValueError(f"sample size cannot populate both splits for {key[0]}")
        bound = max(1, count // 5)
        validation.extend(row for unit in members[:bound] for row in unit)
        train.extend(row for unit in members[bound:count] for row in unit)
    if {prompt_key(row.prompt) for row in train} & {prompt_key(row.prompt) for row in validation}:
        raise ValueError("training and validation share a normalized prompt")
    return train, validation


def label_counts(examples):
    counts = [Counter(column) for column in zip(*(row.labels for row in examples), strict=True)]
    return {field: {label: counts[index][code] for code, label in enumerate(CLASSES)}
            for index, field in enumerate(FIELDS)}


def require_class_support(examples, split):
    counts = label_counts(examples)
    for field, by_class in counts.items():
        if 0 in by_class.values():
            raise ValueError(f"{split} is missing class support for {field}: {by_class}")
    return counts


def configure_runtime():
    for key in ("OMP_NUM_THREADS", "MKL_NUM_THREADS", "OPENBLAS_NUM_THREADS", "VECLIB_MAXIMUM_THREADS"):
        os.environ[key] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"
    import torch

    torch.set_num_threads(1)
    torch.set_num_interop_threads(1)
    return torch


class MiniLM:
    def __init__(self, directory, torch):
        from transformers import AutoTokenizer, BertModel

        for name, expected in MODEL_FILES.items():
            with (directory / name).open("rb") as stream:
                actual = hashlib.file_digest(stream, "sha256").hexdigest()
            if actual != expected:
                raise ValueError(f"unexpected MiniLM digest for {name}")
        self.torch = torch
        self.tokenizer = AutoTokenizer.from_pretrained(directory, local_files_only=True)
        self.prefix = BertModel.from_pretrained(
            directory, local_files_only=True, use_safetensors=True, add_pooling_layer=False,
        ).requires_grad_(False).eval()
        self.final_block = self.prefix.encoder.layer.pop(-1)

    def encode_prefix(self, examples, check):
        encoded = self.tokenizer([row.prompt for row in examples], truncation=True, max_length=MAX_TOKENS)
        lengths = list(map(len, encoded["input_ids"]))
        order = sorted(range(len(examples)), key=lengths.__getitem__)
        states = [None] * len(examples)
        with self.torch.no_grad():
            for start in range(0, len(order), BATCH_SIZE):
                check()
                indices = order[start:start + BATCH_SIZE]
                inputs = self.tokenizer.pad(
                    [{key: values[index] for key, values in encoded.items()} for index in indices],
                    return_tensors="pt",
                )
                hidden = self.prefix(**inputs).last_hidden_state
                for row, index in zip(hidden, indices, strict=True):
                    states[index] = row[:lengths[index]].clone()
        return states

    def pooled(self, block, states):
        torch = self.torch
        hidden = torch.nn.utils.rnn.pad_sequence(states, batch_first=True)
        lengths = torch.tensor([len(state) for state in states])
        mask = torch.arange(hidden.shape[1])[None, :] < lengths[:, None]
        attention_mask = torch.zeros_like(mask, dtype=hidden.dtype).masked_fill(~mask, torch.finfo(hidden.dtype).min)
        result = block(hidden, attention_mask=attention_mask[:, None, None, :])[0]
        mean = (result * mask[:, :, None]).sum(dim=1) / lengths[:, None]
        return torch.nn.functional.normalize(mean, dim=1)

    def head(self):
        return self.torch.nn.Linear(self.prefix.config.hidden_size, len(FIELDS) * len(CLASSES))

    def logits(self, head, pooled):
        return head(pooled).reshape(-1, len(FIELDS), len(CLASSES))


def batches(states, order=None):
    if order is None:
        order = sorted(range(len(states)), key=lambda index: len(states[index]))
    for start in range(0, len(order), BATCH_SIZE):
        yield order[start:start + BATCH_SIZE]


def validate(model, block, head, states, rows, check):
    block.eval()
    head.eval()
    predictions = classify(model, block, head, states, check)
    correct, counts = defaultdict(Counter), label_counts(rows)
    for row, guessed in zip(rows, predictions, strict=True):
        for field, label, prediction in zip(FIELDS, row.labels, guessed, strict=True):
            if label == prediction:
                correct[field][CLASSES[label]] += 1
    recall = {field: {label: correct[field][label] / total for label, total in by_class.items()}
              for field, by_class in counts.items()}
    return {"macro_recall": sum(sum(values.values()) for values in recall.values()) / (len(FIELDS) * len(CLASSES)),
            "recall": recall}


def classify(model, block, head, states, check):
    result = [None] * len(states)
    with model.torch.no_grad():
        for locations in batches(states):
            check()
            logits = model.logits(head, model.pooled(block, [states[index] for index in locations]))
            for index, classes in zip(locations, logits.argmax(dim=-1).tolist(), strict=True):
                result[index] = classes
    return result


def train(model, output, train_rows, validation_rows, counts, seed, epochs, check):
    from copy import deepcopy
    from safetensors.torch import save_file

    torch = model.torch
    train_states = model.encode_prefix(train_rows, check)
    validation_states = model.encode_prefix(validation_rows, check)
    targets = torch.tensor([row.labels for row in train_rows])
    frequencies = torch.tensor([[counts[field][label] for label in CLASSES] for field in FIELDS]).float()
    weights = frequencies.sum(dim=1, keepdim=True) / (len(CLASSES) * frequencies)
    torch.manual_seed(seed)
    initial_head = model.head()
    results = {}
    for name in ("frozen", "tuned"):
        head = deepcopy(initial_head)
        block = deepcopy(model.final_block).requires_grad_(name == "tuned")
        parameters = [{"params": head.parameters(), "lr": HEAD_LR}]
        if name == "tuned":
            parameters.append({"params": block.parameters(), "lr": BLOCK_LR})
        else:
            frozen = torch.empty(len(train_rows), model.prefix.config.hidden_size)
            with torch.no_grad():
                for locations in batches(train_states):
                    check()
                    frozen[locations] = model.pooled(block, [train_states[index] for index in locations])
        optimizer = torch.optim.AdamW(parameters)
        rng = random.Random(seed)
        for _ in range(epochs):
            head.train()
            block.train(name == "tuned")
            order = list(range(len(train_rows)))
            rng.shuffle(order)
            for locations in batches(train_states, order):
                check()
                optimizer.zero_grad(set_to_none=True)
                features = (frozen[locations] if name == "frozen"
                            else model.pooled(block, [train_states[index] for index in locations]))
                logits = model.logits(head, features)
                label = targets[locations]
                loss = torch.nn.functional.cross_entropy(logits.transpose(1, 2), label, reduction="none")
                example_weights = weights.gather(1, label.clamp_min(0).T).T * (label >= 0)
                (loss * example_weights).sum().div(example_weights.sum()).backward()
                optimizer.step()
        results[name] = validate(model, block, head, validation_states, validation_rows, check)
        state = {f"head.{key}": value for key, value in head.state_dict().items()}
        if name == "tuned":
            if not any(not torch.equal(value, model.final_block.state_dict()[key])
                       for key, value in block.state_dict().items()):
                raise ValueError("fine-tuning failed to update the final block")
            state.update({f"block.{key}": value for key, value in block.state_dict().items()})
        save_file(state, output / f"{name}.safetensors")
    return results


def fit(args, check, started):
    raw = args.input.read_bytes()
    rows = read_examples(raw, labeled=True)
    train_rows, validation_rows = stratified_split(rows, args.sample_size, args.seed)
    train_counts = require_class_support(train_rows, "training")
    validation_counts = require_class_support(validation_rows, "validation")
    print(f"Training on {len(train_rows)} examples and validating on {len(validation_rows)}", flush=True)
    model = MiniLM(args.model, configure_runtime())
    results = train(model, args.output, train_rows, validation_rows, train_counts, args.seed, args.epochs, check)
    check()
    return {
        "model": MODEL_ID, "revision": MODEL_REVISION, "model_files": MODEL_FILES,
        "train_file_sha256": sha256(raw), "seed": args.seed, "epochs": args.epochs,
        "sample_size": args.sample_size, "batch_size": BATCH_SIZE, "max_tokens": MAX_TOKENS,
        "head_learning_rate": HEAD_LR, "block_learning_rate": BLOCK_LR, "class_weights": "inverse_frequency",
        "tuned_encoder_layers": [5], "training_label_counts": train_counts,
        "validation_label_counts": validation_counts, "validation": results,
        "train_ids": [row.id for row in train_rows], "validation_ids": [row.id for row in validation_rows],
        "training_prompt_keys": sorted({prompt_key(row.prompt) for row in rows}),
        "checkpoints": {name: sha256((args.output / f"{name}.safetensors").read_bytes())
                        for name in ("frozen", "tuned")},
        "wall_seconds": round(time.monotonic() - started, 3),
    }


def predict(args, check):
    report = json.loads((args.output / "training.json").read_text(encoding="utf-8"))
    rows = read_examples(args.input.read_bytes(), labeled=False)
    if {prompt_key(row.prompt) for row in rows} & set(report["training_prompt_keys"]):
        raise ValueError("evaluation and training corpus share a normalized prompt")
    model = MiniLM(args.model, configure_runtime())
    from safetensors.torch import load

    states = model.encode_prefix(rows, check)
    for name in ("frozen", "tuned"):
        raw = (args.output / f"{name}.safetensors").read_bytes()
        if sha256(raw) != report["checkpoints"][name]:
            raise ValueError(f"checkpoint changed for {name}")
        saved = load(raw)
        head = model.head().eval()
        head.load_state_dict({key.removeprefix("head."): value for key, value in saved.items() if key.startswith("head.")})
        block = model.final_block.eval()
        if name == "tuned":
            block.load_state_dict({key.removeprefix("block."): value for key, value in saved.items()
                                   if key.startswith("block.")})
        guesses = classify(model, block, head, states, check)
        with (args.output / f"{name}.jsonl").open("w", encoding="utf-8") as stream:
            for row, predicted in zip(rows, guesses, strict=True):
                result = {"id": row.id, "prompt_sha256": sha256(row.prompt.encode("utf-8")),
                          "predicted": dict(zip(FIELDS, (CLASSES[code] for code in predicted), strict=True))}
                stream.write(json.dumps(result) + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("fit", "predict"))
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--model", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--sample-size", type=int, default=1600)
    parser.add_argument("--epochs", type=int, default=2)
    parser.add_argument("--seed", type=int, default=4927)
    parser.add_argument("--max-seconds", type=float, default=150)
    parser.add_argument("--allow-battery", action="store_true")
    args = parser.parse_args()
    if min(args.sample_size, args.epochs) <= 0 or not (math.isfinite(args.max_seconds) and 0 < args.max_seconds <= 180):
        parser.error("sample size, epochs and time must be positive, and time must be at most 180 seconds")
    args.output.mkdir(parents=True, exist_ok=True)
    started = time.monotonic()
    guard = TrainingGuard(allow_battery=args.allow_battery, min_battery_percent=35, max_battery_minutes=3)

    def check():
        guard.check()
        if time.monotonic() - started >= args.max_seconds:
            raise GuardTriggered("model runtime limit reached")

    try:
        check()
        if args.mode == "fit":
            results = fit(args, check, started)
            (args.output / "training.json").write_text(json.dumps(results, indent=2) + "\n", encoding="utf-8")
            print(json.dumps(results["validation"], indent=2))
        else:
            predict(args, check)
    except GuardTriggered as error:
        parser.exit(1, f"Stopped: {error}\n")


if __name__ == "__main__":
    main()
