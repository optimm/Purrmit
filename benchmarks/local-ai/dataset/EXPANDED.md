# Expanded synthetic chat splits

Run from the repository root with Python 3 and the desktop project's Go toolchain available.

```sh
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/training.py
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/holdout.py
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/verify_expanded.py
```

The generators write to the Git-ignored directory `planning/local-ai-data/expanded/`. Use `train/train.jsonl` for training and reserve `eval/test.jsonl` for evaluation. Both directories also have task-specific JSONL files. Each record contains three chat messages with the roles `system`, `user`, and `assistant`. Apply the model's chat template when tokenizing these files.

| Task | Train | Held-out test |
| --- | ---: | ---: |
| Desktop permission draft | 4,000 | 800 |
| Policy classification | 3,000 | 600 |
| Explicit fact extraction | 3,000 | 600 |
| Total | 10,000 | 2,000 |

The two generators use independently authored request families and distinct synthetic policy aliases. Desktop drafts also use disjoint attempt and duration pairs across the two splits. The tasks use the production Go desktop prompt, the policy benchmark prompt with synthetic enrollment substitutions, and the benchmark extraction prompt. Near matches can occur where both splits share action names, budget ranges, and output schemas. These synthetic splits measure generalization across the generated request families. Performance on real user traffic requires a separate evaluation.

The offline verifier checks task and label counts, chat and label schemas, system prompts, policy alias separation, normalized prompt uniqueness across both splits, and overlap with legacy benchmark cases and built-in desktop examples. It checks every desktop label against the production Go input gate via a temporary test overlay. The Go check uses the local toolchain and cached desktop dependencies. It makes no model calls. Policy and extraction checks cover structure and selected facts named in the request. They cannot establish the contextual correctness of every label.
