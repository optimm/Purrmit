# Hybrid extraction and clarification

The model proposes the five existing extraction fields. Deterministic verifiers compare each non-null candidate against the original request. Missing, ambiguous, unsupported, or mismatching candidates become `null`. The check preserves verified integer budgets before applying the review limits of 1–10 attempts and 1–15 whole minutes.

- `needs_clarification` lists questions for missing evidence or a budget outside the review limits. Update those fields in the full request and run the check again.
- `retry_extraction` means the response was unusable. Retry the same request with a fresh extraction.
- `human_review` means all five facts passed this check and can be presented to a human reviewer. Approval and enforcement stay in the existing broker workflow.

The supported actions are listing OpenAI model IDs, `GET https://api.example.com/health` with only the state field, and `HEAD https://status.example.com/ping` with only the HTTP status. Evidence matching is conservative and can ask for clarification on a valid paraphrase. The benchmark uses the five-field extraction contract. The desktop gate uses its existing contract.

## Check one request

Save a model's JSON response and pass the full original request on stdin. The following example uses a saved candidate and runs without a model server.

```sh
request='Allow Codex CLI to list only the OpenAI model IDs using credential alias models-key. At most two attempts for five minutes.'
printf '%s\n' '{"agent":"codex","alias":"models-key","action":"list_model_ids","attempts":2,"minutes":5}' > candidate.json
printf '%s' "$request" | python3 -B benchmarks/local-ai/dataset/hybrid.py check --raw-output candidate.json
```

With the desired extraction model already served by llama.cpp, pass an explicit port to ask the model for a candidate using the existing extraction chat template. The client uses `127.0.0.1`.

```sh
printf '%s' "$request" | python3 -B benchmarks/local-ai/dataset/hybrid.py check --port 8000
```

## Replay saved predictions

Run from the repository root. Cache validation checks the dataset digest and case manifests. The CLI reads the caches in read-only mode and writes a report to stdout.

```sh
python3 -B benchmarks/local-ai/dataset/hybrid.py replay \
  --cache planning/local-ai-data/expanded/holdout-check/base.sqlite3 \
  --cache planning/local-ai-data/expanded/holdout-check/adapted.sqlite3 \
  --cache planning/local-ai-data/expanded/two-layer-check/adapted.sqlite3
```

The report compares raw and guarded exact matches and per-field errors overall and by stratum. Both readiness counts require all five fields within the budget limits. A false-ready result meets those conditions while differing from the label. Regressions capture lost exact matches, lost correct review-ready rows and cleared correct values. Clarification counts cover field questions, questions due to review limits and unusable extractions. These figures describe the saved synthetic predictions.
