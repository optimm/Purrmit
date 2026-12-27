# Agent Security

Agent Security reviews and limits an agent's access to a GitHub pull request. The demo uses fake GitHub data and the human controls run offline. No credentials are required.

## Run the demo

Install Go 1.24 or later, then run from the repository root

```sh
go run ./cmd/agent-security demo
```

The default demo keeps its ledger in memory. For a persistent SQLite ledger, use a new file path on Unix with cgo enabled and a C compiler installed.

```sh
go run ./cmd/agent-security demo --db ./demo.sqlite
```

Each file holds one root grant and its receipt. The ledger records approval, decisions, shared usage, and revocation. It leaves upstream response payloads out of the database. If a process stops before an upstream attempt's outcome is known, the attempt stays charged. Choose a new path for each run because the command refuses existing files.

Run the tests with

```sh
go test ./...
```

The CLI also accepts `help` or `--help` to print its usage.

## What to look for

The walkthrough compares a previous plan with a broader proposal. Look for the added check reader, the shared request cap and deadline, then follow the pull request read and paginated check results. The fake check data includes one completed check and one pending check. The coordinator's merge attempt is denied. After Sam revokes the grant, both child agents are denied. The final receipt shows the decisions and upstream request count.

Both modes run offline with a fake GitHub adapter and fixed example data. The walkthrough needs no credentials and makes no GitHub requests.

## Review a plan and manage a grant

The human CLI runs on macOS or Linux with Go 1.24 or later, cgo enabled, and a C compiler installed. Build the binary from the repository root.

```sh
go build -o ./bin/agent-security ./cmd/agent-security
```

In the first terminal, start the broker for one repository and pull request. Run the commands from the repository root in both terminals. Leave the broker running while you use the second terminal. Ctrl-C or SIGTERM shuts it down.

```sh
./bin/agent-security serve --repo acme/widget --pr 42
```

In the second terminal, preview the requested access. The plan always includes a pull request reader. `--checks` adds a check reader. A plan can request up to 10 minutes and 6 shared upstream requests. The preview shows the permission diff, effective roles, allowed response fields, deadline, cap, and digest. The approval window starts at preview time.

```sh
export PATH="$PWD/bin:$PATH"
agent-security plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
```

Review the preview and run one of the decision commands it prints. Each uses the exact version and SHA-256 digest shown in the preview. The example below uses version `1`. If entering it by hand, paste the digest when `read` waits for input. Make a fresh preview if you restart the broker before deciding.

```sh
read -r digest
agent-security plan approve 1 --digest "$digest"
# To reject instead, run agent-security plan reject 1 --digest "$digest"
```

If you approve the plan, use the grant ID from the receipt to inspect or revoke it. Approving version `1` issues `grant-1`.

```sh
agent-security receipt show grant-1
agent-security grant revoke grant-1
agent-security receipt show grant-1
```

The Unix socket and SQLite ledger live in `~/.agent-security` by default. Keep the state directory private and outside Git. The broker can create the directory with mode `0700` if its parent exists. For a different pull request, put `--state DIR` before the command in both terminals and use the same distinct directory for that pull request's `serve` and client commands. For example, `--state "$HOME/.agent-security-pr43"` selects a separate state directory for PR 43.

The broker authenticates human commands through the host-only Unix socket and trusts processes running under the same OS account. Approval, receipts, and revocation are available through the local broker. The human CLI makes no GitHub requests.

## Run the Docker isolation and MCP probe

Use a local Linux Docker engine, including Docker Desktop's Linux engine on macOS. Build the host CLI as above. This caches the Go dependencies for the offline worker build. Set `docker_socket` to that engine's absolute Unix socket path and set `worker_arch` to `arm64` or `amd64` to match the engine.

On macOS with OrbStack, set `docker_socket` to `$HOME/.orbstack/run/docker.sock`. If `docker` is missing from `PATH`, run `export PATH="/Applications/OrbStack.app/Contents/MacOS/xbin:$PATH"` in the terminal that builds the image and starts the broker.

```sh
docker_socket=/var/run/docker.sock
worker_arch=arm64
runtime_image=$(
  set -eu
  worker_tag=agent-security-worker:offline
  worker_context=$(mktemp -d)
  trap 'rm -rf "$worker_context"' EXIT
  CGO_ENABLED=0 GOOS=linux GOARCH="$worker_arch" GOMAXPROCS=2 GOPROXY=off GOTOOLCHAIN=local \
    go build -trimpath -buildvcs=false -o "$worker_context/agent-security" ./cmd/agent-security
  cp packaging/worker.Dockerfile "$worker_context/Dockerfile"
  docker --host "unix://$docker_socket" build --network none --pull=false \
    --platform "linux/$worker_arch" --tag "$worker_tag" "$worker_context" >&2
  docker --host "unix://$docker_socket" image inspect --format '{{.Id}}' "$worker_tag"
)
```

The Dockerfile uses `scratch` and builds from only the worker binary. Use the image ID produced by this build from the trusted checkout. The broker accepts only a full local `sha256:` image ID and an explicit Docker socket path. It runs the image with pulls disabled.

In the first terminal, start the runtime-enabled broker with a fresh state directory.

```sh
./bin/agent-security --state "$HOME/.agent-security-runtime" serve --repo acme/widget --pr 42 \
  --runtime-image "$runtime_image" --docker-socket "$docker_socket"
```

In the second terminal, preview and approve the plan, then start the probe with the grant ID from approval. Run the exact approval command printed in your preview, or paste the digest into `read` below. With `--checks`, allow at least two requests for the scripted PR and checks calls. Without `--checks`, the PR reader uses one request.

```sh
export PATH="$PWD/bin:$PATH"
state="$HOME/.agent-security-runtime"
agent-security --state "$state" plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
read -r digest
agent-security --state "$state" plan approve 1 --digest "$digest"
agent-security --state "$state" grant run grant-1
agent-security --state "$state" receipt show grant-1
```

`grant run` starts the probe asynchronously. Repeat `receipt show` while the runtime state is `running`. A `completed` run shows the verified roles and the audited calls to the fake GitHub adapter. A `failed` run shows a reason. A `used` status after restarting the broker means the durable record shows the grant already started a run. Each grant starts the probe once, including grants with failed runs. Use a new preview and approval for a repeat run. Revocation and expiration still apply to the grant.

The launcher starts one container per role with `--network none`, a read-only root, no capabilities, no-new-privileges, and no host mounts. Before starting MCP, each worker verifies its UID and GID, process restrictions, root filesystem, environment, Docker socket paths, loopback-only network, and lack of an external IPv4 route. The route check sends no packets.

The scripted client speaks MCP 2025-11-25 over an abstract Unix socket inside its container's network namespace. The relay accepts a single peer and checks its process ID, UID, and GID before forwarding newline-delimited JSON-RPC over launcher-attached stdio. The broker derives the caller's role and grant from that attached session.

Each script discovers its scoped actions and reads a summary of its approved plan. The coordinator delegates to the approved children, and each reader calls its one scoped GitHub read against the broker's offline fixture data. The script stops on a non-success decision. An explicit plan proposal from a coordinator client ends the current run and opens a human review. A `needs_approval` receipt shows the proposed permission diff, version, digest, and the same approve and reject commands as the human plan preview.
