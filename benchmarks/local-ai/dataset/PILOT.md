# Qwen3.5 4B MLX LoRA pilot

This pilot measures whether 18 supervised updates change results on the same 30 synthetic cases used by the llama.cpp baseline pilot. Use an Apple Silicon Mac with macOS 26 or later and an arm64 Python 3.13. The pinned MLX Community quantization takes about 3.1 GB of disk. The virtual environment, model, manifests, adapter and results live under the ignored `planning/local-ai-data/expanded/pilot/` directory. [Pinned model files](https://huggingface.co/mlx-community/Qwen3.5-4B-4bit/tree/0e7ffd5c629ef7719d4cbc04069232580bfa9d9c)

From the repository root, use an arm64 Python 3.13 executable on your machine.

```sh
pilot_root=planning/local-ai-data/expanded/pilot
pilot_cli=benchmarks/local-ai/dataset/pilot.py
python3.13 -m venv "$pilot_root/.venv"
pilot_python="$pilot_root/.venv/bin/python"
"$pilot_python" -m pip install --index-url https://pypi.org/simple \
  -r benchmarks/local-ai/dataset/pilot-requirements.txt
"$pilot_python" -m pip check
export PYTHONDONTWRITEBYTECODE=1
"$pilot_python" "$pilot_cli" download
"$pilot_python" "$pilot_cli" prepare
```

`download --metadata-only` fetches just the tokenizer and configuration for preparation. The downloader verifies the size and commit-pinned digest of each allowlisted file. Model operations use the verified local files and the installed MLX LM Qwen3.5 implementation with remote code disabled. `prepare` runs the tokenizer and writes the ordered training and validation row IDs, source hashes and token counts to `training-manifest.json`.

Run the expanded dataset verifier and use the baseline runner’s `--pilot` mode to generate the fixed evaluation manifest. `pilot.py` checks that manifest against the held-out dataset and sampler each time it evaluates. [Baseline runner](BASELINE.md)

Run the phases sequentially, after other model workloads have finished.

```sh
"$pilot_python" "$pilot_cli" evaluate base
"$pilot_python" "$pilot_cli" train
"$pilot_python" "$pilot_cli" evaluate adapted
"$pilot_python" "$pilot_cli" compare
```

Each task contributes six optimizer rows and three validation rows drawn from the expanded training split. Sampling covers both desktop outcomes, both extraction completeness groups and all three policy outcomes. Each complete sequence must fit 512 tokens. Loss covers assistant payload and the end-of-turn token. The loss implementation projects only those positions through Qwen’s tied vocabulary head. The optimizer uses batch size one, Adam at `1e-4`, and rank-four LoRA on two attention and two MLP projections in the final decoder layer. MLX uses a 7 GiB allocator guideline and a 256 MiB cache limit. Each example checks the allocator’s reported peak and stops the run above 7 GiB. The guideline can be exceeded within an individual operation. `training-result.json` records loss before and after training on all nine validation rows, per-step training loss, wall time and the observed MLX peak.

The base and adapted MLX evaluations use greedy decoding, Qwen’s chat template with thinking disabled, the same task token limits and the same scorer as the llama.cpp baseline. Both phases use the same 30 prompts, with ten examples per task. Evaluation writes committed per-case results to its own SQLite cache and resumes against the same input and settings after interruption. `base/results.json` and `adapted/results.json` hold the completed runs. `comparison.json` records per-task metrics and paired exact-match changes. The sample and update count are sized for a feasibility check.

Run the focused offline checks with `"$pilot_python" -m unittest discover -s benchmarks/local-ai/dataset -p pilot_test.py`.
