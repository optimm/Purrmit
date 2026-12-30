# Scenario-balanced extraction training

Run a preflight from the repository root with the extraction trial settings.

```sh
planning/local-ai-data/expanded/pilot/.venv/bin/python -B benchmarks/local-ai/dataset/train.py \
  --task extraction --scenario-balanced --steps 500 --validation-size 120 \
  --eval-every 100 --patience 5 --learning-rates 1e-5 --ranks 4 --seed 42 --dry-run
```

The preflight loads the aligned training rows and `train.metadata.jsonl`, partitions the data, and runs the seeded optimizer schedule without MLX. It prints the validation category counts and the planned counts for each update interval. Remove `--dry-run` to train under the usual resource guard.

`--scenario-balanced` uses the metadata `category` field. The validation split starts with one row per category and allocates the remaining rows proportionally while keeping at least one optimizer row per category. Each full validation interval includes every category, and the scheduler fills the remaining updates toward the optimizer set's category proportions. Sampling is without replacement within each epoch. A partial final interval receives proportional sampling and may omit some categories.

Generate the alternate training files for the enriched comparison.

```sh
python3 -B benchmarks/local-ai/dataset/training.py --enrich-extraction \
  --output planning/local-ai-data/expanded/enriched/train
```

Then add `--enriched-extraction` to the trial command. The trial selects validation from the canonical training split with the same seed and settings. Enriched rows must match the canonical extraction row numbers, IDs, and categories. The optimizer excludes all selected validation IDs and rejects any remaining prompt that overlaps the canonical validation set.

Each trial writes the source paths and digests, per-row categories, validation counts, and planned update counts to `split.json`. The enriched variant also records the canonical validation source. The actual update counts are in `training-result.json`, which can also record a partial interval after an interruption.
