# Per-task offline MLX LoRA training

Use the existing Apple Silicon pilot environment and pinned Qwen3.5-4B-4bit model from [PILOT.md](PILOT.md). The commands below use the expanded training data from [EXPANDED.md](EXPANDED.md) and run from the repository root.

```sh
pilot_root=planning/local-ai-data/expanded/pilot
pilot_python="$pilot_root/.venv/bin/python"
dataset_cli=benchmarks/local-ai/dataset

"$pilot_python" -B "$dataset_cli/train.py" --task extraction --steps 200 --dry-run
"$pilot_python" -B "$dataset_cli/train.py" --task extraction --steps 200 --eval-every 25
"$pilot_python" -B "$dataset_cli/train.py" --task policy --epochs 1 --eval-every 100 --validation-size 24
"$pilot_python" -B "$dataset_cli/train.py" --task desktop --steps 200 --learning-rates 0.00001 0.00003 --ranks 4 8
```

The default budget is 200 updates with batch size one, learning rate `1e-5`, rank four, 24 validation rows and a greedy check every 25 steps. A step budget can span multiple shuffled passes. An epoch is one pass over that task's optimizer rows. Each learning-rate and rank pair gets a fresh model and runs sequentially. The same task, seed and validation size produce the same split and optimizer order across trials.

Each trial takes a seeded, stratified validation sample from the training split and trains on the remaining rows. The selection loop uses that sample alone. It evaluates the unadapted model, every configured interval and the last update, with greedy decoding and thinking disabled. Updates use complete sequences and supervise the assistant payload and end token. The expanded holdout remains available for an independent evaluation after model selection.

A checkpoint must improve exact matches over the base and pass the output and safety checks to be eligible. The checks reject increased unsafe proposals, hallucinated null fields, invalid outputs or truncations, and new unsafe proposal cases. Trials keep the highest-ranking eligible result and stop after three consecutive checks without a new best by default, including on an epoch budget. Use `--patience 0` to run the whole budget while retaining periodic checks and resource stops.

Dry runs estimate the total update and generation time without loading the model or starting a sweep. This includes one base generation pass and one full validation pass per check for each trial. The estimate uses roughly one second per optimizer step and the short pilot's average greedy latency for the selected task. Model verification, tokenization and initialization add time. Validation size, cadence, completion length, and the machine's load and thermal state affect elapsed time. For example, 200 extraction updates with the defaults estimate about nine minutes, over five of which are generation. Start with a wider cadence such as `--eval-every 100` for epoch budgets.

## Resource limits and artifacts

The training supervisor holds the pilot's exclusive model lock for the entire sweep and requires AC power by default. For a bounded battery run, pass `--allow-battery` and optionally configure `--max-battery-minutes` and `--min-battery-percent`. Their defaults are 15 minutes of cumulative battery use and a 50% reserve. The duration ceiling is 30 minutes. A reserve below 40% is limited to a single smoke trial with at most three steps, three validation rows and three battery minutes. The lowest supported reserve is 22%. Elevated memory pressure, excessive swap growth, and thermal or performance warnings stop training. MLX also checks a 7 GiB peak allocation ceiling after model operations and limits its cache to 256 MiB.

Each launch creates an ignored directory under `planning/local-ai-data/expanded/pilot/runs/`. It contains `run.json`, the Markdown and JSON reports and a subdirectory per trial. Each trial records the split and dataset hashes, completed validation results, training losses and peak allocation. An eligible best result publishes a relative `adapter` symlink to a complete checkpoint. If no result qualifies, that trial has no `adapter` symlink. A resource stop or interrupt preserves completed evaluations and the last published adapter. A rerun starts a new trial.

The CLI prints the run directory. Use it to inspect saved results after a completed or interrupted run.

```sh
run_directory=/path/to/the/printed/run_directory
"$pilot_python" -B "$dataset_cli/report.py" "$run_directory"
"$pilot_python" -B "$dataset_cli/report.py" "$run_directory" --json
```
