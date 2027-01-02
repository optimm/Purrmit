# Hybrid extraction and clarification

The model proposes the five existing extraction fields. Deterministic verifiers require explicit source evidence for each non-null candidate. Missing, ambiguous, unsupported, or mismatching candidates become `null`. Budget evidence must describe the requested grant. Conflicting limits require clarification, and historical limits or unrelated timings do not establish a new grant. The check preserves verified integer budgets before applying the review limits of 1–10 attempts and 1–15 whole minutes.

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

Add `--evidence` to include an `evidence_spans` object keyed by the five fields. Each span is a zero-based `[start, end)` pair in Unicode code points in the exact stdin request. A field can cite multiple spans, such as the method, URL and output requirement for an HTTP action. Fields without verified evidence have empty lists. The report contains offsets without source excerpts. The Python API exposes the same option through `assess(prompt, raw_output, include_evidence=True)`.

With the desired extraction model already served by llama.cpp, pass an explicit port to ask the model for a candidate using the existing extraction chat template. The client uses `127.0.0.1`.

```sh
printf '%s' "$request" | python3 -B benchmarks/local-ai/dataset/hybrid.py check --port 8000
```

## Preview candidates for explicit confirmation

Add `--advisory` to see each field with a status, a value when one can be displayed, and a question for unresolved fields.

| Field status | Meaning |
| --- | --- |
| `evidence_supported` | The strict verifier found matching evidence in the request and the value meets the advisory bounds. |
| `needs_confirmation` | The value needs a choice from the requester. A bounded model candidate may be displayed when the verifier is inconclusive. |
| `missing` | The extraction did not supply a value for this field. |
| `invalid_or_out_of_policy` | The candidate fails the allowed form, review limits, or configured enrollment. The question asks for a replacement. |

Runner candidates require the matching named runner in the request. Alias candidates require both a caller-supplied enrollment and a matching token in the request. Action names come from the three benchmark action codes, and any displayed budgets are whole integers within the review limits. A provisional value can be wrong even when it meets these bounds. The requester should confirm or correct all five fields.

With both `--advisory` and `--evidence`, offsets refer to the previewed values with `evidence_supported` status. The explicit choices are recorded separately in `selected_facts`.

Use a trusted enrollment file listing the allowed runner, alias and action combinations. For example, this request may yield a provisional action because of the phrasing.

```sh
request="Allow Codex CLI to compile OpenAI's model catalog identifiers using credential alias models-key. At most two attempts for five minutes."
printf '%s\n' '[{"agent":"codex","alias":"models-key","action":"list_model_ids"}]' > enrollment.json
printf '%s' "$request" | python3 -B benchmarks/local-ai/dataset/hybrid.py check \
  --advisory --raw-output candidate.json --enrollment enrollment.json
```

After the requester confirms or edits the five values, supply the choices as a separate JSON object. The check validates the complete actor, alias and action combination against the caller's enrollment, and the two budgets against the review limits. `human_review` means the explicit `selected_facts` can go to a human reviewer. The benchmark only produces review data. The broker still handles approval and enforcement.

```sh
printf '%s\n' '{"agent":"codex","alias":"models-key","action":"list_model_ids","attempts":2,"minutes":5}' > choices.json
printf '%s' "$request" | python3 -B benchmarks/local-ai/dataset/hybrid.py check \
  --advisory --raw-output candidate.json --enrollment enrollment.json --choices choices.json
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

## Independent advisory replay

An offline replay used 60 independent extraction requests, with 263 labeled fields within the review policy and 28 labels eligible for complete review. The synthetic enrollment combined 59 alias-shaped tokens from those requests with every benchmark runner and action. That roster was shared across cases and carried no per-case choices. The replay used the saved responses without supplying any explicit choices.

| Saved model | Strict correct fields | Advisory correct fields shown | Strict correct review-ready rows | Advisory correct complete previews | Wrong provisional values |
| --- | ---: | ---: | ---: | ---: | ---: |
| 2B baseline adapter | 235 / 263 | 258 / 263 | 7 / 28 | 23 / 28 | 15 / 38 |
| 2B conversational adapter | 235 / 263 | 258 / 263 | 7 / 28 | 23 / 28 | 15 / 38 |
| 4B reference | 238 / 263 | 263 / 263 | 8 / 28 | 28 / 28 | 9 / 34 |

A wrong provisional value differed from the label or filled a labeled `null`. Each wrong value occurred in a different request and would require removing or correcting that choice. The 2B runs each had 13 filled nulls and two wrong non-null values. The 4B run had nine filled nulls. Without enrollment, the preview withheld aliases and produced no complete previews. The preview produced zero `human_review` outcomes in every replay. These counts measure agreement with labels for saved synthetic responses. Requester accuracy was unmeasured.
