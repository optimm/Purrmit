#!/usr/bin/env python3
"""Run sequential, offline MLX LoRA trials for one task."""

import argparse
from contextlib import contextmanager
from datetime import datetime, timezone
import fcntl
from itertools import product
import json
import math
import os
from pathlib import Path
import signal
import subprocess
import sys
from tempfile import mkdtemp
import time

from pilot import PILOT, TRAINING_METADATA, json_output
from report import write_report
from training_guard import (DEFAULT_BATTERY_MINUTES, DEFAULT_BATTERY_PERCENT, MAX_BATTERY_MINUTES,
                            MIN_BATTERY_PERCENT, GuardTriggered, TrainingGuard)
from training_model import MODEL_SPECS

RUNS = PILOT / "runs"
BASE_SECONDS_PER_CASE = {"desktop": 0.965, "extraction": 1.474, "policy": 0.674}
MIN_VALIDATION_ROWS = {"desktop": 2, "extraction": 2, "policy": 3}


def positive_int(value):
    number = int(value)
    if number < 1:
        raise argparse.ArgumentTypeError("expected a positive integer")
    return number


def nonnegative_int(value):
    number = int(value)
    if number < 0:
        raise argparse.ArgumentTypeError("expected a nonnegative integer")
    return number


def learning_rate(value):
    number = float(value)
    if not math.isfinite(number) or number <= 0:
        raise argparse.ArgumentTypeError("expected a positive, finite learning rate")
    return number


def sweep_values(parser, values, converter):
    try:
        return list(dict.fromkeys(converter(value) for group in values for value in group.split(",")))
    except (ValueError, argparse.ArgumentTypeError) as error:
        parser.error(str(error))


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--task", choices=BASE_SECONDS_PER_CASE, required=True)
    parser.add_argument("--model", choices=MODEL_SPECS, default="4b", help="pinned local base (default: 4b)")
    length = parser.add_mutually_exclusive_group()
    length.add_argument("--steps", type=positive_int)
    length.add_argument("--epochs", type=positive_int)
    parser.add_argument("--eval-every", type=positive_int, default=25)
    parser.add_argument("--validation-size", type=positive_int, default=24)
    parser.add_argument("--patience", type=nonnegative_int, default=3,
                        help="validation checks without a safe improvement before stopping; 0 disables early stopping")
    parser.add_argument("--seed", type=int, default=42)
    parser.add_argument("--learning-rates", nargs="+", default=["0.00001"],
                        help="space- or comma-separated learning rates")
    parser.add_argument("--ranks", nargs="+", default=["4"], help="space- or comma-separated LoRA ranks")
    parser.add_argument("--layers", type=int, choices=(1, 2), default=1,
                        help="adapt the final layer, or also the preceding layer's MLP")
    parser.add_argument("--scenario-balanced", action="store_true",
                        help="stratify extraction validation and optimizer updates by scenario category")
    optimizer_data = parser.add_mutually_exclusive_group()
    optimizer_data.add_argument("--enriched-extraction", action="store_true",
                                help="use enriched extraction optimizer data with canonical training-split validation")
    optimizer_data.add_argument("--conversational-extraction", action="store_true",
                                help="use conversational extraction optimizer data with canonical training-split validation")
    parser.add_argument("--dry-run", action="store_true", help="estimate work without loading MLX or creating a run")
    parser.add_argument("--allow-battery", action="store_true")
    parser.add_argument("--max-battery-minutes", type=positive_int, default=DEFAULT_BATTERY_MINUTES)
    parser.add_argument("--min-battery-percent", type=positive_int, default=DEFAULT_BATTERY_PERCENT)
    args = parser.parse_args(argv)
    args.learning_rates = sweep_values(parser, args.learning_rates, learning_rate)
    args.ranks = sweep_values(parser, args.ranks, positive_int)
    if args.steps is None and args.epochs is None:
        args.steps = 200
    if args.task != "extraction" and (args.scenario_balanced or args.enriched_extraction or args.conversational_extraction):
        parser.error("--scenario-balanced, --enriched-extraction and --conversational-extraction require --task extraction")
    if args.validation_size < MIN_VALIDATION_ROWS[args.task]:
        parser.error(f"--validation-size must be at least {MIN_VALIDATION_ROWS[args.task]} for {args.task}")
    if not 0 <= args.seed <= 2**32 - 1:
        parser.error("--seed must be between 0 and 4294967295")
    if args.max_battery_minutes > MAX_BATTERY_MINUTES:
        parser.error(f"--max-battery-minutes must not exceed {MAX_BATTERY_MINUTES}")
    if not MIN_BATTERY_PERCENT <= args.min_battery_percent <= 100:
        parser.error(f"--min-battery-percent must be between {MIN_BATTERY_PERCENT} and 100")
    if args.min_battery_percent < 40 and not (
        args.allow_battery and args.steps is not None and args.steps <= 3 and args.validation_size <= 3
        and len(args.learning_rates) == len(args.ranks) == 1 and args.max_battery_minutes <= 3
    ):
        parser.error("battery reserve below 40% requires --allow-battery, at most three steps and validation rows, "
                     "a single trial, and a battery limit of at most three minutes")
    return args


def make_plan(args):
    trials = [
        dict(id=f"trial-{index:03d}", status="pending", config=dict(
            task=args.task, steps=args.steps, epochs=args.epochs, eval_every=args.eval_every,
            validation_size=args.validation_size, patience=args.patience or None, seed=args.seed,
            learning_rate=rate, rank=rank, scenario_balanced=args.scenario_balanced,
            enriched_extraction=args.enriched_extraction, layers=args.layers, model=args.model,
            conversational_extraction=args.conversational_extraction,
        ))
        for index, (rate, rank) in enumerate(product(args.learning_rates, args.ranks), start=1)
    ]
    audit = {}
    if args.scenario_balanced or args.enriched_extraction or args.conversational_extraction:
        from training_engine import TrialConfig, prepare_training_data, scenario_counts, training_interval_counts

        config = TrialConfig(output=Path("unused"), **trials[0]["config"])
        optimizer, validation, source = prepare_training_data(config)
        task_rows = len(optimizer) + len(validation)
        audit["training_source"] = source
    else:
        with TRAINING_METADATA.open(encoding="utf-8") as stream:
            task_rows = sum(json.loads(line)["task"] == args.task for line in stream)
    optimizer_rows_upper_bound = task_rows - args.validation_size
    if optimizer_rows_upper_bound < MIN_VALIDATION_ROWS[args.task]:
        raise ValueError(f"{args.task} has {task_rows} rows and needs an optimizer row in every stratum")
    steps = args.steps if args.steps is not None else args.epochs * optimizer_rows_upper_bound
    if args.scenario_balanced:
        audit.update(validation_scenario_counts=scenario_counts(validation),
                     training_intervals=training_interval_counts(optimizer, config, steps))
    checks = 1 + (steps + args.eval_every - 1) // args.eval_every
    eval_seconds = checks * args.validation_size * BASE_SECONDS_PER_CASE[args.task]
    return dict(task_rows=task_rows, optimizer_rows_upper_bound=optimizer_rows_upper_bound, steps=steps,
                checks=checks, eval_seconds=eval_seconds, trials=trials, **audit)


def print_plan(args, plan):
    per_trial_seconds = plan["steps"] + plan["eval_seconds"]
    trials = len(plan["trials"])
    limit = "up to " if args.epochs is not None else ""
    spec = MODEL_SPECS[args.model]
    print(f"{args.task} on {spec.repo}: {trials} sequential trial(s), {limit}{plan['steps']:,} updates and "
          f"{plan['checks']:,} greedy checks of {args.validation_size:,} rows per trial "
          f"(including the base and final checks).", flush=True)
    if args.layers == 2:
        print(f"LoRA targets layer {spec.layers - 1} attention Q/V and MLP up/down "
              f"plus layer {spec.layers - 2} MLP up/down.", flush=True)
    print(f"Planning estimate using 4B pilot timings: {per_trial_seconds / 60:.1f} min per trial, "
          f"{plan['eval_seconds'] / 60:.1f} min of that from generation, "
          f"{per_trial_seconds * trials / 60:.1f} min total before early stopping. "
          "Model verification, tokenization and setup are additional.", flush=True)
    if args.scenario_balanced:
        print(f"Validation scenario counts: {json.dumps(plan['validation_scenario_counts'])}", flush=True)
        for interval in plan["training_intervals"]:
            print(f"Optimizer steps {interval['start_step']}-{interval['end_step']}: "
                  f"{json.dumps(interval['scenario_counts'])}", flush=True)


@contextmanager
def pilot_lock():
    PILOT.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (PILOT / "model-run.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise RuntimeError("another pilot model operation holds model-run.lock") from None
        yield lock


def trial_worker(run_path, trial_id):
    from training_engine import TrialConfig, run_trial

    parent = os.getppid()
    if parent == 1:
        raise RuntimeError("training supervisor exited before worker startup")
    state = json.loads((run_path / "run.json").read_text(encoding="utf-8"))
    trial = next(item for item in state["trials"] if item["id"] == trial_id)

    def check_supervisor():
        if os.getppid() != parent:
            raise KeyboardInterrupt("training supervisor exited")

    run_trial(TrialConfig(output=run_path / trial_id, **trial["config"]),
              check_resources=check_supervisor, progress=lambda message: print(message, flush=True),
              expected_source=state.get("training_source"))


def supervise_trial(run_path, trial_id, lock, guard):
    command = [sys.executable, "-B", "-c",
               "from pathlib import Path; import sys; from train import trial_worker; "
               "trial_worker(Path(sys.argv[1]), sys.argv[2])", str(run_path), trial_id]
    # Keep the pilot lock held by the worker if the supervisor dies unexpectedly.
    child = subprocess.Popen(command, cwd=Path(__file__).resolve().parent,
                             pass_fds=(lock.fileno(),), start_new_session=True)
    try:
        while True:
            try:
                return child.wait(timeout=1)
            except subprocess.TimeoutExpired:
                guard.check()
    finally:
        if child.poll() is None:
            try:
                child.send_signal(signal.SIGINT)
                child.wait(timeout=15)
            except subprocess.TimeoutExpired:
                child.kill()
                child.wait()


def now():
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


def run(args, plan, guard, lock):
    guard.check(force=True)
    RUNS.mkdir(mode=0o700, exist_ok=True)
    run_path = Path(mkdtemp(prefix=f"{datetime.now(timezone.utc):%Y%m%dT%H%M%SZ}-{args.task}-", dir=RUNS))
    state = dict(
        schema_version=1, task=args.task, status="running", started_at=now(), trials=plan["trials"],
        power=dict(allow_battery=args.allow_battery, max_battery_minutes=args.max_battery_minutes,
                   min_battery_percent=args.min_battery_percent),
    )
    state.update(MODEL_SPECS[args.model].provenance())
    if "training_source" in plan:
        state["training_source"] = plan["training_source"]
    json_output(run_path / "run.json", state)
    print(f"Run directory: {run_path}", flush=True)
    started = time.monotonic()
    trial = None
    try:
        for trial in state["trials"]:
            guard.check(force=True)
            trial.update(status="running", started_at=now())
            json_output(run_path / "run.json", state)
            print(f"{trial['id']} rank={trial['config']['rank']} lr={trial['config']['learning_rate']:g} "
                  f"layers={trial['config']['layers']}", flush=True)
            trial_started = time.monotonic()
            try:
                status = supervise_trial(run_path, trial["id"], lock, guard)
                if status:
                    raise RuntimeError(f"{trial['id']} worker exited with status {status}")
                trial["status"] = "completed"
            finally:
                trial["elapsed_seconds"] = round(time.monotonic() - trial_started, 3)
            json_output(run_path / "run.json", state)
        state["status"] = "completed"
    except BaseException as error:
        state["status"] = ("interrupted" if isinstance(error, KeyboardInterrupt)
                           else "guarded" if isinstance(error, GuardTriggered) else "failed")
        state["reason"] = str(error) or type(error).__name__
        if trial and trial["status"] == "running":
            trial["status"] = state["status"]
        raise
    finally:
        state.update(finished_at=now(), elapsed_seconds=round(time.monotonic() - started, 3))
        json_output(run_path / "run.json", state)
        write_report(run_path)
        print(f"Report: {run_path / 'report.md'}", flush=True)


def stop_on_term(_signum, _frame):
    raise KeyboardInterrupt("SIGTERM")


def main(argv=None):
    args = parse_args(argv)
    try:
        plan = make_plan(args)
        print_plan(args, plan)
        if args.dry_run:
            return 0
        guard = TrainingGuard(allow_battery=args.allow_battery, max_battery_minutes=args.max_battery_minutes,
                              min_battery_percent=args.min_battery_percent)
        previous = signal.signal(signal.SIGTERM, stop_on_term)
        try:
            with pilot_lock() as lock:
                run(args, plan, guard, lock)
        finally:
            signal.signal(signal.SIGTERM, previous)
    except KeyboardInterrupt:
        print("Training interrupted", file=sys.stderr)
        return 130
    except GuardTriggered as error:
        print(f"Training stopped by resource guard: {error}", file=sys.stderr)
        return 1
    except (OSError, RuntimeError, ValueError) as error:
        print(f"Training stopped: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
