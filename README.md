# Agent Security

Agent Security is an offline demo of reviewing and limiting an agent's access to a GitHub pull request.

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
