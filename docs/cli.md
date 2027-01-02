# Use the Purrmit CLI

[Back to Purrmit](../README.md)

## Review a plan and manage a grant

Use an [installed Purrmit CLI](../README.md#cli-on-macos-and-linux), or build it from the repository root with Go 1.24 or later, cgo enabled, and a C compiler.

```sh
go build -o ./bin/purrmit ./cmd/purrmit
```

If you built from source, put the binary on your path in both terminals with `export PATH="$PWD/bin:$PATH"` from the repository root. In the first terminal, start the broker for one repository and pull request. Leave the broker running while you use the second terminal. Ctrl-C or SIGTERM shuts it down.

```sh
purrmit serve --repo acme/widget --pr 42
```

In the second terminal, preview the requested access. By default, the plan includes a pull request reader. `--checks` adds a check reader. A plan can request up to 10 minutes and 6 shared upstream requests. The preview shows the permission diff, effective roles, allowed response fields, deadline, cap, and digest. The approval window starts at preview time.

```sh
purrmit plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
```

Review the preview and run one of the decision commands it prints. Each uses the exact version and SHA-256 digest shown in the preview. The example below uses version `1`. If entering it by hand, paste the digest when `read` waits for input. Make a fresh preview if you restart the broker before deciding.

```sh
read -r digest
purrmit plan approve 1 --digest "$digest"
# To reject instead, run purrmit plan reject 1 --digest "$digest"
```

If you approve the plan, use the grant ID from the receipt to inspect or revoke it. Approving version `1` issues `grant-1`.

```sh
purrmit receipt show grant-1
purrmit grant revoke grant-1
purrmit receipt show grant-1
```

The Unix socket and SQLite ledger live in `~/.agent-security` by default. Keep the state directory private and outside Git. The broker can create the directory with mode `0700` if its parent exists. For a different pull request, put `--state DIR` before the command in both terminals and use the same distinct directory for that pull request's `serve` and client commands. For example, `--state "$HOME/.agent-security-pr43"` selects a separate state directory for PR 43.

The broker authenticates human commands through the host-only Unix socket and trusts processes running under the same OS account. The broker handles approval, reads, receipts, and revocation. In the default offline mode, reads use fake data.

### Read with a human-only grant

Add `--human-only` to approve direct reads for your OS account. The preview shows a single human role with pull request read access. Add `--checks` to also list checks for the head pinned by the pull request read. The same approval, deadline, and shared request cap apply.

```sh
purrmit plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --human-only --checks
read -r digest
# Use the version shown in the preview.
purrmit plan approve 1 --digest "$digest"
purrmit grant read grant-1
purrmit receipt show grant-1
```

Use `grant read` for human-only grants and `grant run` for grants with worker roles. A read uses the broker's GitHub adapter and starts no worker. It waits for the result and prints the receipt and the plan's allowed fields. Reading with checks uses at least two upstream requests, and each additional page or retry counts against the approved cap. If the read fails, the command exits with an error and the receipt records the attempts. Each grant starts one read, even if the read fails. Use a fresh preview and approval to repeat it. You can revoke a grant from a separate terminal while its read is in progress.
