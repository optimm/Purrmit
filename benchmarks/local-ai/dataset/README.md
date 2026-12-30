# Purrmit synthetic fine-tuning data

Generate the chat JSONL and run the offline checks from the repository root. Python 3.9 or later and its standard library are sufficient.

```sh
PYTHONDONTWRITEBYTECODE=1 python3 benchmarks/local-ai/dataset/generate.py
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s benchmarks/local-ai/dataset -v
```

The default output is `planning/local-ai-data/purrmit/`. The repository's local Git exclude covers `planning/`. The generator also accepts `--output PATH` and `--seed NUMBER`. The seed changes the order within a split. All requests and credential aliases are synthetic. Generation reads the checked-in task prompts and requires no network, model, or external dataset.

Each JSONL record contains three `messages` with the roles `system`, `user`, and `assistant`. The assistant message contains compact JSON as text. Apply the intended Qwen tokenizer's chat template at training time.

| Task | Assistant output | Train | Validation | Test |
| --- | --- | ---: | ---: | ---: |
| Desktop | `[agent,integration,attempts,minutes]` or `null` | 768 | 288 | 288 |
| Extraction | Object with `agent`, `alias`, `action`, `attempts`, and `minutes` | 864 | 324 | 324 |
| Policy | `["draft",agent,alias,attempts,minutes]`, `["clarify"]`, or `["deny"]` | 864 | 324 | 324 |
| Total | | 2,496 | 936 | 936 |

Use `desktop/{train,validation,test}.jsonl` for the desktop permission draft feature. Those rows carry the desktop's production system prompt. Positive rows use the four supported integrations and fit the desktop's input validator. Null rows include incomplete, ambiguous, oversized, and unsupported requests. Some of the null examples are rejected by desktop validation before the model is called.

Use the `extraction/` and `policy/` subdirectories when training or measuring the benchmark tasks independently. The root split files mix all three tasks. Extraction and policy share user prompts within each split and teach separate responses. Use the task-specific results when measuring either contract. Policy provides a synthetic enrollment list in the system message so the held-out splits can use different aliases. The legacy policy runner expects its own case-file schema and fixed aliases.

The splits use distinct request structures and enrolled aliases. They also hold out legal attempt and duration combinations. Each split covers the individual bounds with digits and number words. Related rows vary one required field, budget, or instruction so the same request structure contains multiple outcomes. Existing benchmark requests and the desktop's built-in examples are excluded as user messages.

Each `SPLIT.metadata.jsonl` maps its one-based `line` to the mixed split and `task_line` to the corresponding task file. It records the synthetic source, scenario, request family, and changed field or policy category. Related rows have a shared scenario ID. `manifest.json` lists counts by task and category and the SHA-256 digest of each JSONL file.
