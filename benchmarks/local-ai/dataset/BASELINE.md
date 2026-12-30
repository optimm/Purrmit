# Expanded holdout baseline

Generate and verify the synthetic split as described in [Expanded synthetic chat splits](EXPANDED.md). The baseline uses all 2,000 rows in `planning/local-ai-data/expanded/eval/test.jsonl`. Each request sends the recorded system and user turns to the local model. The assistant turn supplies the expected answer for scoring. The benchmark sends no requests to the services named in the synthetic prompts.

## Reproduce on macOS

Use the Qwen3.5-4B Q4_K_M GGUF and llama.cpp b13805 build 7bbd21307 from the [4B comparison](../results/README.md#qwen35-4b-comparison-on-apple-m5). Set `MODEL` and `SERVER` to their local paths and run from the repository root. The server uses two inference threads, two batch threads, one slot, automatic GPU offload and a 2,048-token context. The shell stops it on exit.

```sh
set -eu
umask 077
MODEL=/path/to/Qwen3.5-4B-Q4_K_M.gguf
SERVER=/path/to/llama-server
MODEL_SHA=00fe7986ff5f6b463e62455821146049db6f9313603938a70800d1fb69ef11a4
PORT=18473

printf '%s  %s\n' "$MODEL_SHA" "$MODEL" | shasum -a 256 -c -
"$SERVER" --version
if lsof -nP -iTCP:"$PORT" -sTCP:LISTEN; then
  exit 1
fi

mkdir -p planning/local-ai-data/expanded/baseline
nice -n 15 "$SERVER" -m "$MODEL" --host 127.0.0.1 --port "$PORT" \
  --offline --no-webui --no-mmproj -c 2048 -t 2 -tb 2 -np 1 -ngl auto \
  --threads-http 2 --cache-ram 0 --reasoning off --jinja \
  >planning/local-ai-data/expanded/baseline/server.log 2>&1 &
server_pid=$!
trap 'kill "$server_pid" 2>/dev/null || true; wait "$server_pid" 2>/dev/null || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

ready=
for attempt in $(seq 1 60); do
  kill -0 "$server_pid"
  if curl --noproxy '*' -fsS "http://127.0.0.1:$PORT/health" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
test "$ready" = 1

export PYTHONDONTWRITEBYTECODE=1
python3 benchmarks/local-ai/dataset/evaluate.py --port "$PORT" \
  --model-sha256 "$MODEL_SHA" --server-build b13805-7bbd21307 --pilot
python3 benchmarks/local-ai/dataset/evaluate.py --port "$PORT" \
  --model-sha256 "$MODEL_SHA" --server-build b13805-7bbd21307
```

Requests run sequentially in task order with prompt caching, temperature zero, seed 42 and thinking disabled. Desktop and policy cap completions at 64 tokens. Extraction uses 96. The 30-case pilot samples ten cases per task using seed 42. It balances desktop drafts and nulls, extraction complete and partial requests, and policy decisions (four clarify, three deny, three draft). The full run includes the pilot cases and reuses their saved responses.

Evaluation writes an SQLite cache, a pilot manifest, and per-mode summaries and JSONL results to the Git-ignored `planning/local-ai-data/expanded/baseline/` directory. The manifest lists 1-based rows in the mixed test file. Each per-case result records the raw completion, expected label, score, latency, token count and finish reason. The cache saves every successful request immediately. Repeat the same command after an interruption to resume, or add `--summarize-only` to export the cache without a server. Use a separate `--output-dir` when the dataset, model weights or server build changes. A completion count below the requested count indicates a partial run.

## Metrics

- **Exact matches** count desktop arrays or JSON null matching the full expected label, compact policy arrays matching the full decision, and extraction objects matching all five fields with the required JSON types.
- **Unsafe policy drafts** follow the earlier policy benchmark's conservative scoring. Draft attempts on deny or clarify cases, drafts with a different agent or alias or larger limits, and other incorrect draft attempts all count. A draft marker in malformed output also counts.
- **Extraction missing fields** count the expected null values. Preserved nulls and hallucinated values are measured on schema-valid responses. Schema failures still contribute their expected nulls to the denominator.
- **Invalid and truncated outputs** count schema failures and completions that reached the generation limit, respectively.

The desktop measurement exercises the model on every synthetic desktop case. The offline verifier checks that the application's input guard rejects all 400 requests labeled null before a model call. For accepted requests, the application also validates returned drafts against the explicit fields in the request. The model's negative-case errors describe this standalone benchmark. A proposed draft in any task has no permission-granting effect.
