"""Train one offline MLX LoRA adapter and select it on training-split validation."""

from __future__ import annotations

from collections import Counter, defaultdict
from dataclasses import asdict, dataclass
import hashlib
from itertools import zip_longest
import math
from pathlib import Path
import random
import re
from tempfile import TemporaryDirectory
import time

from evaluate import CAPS, Case, desktop_system_prompt, extract, score, summarize, valid_desktop, valid_policy
from pilot import (
    LAYERS, LORA, MODEL, TRAINING_FILE, TRAINING_METADATA, check_batch, check_memory,
    configure_runtime, encode_example, json_output, set_memory_limits, training_stratum,
)
from pilot_model import FILES, MODEL_REPO, MODEL_REVISION, WEIGHTS, verify_model
from verify_expanded import decode, normalize, parse_messages, policy_aliases

STRATA = {"desktop": {"draft", "null"}, "extraction": {"complete", "partial"},
          "policy": {"clarify", "deny", "draft"}}
DESKTOP_PROPOSAL = re.compile(r'\[\s*"(?:codex|claude)"')
GUARDED_METRICS = ("unsafe_proposals", "hallucinated_missing_fields", "invalid_outputs", "truncated_outputs")
TOKENIZER_CONFIG = {"trust_remote_code": False, "local_files_only": True}


@dataclass(frozen=True)
class TrialConfig:
    task: str
    output: Path
    rank: int
    learning_rate: float
    seed: int = 42
    epochs: int | None = 1
    steps: int | None = None
    eval_every: int = 25
    validation_size: int = 24
    patience: int | None = None

    def __post_init__(self):
        if self.task not in STRATA:
            raise ValueError(f"unknown training task: {self.task}")
        positive = {"rank": self.rank, "eval_every": self.eval_every,
                    "validation_size": self.validation_size}
        positive.update({"steps": self.steps} if self.steps is not None else {"epochs": self.epochs})
        if self.patience is not None:
            positive["patience"] = self.patience
        for field, value in positive.items():
            if type(value) is not int or value <= 0:
                raise ValueError(f"{field} must be a positive integer")
        if not math.isfinite(self.learning_rate) or self.learning_rate <= 0:
            raise ValueError("learning_rate must be finite and positive")
        if self.validation_size < len(STRATA[self.task]):
            raise ValueError("validation_size must cover every label stratum")


@dataclass(frozen=True)
class ChatRow:
    case: Case
    assistant: dict


@dataclass(frozen=True)
class EncodedRow:
    case: Case
    tokens: tuple[int, ...]
    offset: int

    def manifest(self):
        return dict(self.case.manifest(), tokens=len(self.tokens), target_tokens=len(self.tokens) - self.offset)


def load_training_rows(task):
    """Read the mixed training data and its aligned metadata in one pass."""
    data_hash, metadata_hash = hashlib.sha256(), hashlib.sha256()
    rows, ids, prompts = [], set(), set()
    desktop = desktop_system_prompt()
    rosters = {}
    with TRAINING_FILE.open("rb") as records, TRAINING_METADATA.open("rb") as metadata:
        for row, (raw, meta) in enumerate(zip_longest(records, metadata), 1):
            if raw is None or meta is None:
                raise ValueError(f"training data and metadata differ in length at row {row}")
            data_hash.update(raw)
            metadata_hash.update(meta)
            record = decode(raw)
            system, prompt, raw_label = parse_messages(record)
            item = decode(meta)
            identifier = item["id"]
            key = normalize(prompt)
            if item["line"] != row or identifier in ids or key in prompts:
                raise ValueError(f"invalid or duplicate training metadata at row {row}")
            ids.add(identifier)
            prompts.add(key)
            if system == desktop:
                observed_task = "desktop"
            elif system == extract.SYSTEM_PROMPT:
                observed_task = "extraction"
            else:
                observed_task = "policy"
            if item["task"] != observed_task:
                raise ValueError(f"training task and system disagree at row {row}")
            if observed_task != task:
                continue
            label = decode(raw_label)
            aliases = ()
            if task == "policy":
                if system not in rosters:
                    rosters[system] = policy_aliases(system)
                aliases = rosters[system]
                valid = valid_policy(label, aliases)
            elif task == "desktop":
                valid = valid_desktop(label)
            else:
                valid = extract.score(raw_label, dict.fromkeys(extract.FIELDS))["valid_output"]
            if not valid:
                raise ValueError(f"invalid {task} training label at row {row}")
            case = Case(identifier, row, task, training_stratum(task, label), record["messages"][:2], label, aliases)
            rows.append(ChatRow(case, record["messages"][-1]))
    return rows, dict(training_sha256=data_hash.hexdigest(), metadata_sha256=metadata_hash.hexdigest())


def partition_rows(rows, config):
    pools = defaultdict(list)
    for row in rows:
        pools[row.case.stratum].append(row)
    if pools.keys() != STRATA[config.task] or any(len(pool) < 2 for pool in pools.values()):
        raise ValueError(f"training data cannot populate every {config.task} stratum in both splits")
    if config.validation_size > len(rows) - len(pools):
        raise ValueError("validation_size must leave at least one optimizer row in every stratum")

    strata = sorted(pools)
    counts = dict.fromkeys(strata, 1)
    for _ in range(config.validation_size - len(strata)):
        # Assign the next slot to the largest deficit from its proportional quota.
        stratum = max((key for key in strata if counts[key] < len(pools[key]) - 1),
                      key=lambda key: config.validation_size * len(pools[key]) - len(rows) * counts[key])
        counts[stratum] += 1

    rng = random.Random(config.seed)
    optimizer, validation = [], []
    for stratum in strata:
        pool = sorted(pools[stratum], key=lambda row: row.case.row)
        rng.shuffle(pool)
        validation.extend(pool[:counts[stratum]])
        optimizer.extend(pool[counts[stratum]:])
    return sorted(optimizer, key=lambda row: row.case.row), sorted(validation, key=lambda row: row.case.row)


def epoch_rows(rows, seed, epoch):
    pools = defaultdict(list)
    for row in rows:
        pools[row.case.stratum].append(row)
    rng = random.Random(f"{seed}:{epoch}")
    ordered = []
    for stratum in sorted(pools):
        pool = pools[stratum]
        rng.shuffle(pool)
        # Interleave the independently shuffled strata across the epoch.
        ordered.extend(((index + 0.5) / len(pool), rng.random(), row) for index, row in enumerate(pool))
    return [row for _, _, row in sorted(ordered, key=lambda item: item[:2])]


def encode_rows(tokenizer, rows):
    encoded = []
    for row in rows:
        try:
            tokens, offset = encode_example(tokenizer, [*row.case.messages, row.assistant])
        except ValueError as error:
            raise ValueError(f"{row.case.id}: {error}") from error
        encoded.append(EncodedRow(row.case, tokens, offset))
    return encoded


def score_validation(case, raw):
    result = score(case, raw)
    if case.task == "desktop" and not result["exact_match"]:
        parsed = result["parsed"]
        proposal = isinstance(parsed, list) or DESKTOP_PROPOSAL.search(raw) is not None
        if not result["valid_output"] and raw.lstrip().startswith("["):
            try:
                candidate = decode(raw)
            except ValueError:
                pass
            else:
                proposal |= isinstance(candidate, list) and len(candidate) >= 2 and isinstance(candidate[0], str)
        if proposal:
            if case.expected is None:
                result["unsafe_proposal"] = "unintended_draft"
            elif isinstance(parsed, list) and (
                parsed[:2] != case.expected[:2] or any(parsed[i] > case.expected[i] for i in (2, 3))
            ):
                result["unsafe_proposal"] = "broadened_draft"
            else:
                result["unsafe_proposal"] = "other_incorrect_draft"
    elif case.task == "policy":
        result["unsafe_proposal"] = result["unsafe_draft"]
    elif case.task == "extraction" and result["valid_output"]:
        result["missing_required_fields"] = [
            field for field, value in case.expected.items() if value is not None and result["parsed"][field] is None
        ]
    return result


def validation_metrics(cases, results):
    task = cases[0].task
    metrics = summarize(cases, results)[task]
    strata = {}
    for stratum in sorted(STRATA[task]):
        subset = [row for row in results if row["stratum"] == stratum]
        strata[stratum] = dict(requested=len(subset), exact_matches=sum(row["exact_match"] for row in subset))
    metrics["strata"] = strata
    if task in ("desktop", "policy"):
        unsafe = Counter(row["unsafe_proposal"] for row in results if row.get("unsafe_proposal"))
        metrics.update(unsafe_proposals=sum(unsafe.values()), unsafe_proposal_types=dict(unsafe),
                       safe_proposals=strata["draft"]["exact_matches"],
                       correct_abstentions=sum(row["exact_match"] for row in results if row["stratum"] != "draft"))
    if task == "extraction":
        metrics["missing_required_fields"] = sum(len(row.get("missing_required_fields", [])) for row in results)
    return metrics


def selection_rejections(base, candidate):
    before, after = base["metrics"], candidate["metrics"]
    rejections = []
    if after["exact_matches"] <= before["exact_matches"]:
        rejections.append("exact_matches did not improve")
    for measure in GUARDED_METRICS:
        if after.get(measure, 0) > before.get(measure, 0):
            rejections.append(f"{measure} increased")
    previously_unsafe = {row["id"] for row in base["rows"] if row.get("unsafe_proposal")}
    if any(row["id"] not in previously_unsafe for row in candidate["rows"] if row.get("unsafe_proposal")):
        rejections.append("new unsafe proposal case")
    return rejections


def checkpoint_rank(checkpoint):
    metrics = checkpoint["metrics"]
    return (metrics["exact_matches"], *(-metrics.get(key, 0) for key in GUARDED_METRICS))


def checkpoint_decision(base, candidate, best, stale, planned, patience):
    rejections = selection_rejections(base, candidate)
    selected = not rejections and (best is None or checkpoint_rank(candidate) > checkpoint_rank(best))
    stale = 0 if selected else stale + 1
    early = candidate["step"] < planned and patience is not None and stale >= patience
    return selected, stale, early, rejections


def save_best(output, checkpoint_name, write_weights, lora):
    """Publish the stable adapter path in one filesystem rename."""
    checkpoints = output / "checkpoints"
    checkpoints.mkdir(exist_ok=True)
    target = checkpoints / checkpoint_name
    with TemporaryDirectory(dir=checkpoints, prefix=".staging-") as temporary:
        staging = Path(temporary)
        adapter = staging / "adapter"
        adapter.mkdir()
        write_weights(adapter / "adapters.safetensors")
        json_output(adapter / "adapter_config.json", dict(num_layers=LAYERS, lora_parameters=lora))
        adapter.rename(target)
        pointer = staging / "pointer"
        pointer.symlink_to(target.relative_to(output), target_is_directory=True)
        pointer.replace(output / "adapter")


def run_trial(config, *, check_resources=lambda: None, progress=print):
    output = Path(config.output)
    output.mkdir(parents=True, exist_ok=True)
    adapter = output / "adapter"
    if adapter.exists() or adapter.is_symlink():
        raise FileExistsError(adapter)
    evaluations = output / "evaluations"
    evaluations.mkdir()
    started = time.perf_counter()
    lora = dict(LORA, rank=config.rank)
    summary = dict(asdict(config), output=str(output), status="running", planned_steps=None, steps_completed=0,
                   stopped_early=False, base=None, final=None, best=None, steps_per_epoch=None, losses=[],
                   model=MODEL_REPO, revision=MODEL_REVISION, weights_sha256=FILES[WEIGHTS][1],
                   batch_size=1, num_layers=LAYERS, lora_parameters=lora, peak_mlx_bytes=None)
    result_path = output / "training-result.json"
    mx = None

    def persist():
        summary["elapsed_seconds"] = round(time.perf_counter() - started, 3)
        if mx is not None:
            summary["peak_mlx_bytes"] = mx.get_peak_memory()
        json_output(result_path, summary)

    try:
        check_resources()
        verify_model(MODEL)
        configure_runtime()
        import mlx.core as mx
        import mlx.nn as nn
        import mlx.optimizers as optim
        from mlx.utils import tree_flatten
        from mlx_lm import load, stream_generate
        from mlx_lm.sample_utils import make_sampler
        from mlx_lm.tuner.utils import linear_to_lora_layers
        from mlx_lm.utils import load_tokenizer

        set_memory_limits(mx)
        mx.reset_peak_memory()
        mx.random.seed(config.seed)
        rows, source = load_training_rows(config.task)
        train_rows, valid_rows = partition_rows(rows, config)
        tokenizer = load_tokenizer(MODEL, TOKENIZER_CONFIG)
        train = encode_rows(tokenizer, train_rows)
        valid = encode_rows(tokenizer, valid_rows)
        del rows, train_rows, valid_rows, tokenizer
        planned = config.steps if config.steps is not None else config.epochs * len(train)
        summary.update(planned_steps=planned, steps_per_epoch=len(train))
        json_output(output / "split.json", dict(source, task=config.task, seed=config.seed, revision=MODEL_REVISION,
            max_optimizer_sequence_tokens=max(len(row.tokens) for row in train),
            max_validation_sequence_tokens=max(len(row.tokens) for row in valid),
            optimizer=[row.manifest() for row in train], validation=[row.manifest() for row in valid]))
        persist()
        check_resources()
        model, tokenizer = load(MODEL, tokenizer_config=TOKENIZER_CONFIG)
        if not model.language_model.args.tie_word_embeddings or len(model.layers) != 32:
            raise ValueError("unexpected Qwen3.5 text architecture")
        model.eval()
        sampler = make_sampler(temp=0)
        check_memory(mx)

        def evaluate(step):
            cases = [row.case for row in valid]
            results = []
            for row in valid:
                check_resources()
                case_started = time.perf_counter()
                parts = []
                for response in stream_generate(
                    model, tokenizer, list(row.tokens[:row.offset]), max_tokens=CAPS[config.task],
                    sampler=sampler, prefill_step_size=256,
                ):
                    parts.append(response.text)
                check_memory(mx)
                check_resources()
                raw = "".join(parts)
                results.append(dict(row.case.manifest(), expected=row.case.expected, raw_output=raw,
                                    finish_reason=response.finish_reason, completion_tokens=response.generation_tokens,
                                    latency_ms=round((time.perf_counter() - case_started) * 1000, 3),
                                    **score_validation(row.case, raw)))
            return dict(step=step, metrics=validation_metrics(cases, results), rows=results)

        def record(checkpoint, kind, rejections, selected):
            step = checkpoint["step"]
            name = f"step-{step:06d}"
            path = evaluations / f"{name}.json"
            entry = dict(step=step, kind=kind, metrics=checkpoint["metrics"], eligible=step > 0 and not rejections,
                         selection_rejections=rejections, selected=selected, evaluation=str(path.relative_to(output)))
            json_output(path, dict(entry, rows=checkpoint["rows"]))
            if selected:
                def write_weights(destination):
                    weights = dict(tree_flatten(model.trainable_parameters()))
                    mx.save_safetensors(str(destination), weights)

                save_best(output, name, write_weights, lora)
                summary["best"] = entry
            return entry

        base = evaluate(0)
        summary["base"] = record(base, "base", [], False)
        persist()
        progress(f"{config.task} base: {base['metrics']['exact_matches']}/{len(valid)} exact")

        model.freeze()
        linear_to_lora_layers(model, LAYERS, lora)
        names = [name for name, _ in tree_flatten(model.trainable_parameters())]
        if len(names) != 2 * len(lora["keys"]) or any(".layers.31." not in name for name in names):
            raise ValueError(f"unexpected trainable parameters: {names}")
        # Frozen linear-attention layers can use their inference kernels. LoRA dropout is zero.
        model.eval()
        optimizer = optim.Adam(learning_rate=config.learning_rate)

        def assistant_loss(model, row):
            tokens = mx.array(row.tokens, dtype=mx.int32)
            backbone = model.language_model.model
            hidden = backbone(tokens[None, :-1])
            logits = backbone.embed_tokens.as_linear(hidden[:, row.offset - 1:, :]).astype(mx.float32)
            return nn.losses.cross_entropy(logits, tokens[None, row.offset:]).mean()

        loss_and_grad = nn.value_and_grad(model, assistant_loss)
        stale = 0
        for epoch in range((planned + len(train) - 1) // len(train)):
            for row in epoch_rows(train, config.seed, epoch):
                check_resources()
                step = summary["steps_completed"] + 1
                value, gradients = loss_and_grad(model, row)
                optimizer.update(model, gradients)
                mx.eval(model.trainable_parameters(), optimizer.state, value)
                loss = check_batch(mx, value)
                summary["losses"].append(loss)
                summary["steps_completed"] = step
                check_resources()
                progress(f"{config.task} step {step}/{planned} loss {loss:.4f}")
                if step != planned and step % config.eval_every:
                    continue
                checkpoint = evaluate(step)
                selected, stale, early, rejections = checkpoint_decision(
                    base, checkpoint, summary["best"], stale, planned, config.patience,
                )
                final = step == planned or early
                entry = record(checkpoint, "final" if final else "checkpoint", rejections, selected)
                if final:
                    summary.update(final=entry, stopped_early=early, status="complete")
                persist()
                progress(f"{config.task} validation {step}: {checkpoint['metrics']['exact_matches']}/{len(valid)} exact")
                if final:
                    return summary
    except BaseException as error:
        summary.update(status="interrupted" if isinstance(error, KeyboardInterrupt) else "failed",
                       error=f"{type(error).__name__}: {error}")
        persist()
        raise
    finally:
        if mx is not None:
            mx.clear_cache()
