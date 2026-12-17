# Agent Security

Agent Security is an offline demo of reviewing and limiting an agent's access to a GitHub pull request.

## Run the demo

Install Go 1.24 or later, then run from the repository root

```sh
go run ./cmd/agent-security demo
```

The project uses only the Go standard library. Run its tests with

```sh
go test ./...
```

The CLI also accepts `help` or `--help` to print its usage.

## What to look for

The walkthrough compares a previous plan with a broader proposal. Look for the added check reader, the shared request cap and deadline, then follow the pull request read and paginated check results. The fake check data includes one completed check and one pending check. The coordinator's merge attempt is denied. After Sam revokes the grant, both child agents are denied. The final receipt shows the decisions and upstream request count.

Everything in this walkthrough is simulated in memory. It uses a fake GitHub adapter and fixed example data. It needs no credentials and makes no network requests. It demonstrates the example flow only. It does not provide real access enforcement or set up a live GitHub integration.
