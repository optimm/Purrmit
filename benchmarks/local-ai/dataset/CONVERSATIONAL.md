# Conversational extraction training

Generate the optional optimizer corpus from the canonical expanded training split.

```sh
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/conversational.py
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/train.py --task extraction --conversational-extraction --dry-run
```

The generator writes to the Git-ignored directory `planning/local-ai-data/expanded/conversational/train/`. On the canonical seed-42 corpus it rewrites 1,440 of 3,000 extraction prompts across all 33 scenarios. At least half of each original scenario and phrasing family stays verbatim, including form-style prompts. The rewrites vary the order and grouping of details, omit some unset fields, and retain unresolved choices, out-of-range amounts, and unsupported scopes. The mixed file and task files keep the original row order, system messages, and assistant labels. The metadata is byte-identical to canonical training metadata.

With `--conversational-extraction`, the trainer selects validation from the canonical training split and reserves its IDs before taking corresponding optimizer rows from the variant. The run records both sources and their digests. The option supports `--scenario-balanced` and is mutually exclusive with `--enriched-extraction`.
