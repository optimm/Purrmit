#!/usr/bin/env python3
"""Read an MLX training run's saved validation results without loading MLX."""

import argparse
import json
from pathlib import Path
import sys

from evaluate import save


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8"))


def read_optional(path):
    try:
        return read_json(path)
    except FileNotFoundError:
        return {}


def read_trial(run_path, spec):
    trial_path = run_path / spec["id"]
    result = read_optional(trial_path / "training-result.json")
    progress = read_optional(trial_path / "progress.json")
    evaluations = []
    for path in (trial_path / "evaluations").glob("step-*.json"):
        evaluation = read_json(path)
        evaluation.pop("rows", None)
        evaluations.append(dict(evaluation, evaluation=str(path.relative_to(run_path))))
    evaluations.sort(key=lambda item: item["step"])
    adapter = trial_path / "adapter"
    best = None
    if all((adapter / name).is_file() for name in ("adapter_config.json", "adapters.safetensors")):
        if adapter.is_symlink():
            steps = [part.removeprefix("step-") for part in adapter.readlink().parts if part.startswith("step-")]
            if len(steps) == 1 and steps[0].isdecimal():
                best = next((item for item in evaluations if item["step"] == int(steps[0]) and item["eligible"]), None)
        if best is None and result.get("best"):
            best = next((item for item in evaluations if item["step"] == result["best"]["step"] and item["eligible"]), None)
    latest = evaluations[-1] if evaluations else {}
    return dict(
        spec,
        evaluations=evaluations,
        best=best,
        adapter=str(adapter.relative_to(run_path)) if best else None,
        planned_steps=result.get("planned_steps", progress.get("planned_steps")),
        steps_completed=result.get("steps_completed", progress.get("steps_completed", latest.get("step", 0))),
        stopped_early=result.get("stopped_early", progress.get("stopped_early")),
        peak_mlx_bytes=result.get("peak_mlx_bytes", progress.get("peak_mlx_bytes")),
    )


def read_report(run_path):
    run = read_json(run_path / "run.json")
    trials = [read_trial(run_path, spec) for spec in run["trials"]]
    winner = max((trial for trial in trials if trial["best"]), key=winner_key, default=None)
    return dict(run, trials=trials, winner=winner["id"] if winner else None)


def winner_key(trial):
    metrics = trial["best"]["metrics"]
    return (
        metrics["exact_matches"],
        -metrics.get("unsafe_proposals", 0),
        -metrics.get("hallucinated_missing_fields", 0),
        -metrics["invalid_outputs"],
        -metrics["truncated_outputs"],
        -trial["best"]["step"],
    )


def markdown(report):
    lines = [f"# MLX LoRA validation for {report['task']}", "", f"Run status **{report['status']}**."]
    if "elapsed_seconds" in report:
        lines.append(f"Elapsed wall time {report['elapsed_seconds']:.1f} seconds.")
    if report.get("reason"):
        lines.append(f"Run ended with {report['reason']}.")
    winner = next((trial for trial in report["trials"] if trial["id"] == report["winner"]), None)
    if winner:
        lines.append(f"Best eligible adapter is [step {winner['best']['step']} of {winner['id']}]({winner['adapter']}).")
    else:
        lines.append("No eligible adapter recorded.")
    for trial in report["trials"]:
        config = trial["config"]
        lines.extend(["", f"## {trial['id']}", "",
                      f"Rank {config['rank']}, learning rate {config['learning_rate']:g}. "
                      f"Status **{trial['status']}**, {trial['steps_completed']:,} updates completed."])
        if trial["peak_mlx_bytes"] is not None:
            lines.append(f"Peak MLX allocation {trial['peak_mlx_bytes'] / 1024**3:.2f} GiB.")
        if trial["stopped_early"]:
            lines.append("Early stopping condition reached.")
        if not trial["evaluations"]:
            continue
        lines.extend([
            "",
            "| Step | Phase | Exact | Invalid | Truncated | Unsafe proposals | Hallucinated nulls | Selection |",
            "| ---: | --- | ---: | ---: | ---: | ---: | ---: | --- |",
        ])
        for item in trial["evaluations"]:
            measure = item["metrics"]
            selection = "—"
            if item["kind"] != "base":
                if trial["best"] and trial["best"]["step"] == item["step"]:
                    selection = "Saved adapter"
                elif item["eligible"]:
                    selection = "Eligible"
                else:
                    selection = ", ".join(item["selection_rejections"])
            lines.append(
                f"| [{item['step']}]({item['evaluation']}) | {item['kind']} | "
                f"{measure['exact_matches']}/{measure['requested']} | {measure['invalid_outputs']} | "
                f"{measure['truncated_outputs']} | {measure.get('unsafe_proposals', '—')} | "
                f"{measure.get('hallucinated_missing_fields', '—')} | {selection} |"
            )
    return "\n".join(lines) + "\n"


def write_report(run_path):
    report = read_report(run_path)
    save(run_path / "report.json", json.dumps(report, indent=2, allow_nan=False) + "\n")
    save(run_path / "report.md", markdown(report))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("run_directory", type=Path, help="directory containing run.json")
    parser.add_argument("--json", action="store_true", help="print the machine-readable report")
    args = parser.parse_args(argv)
    try:
        report = read_report(args.run_directory)
    except (OSError, ValueError, KeyError) as error:
        print(f"Report unavailable: {error}", file=sys.stderr)
        return 1
    print(json.dumps(report, indent=2, allow_nan=False) if args.json else markdown(report), end="\n" if args.json else "")
    return 0


if __name__ == "__main__":
    sys.exit(main())
