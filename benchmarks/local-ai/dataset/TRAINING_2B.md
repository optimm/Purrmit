# Qwen3.5 2B extraction trial

Use the existing Apple Silicon pilot environment and expanded dataset. Run from the repository root while connected to AC power. The download verifies an allowlist of files at the pinned MLX Community revision. Training uses the verified local files and disables Hugging Face networking and remote model code. [Pilot setup](PILOT.md) · [Training pipeline](TRAINING.md)

```sh
pilot_python=planning/local-ai-data/expanded/pilot/.venv/bin/python
dataset_cli=benchmarks/local-ai/dataset

"$pilot_python" -B "$dataset_cli/training_model.py" --model 2b
"$pilot_python" -B "$dataset_cli/train.py" --model 2b --task extraction \
  --scenario-balanced --steps 500 --validation-size 120 --eval-every 100 \
  --patience 5 --learning-rates 1e-5 --ranks 4 --seed 42 --layers 1
```

The 2B base lives in `planning/local-ai-data/expanded/pilot/model-2b/`. The final attention layer is index 23. A selected adapter records its base repository, revision and weights hash in `adapter_config.json` and loads with the stock MLX adapter loader against the 2B base.
