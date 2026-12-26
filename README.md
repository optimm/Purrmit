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

The broker authenticates human commands through the host-only Unix socket and trusts processes running under the same OS account. Approval, receipts, and revocation are available through the local broker. The human CLI makes no GitHub requests and exposes no agent action interface yet.
