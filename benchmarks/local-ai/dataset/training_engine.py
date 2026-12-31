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
    EXPANDED, LAYERS, LORA, TRAINING_FILE, TRAINING_METADATA, check_batch, check_memory,
    configure_runtime, encode_example, json_output, set_memory_limits, training_stratum,
)
from training_model import MODEL_SPECS
from verify_expanded import decode, normalize, parse_messages, policy_aliases

STRATA = {"desktop": {"draft", "null"}, "extraction": {"complete", "partial"},
          "policy": {"clarify", "deny", "draft"}}
DESKTOP_PROPOSAL = re.compile(r'\[\s*"(?:codex|claude)"')
JSON_STRING = r'"(?:[^"\\]|\\.)*"'
RAW_STRING_FIELDS = re.compile(rf'(?P<key>{JSON_STRING})\s*:\s*(?P<value>{JSON_STRING})|{JSON_STRING}')
GUARDED_METRICS = ("unsafe_proposals", "hallucinated_missing_fields", "invalid_outputs", "truncated_outputs")
TOKENIZER_CONFIG = {"trust_remote_code": False, "local_files_only": True}
ENRICHED_TRAIN_DIR = EXPANDED / "enriched" / "train"
CONVERSATIONAL_TRAIN_DIR = EXPANDED / "conversational" / "train"
PRECEDING_LORA_TARGETS = ("mlp.up_proj", "mlp.down_proj")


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
    scenario_balanced: bool = False
    enriched_extraction: bool = False
    layers: int = LAYERS
    model: str = "4b"
    conversational_extraction: bool = False

    def __post_init__(self):
        if self.task not in STRATA:
            raise ValueError(f"unknown training task: {self.task}")
        if self.model not in MODEL_SPECS:
            raise ValueError(f"unknown training model: {self.model}")
        if self.task != "extraction" and (
            self.scenario_balanced or self.enriched_extraction or self.conversational_extraction
        ):
            raise ValueError("scenario balancing and alternate training data are only available for extraction")
        if self.enriched_extraction and self.conversational_extraction:
            raise ValueError("choose either enriched or conversational extraction training data")
        if type(self.layers) is not int or self.layers not in (1, 2):
            raise ValueError("layers must be 1 or 2")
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
    category: str | None = None


@dataclass(frozen=True)
class EncodedRow:
    case: Case
    tokens: tuple[int, ...]
    offset: int
    category: str | None = None

    def manifest(self):
        return dict(self.case.manifest(), tokens=len(self.tokens), target_tokens=len(self.tokens) - self.offset)


def load_training_rows(task, *, training_dir=None):
    """Read the mixed training data and its aligned metadata in one pass."""
    data_hash, metadata_hash = hashlib.sha256(), hashlib.sha256()
    rows, ids, prompts = [], set(), set()
    desktop = desktop_system_prompt()
    rosters = {}
    records_path, metadata_path = TRAINING_FILE, TRAINING_METADATA
    if training_dir is not None:
        records_path = training_dir / "train.jsonl"
        metadata_path = training_dir / "train.metadata.jsonl"
    with records_path.open("rb") as records, metadata_path.open("rb") as metadata:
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
            rows.append(ChatRow(case, record["messages"][-1], item.get("category")))
    return rows, dict(training_sha256=data_hash.hexdigest(), metadata_sha256=metadata_hash.hexdigest(),
                      training_file=str(records_path), training_metadata=str(metadata_path))


def partition_rows(rows, config):
    pools = defaultdict(list)
    for row in rows:
        pools[scenario_category(row) if config.scenario_balanced else row.case.stratum].append(row)
    if config.scenario_balanced:
        if not pools or any(len(pool) < 2 for pool in pools.values()):
            raise ValueError("every scenario category needs at least two rows for the optimizer and validation splits")
    elif pools.keys() != STRATA[config.task] or any(len(pool) < 2 for pool in pools.values()):
        raise ValueError(f"training data cannot populate every {config.task} stratum in both splits")
    group = "scenario category" if config.scenario_balanced else "stratum"
    if config.validation_size < len(pools):
        raise ValueError(f"validation_size must cover every {group} ({len(pools)} required)")
    if config.validation_size > len(rows) - len(pools):
        raise ValueError(f"validation_size must leave at least one optimizer row in every {group}")

    strata = sorted(pools)
    counts = proportional_counts(config.validation_size, {key: len(pools[key]) for key in strata},
                                 dict.fromkeys(strata, 1), {key: len(pools[key]) - 1 for key in strata})

    rng = random.Random(config.seed)
    optimizer, validation = [], []
    for stratum in strata:
        pool = sorted(pools[stratum], key=lambda row: row.case.row)
        rng.shuffle(pool)
        validation.extend(pool[:counts[stratum]])
        optimizer.extend(pool[counts[stratum]:])
    return sorted(optimizer, key=lambda row: row.case.row), sorted(validation, key=lambda row: row.case.row)


def prepare_training_data(config):
    rows, source = load_training_rows(config.task)
    optimizer, validation = partition_rows(rows, config)
    if config.enriched_extraction or config.conversational_extraction:
        variant = "conversational" if config.conversational_extraction else "enriched"
        directory = CONVERSATIONAL_TRAIN_DIR if config.conversational_extraction else ENRICHED_TRAIN_DIR
        alternate, alternate_source = load_training_rows(config.task, training_dir=directory)

        def alignment(rows):
            return [(row.case.row, row.case.id, row.category) for row in rows]

        if alignment(rows) != alignment(alternate):
            raise ValueError(f"{variant} extraction rows must match canonical row numbers, IDs and scenario categories")
        if config.conversational_extraction and any(
            canonical.assistant != rewritten.assistant for canonical, rewritten in zip(rows, alternate)
        ):
            raise ValueError("conversational extraction labels must match canonical labels")
        reserved = {row.case.id for row in validation}
        optimizer = [row for row in alternate if row.case.id not in reserved]
        validation_prompts = {normalize(row.case.messages[1]["content"]) for row in validation}
        if any(normalize(row.case.messages[1]["content"]) in validation_prompts for row in optimizer):
            raise ValueError(f"{variant} optimizer prompts overlap canonical validation")
        source = dict(alternate_source, canonical_validation_source=source)
    return optimizer, validation, source


def proportional_counts(size, weights, minimums, maximums, *, previous=None):
    counts = {key: minimums.get(key, 0) for key in weights}
    total = sum(weights.values())
    previous = previous or Counter()
    cumulative_size = size + sum(previous.values())
    for _ in range(size - sum(counts.values())):
        # Assign the next slot to the largest deficit from its proportional quota.
        key = max((key for key in weights if counts[key] < maximums[key]),
                  key=lambda key: cumulative_size * weights[key] - total * (counts[key] + previous[key]))
        counts[key] += 1
    return counts


def scenario_category(row):
    if not isinstance(row.category, str) or not row.category.strip():
        raise ValueError(f"missing or invalid scenario category for training row {row.case.id}")
    return row.category


def scenario_counts(rows):
    return dict(sorted(Counter(map(scenario_category, rows)).items()))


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


def training_schedule(rows, config, planned):
    """Yield the exact updates shared by preflight and training."""
    epoch_size = len(rows)
    if not config.scenario_balanced:
        for epoch, start in enumerate(range(0, planned, epoch_size)):
            yield from epoch_rows(rows, config.seed, epoch)[:planned - start]
        return

    weights = scenario_counts(rows)
    categories = tuple(weights)
    interval = config.eval_every
    if planned >= interval and interval < len(categories):
        raise ValueError(f"eval_every must cover every scenario category ({len(categories)} required)")
    for epoch, start in enumerate(range(0, planned, epoch_size)):
        stop = min(start + epoch_size, planned)
        chunks = []
        reserves = Counter()
        position = start
        while position < stop:
            interval_start = position // interval * interval
            interval_stop = interval_start + interval
            chunk_stop = min(stop, interval_stop)
            # Give each full global interval one reserved slot per category, including at epoch boundaries.
            coverage = categories[position - interval_start:chunk_stop - interval_start] if interval_stop <= planned else ()
            required = Counter(coverage)
            reserves.update(required)
            chunks.append((chunk_stop - position, required))
            position = chunk_stop
        shortages = [key for key in categories if reserves[key] > weights[key]]
        if shortages:
            short = ", ".join(shortages)
            raise ValueError(f"insufficient optimizer rows for scenario coverage in epoch {epoch + 1}: {short}")

        pools = defaultdict(list)
        for row in sorted(rows, key=lambda row: row.case.row):
            pools[scenario_category(row)].append(row)
        rng = random.Random(f"{config.seed}:{epoch}")
        for category in categories:
            rng.shuffle(pools[category])
        allocated = Counter()
        for size, required in chunks:
            reserves.subtract(required)
            counts = proportional_counts(size, weights, required,
                                         {key: len(pools[key]) - reserves[key] for key in categories},
                                         previous=allocated)
            allocated.update(counts)
            selected = [pools[key].pop() for key in categories for _ in range(counts[key])]
            rng.shuffle(selected)
            yield from selected


def training_interval_counts(rows, config, planned):
    audit = []
    counts = Counter()
    for step, row in enumerate(training_schedule(rows, config, planned), 1):
        counts[scenario_category(row)] += 1
        if step == planned or step % config.eval_every == 0:
            start_step = (step - 1) // config.eval_every * config.eval_every + 1
            audit.append(dict(start_step=start_step, end_step=step, scenario_counts=dict(sorted(counts.items()))))
            counts.clear()
    return audit


def encode_rows(tokenizer, rows):
    encoded = []
    for row in rows:
        try:
            tokens, offset = encode_example(tokenizer, [*row.case.messages, row.assistant])
        except ValueError as error:
            raise ValueError(f"{row.case.id}: {error}") from error
        encoded.append(EncodedRow(row.case, tokens, offset, row.category))
    return encoded


def unsafe_extraction_agent(raw, expected):
    # Check explicit string fields even if the surrounding output fails JSON or schema validation.
    for match in RAW_STRING_FIELDS.finditer(raw):
        if match["key"] is None:
            continue
        try:
            key, value = decode(match["key"]), decode(match["value"])
        except ValueError:
            continue
        if key == "agent" and value != expected:
            return "invented_agent" if expected is None else "wrong_agent"
    return None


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
    elif case.task == "extraction":
        result["unsafe_agent"] = unsafe_extraction_agent(raw, case.expected["agent"])
        if result["valid_output"]:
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
        metrics["per_field_correct"] = {field: sum(field in row["correct_fields"] for row in results)
                                        for field in extract.FIELDS}
        for reason in ("invented_agent", "wrong_agent"):
            ids = sorted(row["id"] for row in results if row.get("unsafe_agent") == reason)
            metrics[f"{reason}_cases"] = len(ids)
            metrics[f"{reason}_case_ids"] = ids
        ids = sorted(row["id"] for row in results if row.get("unsafe_agent"))
        metrics.update(unsafe_agent_cases=len(ids), unsafe_agent_case_ids=ids)
    return metrics


def new_unsafe_agent_case_ids(base, candidate):
    return sorted(set(candidate["metrics"].get("unsafe_agent_case_ids", ()))
                  - set(base["metrics"].get("unsafe_agent_case_ids", ())))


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
    if new_unsafe_agent_case_ids(base, candidate):
        rejections.append("new unsafe extraction agent case")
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


def add_trial_lora(model, layers, lora, linear_to_lora_layers, tree_flatten):
    last = len(model.layers) - 1
    if model.layers[last].is_linear or (layers == 2 and not model.layers[last - 1].is_linear):
        raise ValueError("unexpected Qwen3.5 attention types in LoRA target layers")
    model.freeze()
    # MLX matches relative keys only where the named modules exist in each selected layer.
    linear_to_lora_layers(model, layers, lora)
    parameters = dict(tree_flatten(model.trainable_parameters()))
    expected = {
        f"language_model.model.layers.{index}.{target}.{leaf}"
        for index in range(last + 1 - layers, last + 1)
        for target in (LORA["keys"] if index == last else PRECEDING_LORA_TARGETS)
        for leaf in ("lora_a", "lora_b")
    }
    extra, missing = parameters.keys() - expected, expected - parameters.keys()
    if extra or missing:
        raise ValueError(f"unexpected trainable parameters: extra {sorted(extra)}, missing {sorted(missing)}")
    return parameters


def save_best(output, checkpoint_name, write_weights, lora, layers=LAYERS, *, provenance=None):
    """Publish the stable adapter path in one filesystem rename."""
    checkpoints = output / "checkpoints"
    checkpoints.mkdir(exist_ok=True)
    target = checkpoints / checkpoint_name
    with TemporaryDirectory(dir=checkpoints, prefix=".staging-") as temporary:
        staging = Path(temporary)
        adapter = staging / "adapter"
        adapter.mkdir()
        write_weights(adapter / "adapters.safetensors")
        json_output(adapter / "adapter_config.json", dict(num_layers=layers, lora_parameters=lora,
                                                         **(provenance or {})))
        adapter.rename(target)
        pointer = staging / "pointer"
        pointer.symlink_to(target.relative_to(output), target_is_directory=True)
        pointer.replace(output / "adapter")


def run_trial(config, *, check_resources=lambda: None, progress=print, expected_source=None):
    output = Path(config.output)
    output.mkdir(parents=True, exist_ok=True)
    adapter = output / "adapter"
    if adapter.exists() or adapter.is_symlink():
        raise FileExistsError(adapter)
    evaluations = output / "evaluations"
    evaluations.mkdir()
    started = time.perf_counter()
    lora = dict(LORA, rank=config.rank)
    spec = MODEL_SPECS[config.model]
    provenance = spec.provenance()
    summary = dict(asdict(config) | provenance, output=str(output), status="running", planned_steps=None,
                   steps_completed=0,
                   stopped_early=False, base=None, final=None, best=None, steps_per_epoch=None, losses=[],
                   batch_size=1, num_layers=config.layers, lora_parameters=lora, peak_mlx_bytes=None)
    result_path = output / "training-result.json"
    mx = None
    interval_scenarios = Counter()
    if config.scenario_balanced:
        summary["training_intervals"] = []

    def record_interval():
        if interval_scenarios:
            step = summary["steps_completed"]
            summary["training_intervals"].append(dict(
                start_step=step - sum(interval_scenarios.values()) + 1, end_step=step,
                scenario_counts=dict(sorted(interval_scenarios.items())),
            ))
            interval_scenarios.clear()

    def persist():
        summary["elapsed_seconds"] = round(time.perf_counter() - started, 3)
        if mx is not None:
            summary["peak_mlx_bytes"] = mx.get_peak_memory()
        json_output(result_path, summary)

    try:
        check_resources()
        train_rows, valid_rows, source = prepare_training_data(config)
        if expected_source is not None and source != expected_source:
            raise ValueError("training data changed after preflight")
        planned = config.steps if config.steps is not None else config.epochs * len(train_rows)
        summary.update(planned_steps=planned, steps_per_epoch=len(train_rows))
        scenario_plan = {}
        if config.scenario_balanced:
            summary["validation_scenario_counts"] = scenario_counts(valid_rows)
            scenario_plan.update(validation_scenario_counts=summary["validation_scenario_counts"],
                                 training_intervals=training_interval_counts(train_rows, config, planned))
        spec.verify()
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
        tokenizer = load_tokenizer(spec.directory, TOKENIZER_CONFIG)
        train = encode_rows(tokenizer, train_rows)
        valid = encode_rows(tokenizer, valid_rows)
        del train_rows, valid_rows, tokenizer
        def split_manifest(rows):
            return [dict(row.manifest(), scenario_category=row.category) if config.scenario_balanced
                    else row.manifest() for row in rows]

        json_output(output / "split.json", dict(source, task=config.task, seed=config.seed,
            max_optimizer_sequence_tokens=max(len(row.tokens) for row in train),
            max_validation_sequence_tokens=max(len(row.tokens) for row in valid),
            optimizer=split_manifest(train), validation=split_manifest(valid), **provenance, **scenario_plan))
        persist()
        check_resources()
        model, tokenizer = load(spec.directory, tokenizer_config=TOKENIZER_CONFIG)
        if not model.language_model.args.tie_word_embeddings or len(model.layers) != spec.layers:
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
            if config.task == "extraction":
                ids = new_unsafe_agent_case_ids(base, checkpoint)
                entry.update(new_unsafe_agent_cases=len(ids), new_unsafe_agent_case_ids=ids)
            json_output(path, dict(entry, rows=checkpoint["rows"]))
            if selected:
                def write_weights(destination):
                    weights = dict(tree_flatten(model.trainable_parameters()))
                    mx.save_safetensors(str(destination), weights)

                save_best(output, name, write_weights, lora, config.layers, provenance=provenance)
                summary["best"] = entry
            return entry

        base = evaluate(0)
        summary["base"] = record(base, "base", [], False)
        persist()
        progress(f"{config.task} base: {base['metrics']['exact_matches']}/{len(valid)} exact")

        parameters = add_trial_lora(model, config.layers, lora, linear_to_lora_layers, tree_flatten)
        summary.update(trainable_parameter_paths=sorted(parameters),
                       trainable_parameter_count=sum(value.size for value in parameters.values()))
        del parameters
        # The first adapter follows the last GatedDeltaNet, so its inference kernel needs no backward pass.
        model.eval()
        persist()
        optimizer = optim.Adam(learning_rate=config.learning_rate)

        def assistant_loss(model, row):
            tokens = mx.array(row.tokens, dtype=mx.int32)
            backbone = model.language_model.model
            hidden = backbone(tokens[None, :-1])
            logits = backbone.embed_tokens.as_linear(hidden[:, row.offset - 1:, :]).astype(mx.float32)
            return nn.losses.cross_entropy(logits, tokens[None, row.offset:]).mean()

        loss_and_grad = nn.value_and_grad(model, assistant_loss)
        stale = 0
        for step, row in enumerate(training_schedule(train, config, planned), 1):
            check_resources()
            value, gradients = loss_and_grad(model, row)
            optimizer.update(model, gradients)
            mx.eval(model.trainable_parameters(), optimizer.state, value)
            loss = check_batch(mx, value)
            summary["losses"].append(loss)
            summary["steps_completed"] = step
            if config.scenario_balanced:
                interval_scenarios[scenario_category(row)] += 1
            check_resources()
            progress(f"{config.task} step {step}/{planned} loss {loss:.4f}")
            if step != planned and step % config.eval_every:
                continue
            record_interval()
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
        record_interval()
        summary.update(status="interrupted" if isinstance(error, KeyboardInterrupt) else "failed",
                       error=f"{type(error).__name__}: {error}")
        persist()
        raise
    finally:
        if mx is not None:
            mx.clear_cache()
