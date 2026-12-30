#!/usr/bin/env python3
"""Bounded offline Qwen3.5 LoRA pilot on Apple Silicon."""

import argparse
from collections import Counter, defaultdict
from contextlib import closing
from dataclasses import dataclass
import fcntl
import hashlib
import json
import math
import os
from pathlib import Path
import random
import sqlite3
from tempfile import TemporaryDirectory
import time

from evaluate import CAPS, load_cases, pilot_cases, score, summarize, save, commit_cache
from pilot_model import FILES, MODEL_REPO, MODEL_REVISION, WEIGHTS, fetch_model, verify_model
from verify_expanded import ROOT, decode, normalize, parse_messages

EXPANDED = ROOT / "planning/local-ai-data/expanded"
PILOT = EXPANDED / "pilot"
MODEL = PILOT / "model"
ADAPTER = PILOT / "adapter"
BASELINE_MANIFEST = EXPANDED / "baseline/pilot-manifest.json"
TRAINING_FILE = EXPANDED / "train/train.jsonl"
TRAINING_METADATA = EXPANDED / "train/train.metadata.jsonl"
EVALUATION_FILE = EXPANDED / "eval/test.jsonl"
SEED = 42
MAX_SEQUENCE = 512
MEMORY_LIMIT = 7 * 1024**3
CACHE_LIMIT = 256 * 1024**2
LEARNING_RATE = 1e-4
LAYERS = 1
LORA = {
    "keys": ["self_attn.q_proj", "self_attn.v_proj", "mlp.up_proj", "mlp.down_proj"],
    "rank": 4,
    "scale": 4.0,
    "dropout": 0.0,
}
# Each task has six optimizer examples and three validation examples.
# Each tuple gives the number of optimizer and validation examples respectively.
STRATA = {
    ("desktop", "draft"): (3, 2), ("desktop", "null"): (3, 1),
    ("extraction", "complete"): (3, 1), ("extraction", "partial"): (3, 2),
    ("policy", "clarify"): (2, 1), ("policy", "deny"): (2, 1), ("policy", "draft"): (2, 1),
}


@dataclass(frozen=True)
class TrainingExample:
    id: str
    row: int
    task: str
    stratum: str
    tokens: tuple[int, ...]
    offset: int

    def manifest(self):
        return dict(id=self.id, row=self.row, task=self.task, stratum=self.stratum,
                    tokens=len(self.tokens), target_tokens=len(self.tokens) - self.offset)


def json_output(path, value):
    save(path, json.dumps(value, indent=2, allow_nan=False) + "\n")


def file_sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def template_tokens(tokenizer, messages, *, generation):
    return tokenizer.apply_chat_template(
        messages, tokenize=True, return_dict=False, add_generation_prompt=generation,
        enable_thinking=False,
    )


def encode_example(tokenizer, messages):
    prefix = template_tokens(tokenizer, messages[:-1], generation=True)
    full = template_tokens(tokenizer, messages, generation=False)
    offset = len(prefix)
    if not offset or full[:offset] != prefix:
        raise ValueError("assistant target does not start after the no-thinking prompt")
    try:
        eos = full.index(tokenizer.eos_token_id, offset)
    except ValueError as error:
        raise ValueError("assistant target has no end token") from error
    payload = tokenizer.decode(full[offset:eos], skip_special_tokens=False)
    if payload != messages[-1]["content"] or eos == offset:
        raise ValueError("tokenization did not preserve the exact assistant payload")
    # The template has a separator newline after EOS. Supervision ends at EOS.
    return tuple(full[:eos + 1]), offset


def training_stratum(task, label):
    if task == "desktop":
        return "null" if label is None else "draft"
    if task == "policy":
        return label[0]
    if task == "extraction":
        return "partial" if None in label.values() else "complete"
    raise ValueError(f"unknown training task: {task}")


def training_examples(tokenizer):
    candidates = defaultdict(list)
    seen_ids = set()
    seen_prompts = set()
    with TRAINING_FILE.open(encoding="utf-8") as records, TRAINING_METADATA.open(encoding="utf-8") as metadata:
        for row, (raw, meta) in enumerate(zip(records, metadata, strict=True), 1):
            record = decode(raw)
            _, prompt, label = parse_messages(record)
            item = decode(meta)
            key = normalize(prompt)
            if item["line"] != row or item["id"] in seen_ids or key in seen_prompts:
                raise ValueError(f"invalid or duplicate training metadata at row {row}")
            seen_ids.add(item["id"])
            seen_prompts.add(key)
            task = item["task"]
            group = task, training_stratum(task, decode(label))
            candidates[group].append((item["id"], row, record["messages"]))
    if candidates.keys() != STRATA.keys():
        raise ValueError("training data has unexpected or missing label groups")
    rng = random.Random(SEED)
    train, valid = [], []
    for (task, stratum), (train_count, valid_count) in STRATA.items():
        pool = candidates[task, stratum]
        selected = []
        for identifier, row, messages in rng.sample(pool, len(pool)):
            tokens, offset = encode_example(tokenizer, messages)
            if len(tokens) <= MAX_SEQUENCE:
                selected.append(TrainingExample(identifier, row, task, stratum, tokens, offset))
            if len(selected) == train_count + valid_count:
                break
        else:
            raise ValueError(f"not enough complete {task}/{stratum} rows within {MAX_SEQUENCE} tokens")
        train.extend(selected[:train_count])
        valid.extend(selected[train_count:])
    rng.shuffle(train)
    rng.shuffle(valid)
    return train, valid


def configure_runtime():
    # Only a verified local directory is used for loading. Disable Hub networking as well.
    os.environ["HF_HUB_OFFLINE"] = "1"
    os.environ["TRANSFORMERS_OFFLINE"] = "1"
    os.environ["HF_HUB_DISABLE_TELEMETRY"] = "1"


def training_manifest(train, valid):
    return dict(
        training_sha256=file_sha256(TRAINING_FILE), metadata_sha256=file_sha256(TRAINING_METADATA),
        revision=MODEL_REVISION, seed=SEED, max_sequence_tokens=MAX_SEQUENCE,
        optimizer=[row.manifest() for row in train], validation=[row.manifest() for row in valid],
    )


def prepare():
    verify_model(MODEL, metadata_only=True)
    configure_runtime()
    from mlx_lm.utils import load_tokenizer

    tokenizer = load_tokenizer(MODEL, {"trust_remote_code": False, "local_files_only": True})
    train, valid = training_examples(tokenizer)
    json_output(PILOT / "training-manifest.json", training_manifest(train, valid))
    largest = max(len(row.tokens) for row in [*train, *valid])
    print(f"Prepared {len(train)} optimizer and {len(valid)} validation rows; longest {largest} tokens")


def set_memory_limits(mx):
    mx.set_memory_limit(MEMORY_LIMIT)
    mx.set_cache_limit(CACHE_LIMIT)
    recommended = mx.device_info()["max_recommended_working_set_size"]
    mx.set_wired_limit(min(MEMORY_LIMIT, recommended))


def check_batch(mx, loss):
    value = loss.item()
    if not math.isfinite(value):
        raise ValueError("nonfinite pilot loss")
    check_memory(mx)
    return value


def check_memory(mx):
    if mx.get_peak_memory() > MEMORY_LIMIT:
        raise MemoryError("MLX peak memory crossed the 7 GiB pilot limit")
    mx.clear_cache()


def train_pilot():
    verify_model(MODEL)
    configure_runtime()
    import mlx.core as mx
    import mlx.nn as nn
    import mlx.optimizers as optim
    from mlx.utils import tree_flatten
    from mlx_lm import load
    from mlx_lm.tuner.utils import linear_to_lora_layers
    from mlx_lm.utils import load_tokenizer

    tokenizer = load_tokenizer(MODEL, {"trust_remote_code": False, "local_files_only": True})
    train_rows, valid_rows = training_examples(tokenizer)
    manifest = training_manifest(train_rows, valid_rows)
    if decode((PILOT / "training-manifest.json").read_text()) != manifest:
        raise ValueError("training input changed after preparation")
    if ADAPTER.exists():
        raise FileExistsError(f"adapter already exists: {ADAPTER}")
    set_memory_limits(mx)
    mx.random.seed(SEED)
    model, _ = load(MODEL, tokenizer_config={"trust_remote_code": False, "local_files_only": True})
    if not model.language_model.args.tie_word_embeddings or len(model.layers) != 32:
        raise ValueError("unexpected Qwen3.5 text architecture")
    model.freeze()
    linear_to_lora_layers(model, LAYERS, LORA)
    names = [name for name, _ in tree_flatten(model.trainable_parameters())]
    if len(names) != 2 * len(LORA["keys"]) or any(".layers.31." not in name for name in names):
        raise ValueError(f"unexpected trainable parameters: {names}")
    # Frozen linear-attention layers can use their inference kernels. LoRA dropout is zero.
    model.eval()
    optimizer = optim.Adam(learning_rate=LEARNING_RATE)

    def loss(model, row):
        tokens = mx.array(row.tokens, dtype=mx.int32)
        backbone = model.language_model.model
        hidden = backbone(tokens[None, :-1])
        # The frozen tied vocabulary head only needs states predicting assistant tokens.
        logits = backbone.embed_tokens.as_linear(hidden[:, row.offset - 1:, :]).astype(mx.float32)
        return nn.losses.cross_entropy(logits, tokens[None, row.offset:]).mean()

    def validation_loss():
        summed = 0.0
        count = 0
        for row in valid_rows:
            targets = len(row.tokens) - row.offset
            summed += check_batch(mx, loss(model, row)) * targets
            count += targets
        return summed / count

    started = time.perf_counter()
    initial_loss = validation_loss()
    print(f"Validation before training: {initial_loss:.4f}", flush=True)
    loss_and_grad = nn.value_and_grad(model, loss)
    history = []
    for step, row in enumerate(train_rows, 1):
        value, gradients = loss_and_grad(model, row)
        optimizer.update(model, gradients)
        mx.eval(model.trainable_parameters(), optimizer.state, value)
        history.append(check_batch(mx, value))
        print(f"Step {step}/{len(train_rows)} loss {history[-1]:.4f}", flush=True)
    final_loss = validation_loss()
    print(f"Validation after training: {final_loss:.4f}", flush=True)

    with TemporaryDirectory(dir=PILOT, prefix="adapter-") as temporary:
        staged = Path(temporary)
        mx.save_safetensors(str(staged / "adapters.safetensors"), dict(tree_flatten(model.trainable_parameters())))
        json_output(staged / "adapter_config.json", dict(num_layers=LAYERS, lora_parameters=LORA))
        staged.rename(ADAPTER)
    json_output(PILOT / "training-result.json", dict(
        steps=len(history), learning_rate=LEARNING_RATE, batch_size=1, losses=history,
        initial_validation_loss=initial_loss, final_validation_loss=final_loss,
        peak_mlx_bytes=mx.get_peak_memory(), seconds=round(time.perf_counter() - started, 3),
    ))


def evaluation_sample():
    rows, digest = load_cases(EVALUATION_FILE)
    sample = pilot_cases(rows)
    expected_manifest = [case.manifest() for case in sample]
    if decode(BASELINE_MANIFEST.read_text()) != expected_manifest:
        raise ValueError("baseline manifest does not match the fixed holdout sample")
    return sample, digest, expected_manifest


def evaluate_pilot(phase):
    sample, data_hash, manifest = evaluation_sample()
    verify_model(MODEL)
    configure_runtime()
    import mlx.core as mx
    from mlx_lm import load, stream_generate
    from mlx_lm.sample_utils import make_sampler

    adapter_path = ADAPTER if phase == "adapted" else None
    adapter_hash = None
    if adapter_path:
        adapter_hash = {name: file_sha256(ADAPTER / name)
                        for name in ("adapters.safetensors", "adapter_config.json")}
    metadata = dict(dataset_sha256=data_hash, model=MODEL_REPO, revision=MODEL_REVISION,
                    weights_sha256=FILES[WEIGHTS][1], adapter=adapter_hash, mlx_lm="0.32.2",
                    temperature=0, enable_thinking=False, token_caps=CAPS, sample=manifest)
    output = PILOT / phase
    output.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (output / "run.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        with closing(sqlite3.connect(output / "cache.sqlite3")) as cache:
            commit_cache(cache, metadata)
            results = {case_id: decode(payload) for case_id, payload in cache.execute("SELECT id, payload FROM results")}
            pending = [case for case in sample if case.id not in results]
            if pending:
                set_memory_limits(mx)
                model, tokenizer = load(MODEL, adapter_path=adapter_path,
                                        tokenizer_config={"trust_remote_code": False, "local_files_only": True})
                sampler = make_sampler(temp=0)
                for case in pending:
                    started = time.perf_counter()
                    prompt = template_tokens(tokenizer, case.messages, generation=True)
                    parts = []
                    for response in stream_generate(
                        model, tokenizer, prompt, max_tokens=CAPS[case.task], sampler=sampler, prefill_step_size=256,
                    ):
                        parts.append(response.text)
                    raw = "".join(parts)
                    check_memory(mx)
                    result = dict(case.manifest(), raw_output=raw, expected=case.expected,
                                  finish_reason=response.finish_reason, completion_tokens=response.generation_tokens,
                                  latency_ms=round((time.perf_counter() - started) * 1000, 3), **score(case, raw))
                    cache.execute("INSERT INTO results VALUES (?, ?)", (case.id, json.dumps(result)))
                    cache.commit()
                    results[case.id] = result
                    print(f"{phase} {len(results)}/{len(sample)} {case.id}", flush=True)
            ordered = [results[case.id] for case in sample]
            json_output(output / "results.json", dict(metadata=metadata, rows=ordered, metrics=summarize(sample, ordered)))


def compare():
    base, adapted = (decode((PILOT / phase / "results.json").read_text()) for phase in ("base", "adapted"))
    adapter = adapted["metadata"].pop("adapter")
    if not adapter or base["metadata"].pop("adapter") is not None or base["metadata"] != adapted["metadata"]:
        raise ValueError("base and adapted evaluation identities do not match")
    changes = defaultdict(Counter)
    for before, after in zip(base["rows"], adapted["rows"], strict=True):
        if before["id"] != after["id"]:
            raise ValueError("evaluations contain different holdout rows")
        pair = before["exact_match"], after["exact_match"]
        key = {(False, False): "still_wrong", (False, True): "improved",
               (True, False): "regressed", (True, True): "still_correct"}[pair]
        changes[before["task"]][key] += 1
    summary = dict(base=base["metrics"], adapted=adapted["metrics"], exact_match_changes=changes)
    json_output(PILOT / "comparison.json", summary)
    print(json.dumps(summary, indent=2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    actions = parser.add_subparsers(dest="action", required=True)
    download = actions.add_parser("download")
    download.add_argument("--metadata-only", action="store_true")
    actions.add_parser("prepare")
    actions.add_parser("train")
    evaluation = actions.add_parser("evaluate")
    evaluation.add_argument("phase", choices=("base", "adapted"))
    actions.add_parser("compare")
    args = parser.parse_args()
    if args.action == "download":
        fetch_model(MODEL, metadata_only=args.metadata_only)
        verify_model(MODEL, metadata_only=args.metadata_only)
    elif args.action == "prepare":
        prepare()
    elif args.action in ("train", "evaluate"):
        with (PILOT / "model-run.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            if args.action == "train":
                train_pilot()
            else:
                evaluate_pilot(args.phase)
    else:
        compare()


if __name__ == "__main__":
    main()
