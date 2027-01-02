# Purrmit

<p align="center">
  <img src="docs/assets/purrmit.png" width="420" alt="Purrmit mascot">
</p>

Purrmit reviews and limits an agent's access to a GitHub pull request. The demo and Docker probe use fake GitHub data and run offline without credentials. A separate, opt-in macOS pilot mode can read one configured GitHub repository through a dedicated GitHub App. It requires the setup and isolation review below. Another macOS pilot supports approved MCP sessions for OpenAI model listing and fixed custom HTTPS API reads.

## macOS alpha

The `v0.1.0-alpha.1` package targets Apple Silicon Macs running macOS 14 or later. The ZIP contains `Purrmit.app`, the standalone `purrmit` CLI, build information, and a quickstart. The executables are ad hoc signed. The app is unnotarized, and Gatekeeper may block it.

Follow the bundled quickstart for the offline demo, then use a dedicated credential to connect Codex CLI or Claude Code with a limited profile. [Alpha quickstart](packaging/START-HERE.md)

To build and verify the ZIP from the current commit, use an Apple Silicon Mac with Go 1.26 or later, Node.js 22.12 or later, and the Xcode Command Line Tools. Run from the repository root.

```sh
./packaging/build-alpha-macos.sh
./packaging/verify-alpha-macos.sh dist/Purrmit-v0.1.0-alpha.1-macos-arm64.zip
```

The build writes the ZIP and its adjacent SHA-256 checksum to `dist/`. The manually dispatched **Build macOS alpha** workflow runs tests, verifies the package, and makes both files available as a workflow artifact.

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

In the second terminal, preview the requested access. By default, the plan includes a pull request reader. `--checks` adds a check reader. A plan can request up to 10 minutes and 6 shared upstream requests. The preview shows the permission diff, effective roles, allowed response fields, deadline, cap, and digest. The approval window starts at preview time.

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

The broker authenticates human commands through the host-only Unix socket and trusts processes running under the same OS account. The broker handles approval, reads, receipts, and revocation. In the default offline mode, reads use fake data.

### Read with a human-only grant

Add `--human-only` to approve direct reads for your OS account. The preview shows a single human role with pull request read access. Add `--checks` to also list checks for the head pinned by the pull request read. The same approval, deadline, and shared request cap apply.

```sh
agent-security plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --human-only --checks
read -r digest
# Use the version shown in the preview.
agent-security plan approve 1 --digest "$digest"
agent-security grant read grant-1
agent-security receipt show grant-1
```

Use `grant read` for human-only grants and `grant run` for grants with worker roles. A read uses the broker's GitHub adapter and starts no worker. It waits for the result and prints the receipt and the plan's allowed fields. Reading with checks uses at least two upstream requests, and each additional page or retry counts against the approved cap. If the read fails, the command exits with an error and the receipt records the attempts. Each grant starts one read, even if the read fails. Use a fresh preview and approval to repeat it. You can revoke a grant from a separate terminal while its read is in progress.

## Use the macOS Access desk

Install Go 1.26 or later, Node.js 22.12 or later, and the Xcode Command Line Tools. From the repository root, build and open the desktop app.

```sh
./desktop/build-macos.sh
open './desktop/build/Purrmit.app'
```

The desk first tries to attach to a running broker in `~/.agent-security`. If none is available, it resumes a previously started desktop workspace or offers **Start offline workspace** on first launch. The offline workspace uses fixture data for `acme/widget` PR #42. It needs no credentials, network access, or worker runtime. The desk runs the broker until quit and stores the workspace ledger in `~/.agent-security-desktop`.

Closing the window hides it and keeps the desk running. Open the shield in the macOS menu bar and choose **Review approvals** to reopen the desk and review the latest pending request. If macOS hides the shield, click **Purrmit** in the Dock to bring it forward, then use the app’s **Access** menu. Choose **Enable notifications** to opt in to generic alerts when the desk observes new pending requests. **Quit** exits the desk and stops its managed broker. External brokers keep running independently.

In **Approvals**, select **New request**, keep **Human-only access** selected, and select **Create preview**. Review the permissions, limits, and digest, then select **Approve access**. The desk opens **Sessions**, where **Read pull request** shows the approved fields. You can revoke the session and review its receipt in **Activity**.

To use an external offline broker, build and start the CLI in a terminal. Leave it running while you use the desk.

```sh
go build -o ./bin/agent-security ./cmd/agent-security
./bin/agent-security serve --repo acme/widget --pr 42
```

Launch the desk after starting the broker, or select **Retry connection** if the desk is already showing workspace setup or a disconnected state. The desk shows the broker's configured repository and pull request. Use a worker grant with a [runtime-enabled broker](#run-the-docker-isolation-and-mcp-probe) to start the worker probe.

If the broker was started with `--state DIR`, use the same directory when launching the desk. Passing `--state` selects external broker mode and disables desktop workspace startup. Quit the desk before relaunching with new arguments.

```sh
open './desktop/build/Purrmit.app' --args --state "$HOME/.agent-security-pr43"
```

Run the desktop bridge tests with `(cd desktop && go test ./...)`.

### Reuse GitHub access limits with a profile

Open **Profiles** and choose **New profile**. Give the template a unique name of up to 32 characters. Start with a lowercase letter and use lowercase letters, digits, and hyphens. Choose human-only access for direct reads or delegated workers for agent execution. Then set whether the template allows check results, its maximum lifetime, and its shared request cap. A workspace holds up to 16 profiles.

Profiles are request templates for the trusted workspace operator. The broker supplies the credential reference, either the offline adapter or its configured GitHub App ID. Profiles store no secrets and grant no separate identity or access. Delegated worker sessions require a [runtime-enabled broker](#run-the-docker-isolation-and-mcp-probe).

In **Approvals**, choose **New request** and select a saved **Access profile**. The access mode is fixed by the profile. You can shorten the lifetime, lower the cap, or omit allowed check results before creating a preview. **Manual request** is also available. Review the profile name and the exact permissions, limits, and digest before approving. Deleting a profile removes it from future requests. Pending previews and issued grants keep the permissions and limits they already carry.

### Store a local credential in Vault

Open **Vault** and choose a credential type in **Local credentials**. Use **OpenAI key or other secret** for OpenAI keys and ordinary secrets. Use **Custom HTTPS API** for a bearer token bound to a GET or HEAD request. Enter a public name using 1 to 63 characters, beginning with a lowercase letter, followed by lowercase letters, digits, underscores, or hyphens. Choose **Add credential…** and enter the value in the native macOS password dialog. Ordinary secrets accept 1 to 4096 UTF-8 bytes. API bearer tokens accept 8 to 2048 bearer-safe ASCII bytes. The secret stays in the macOS user’s default Keychain. Adding an existing name fails.

The desktop lists public names. **Refresh** checks Keychain again. **Remove…** opens a native confirmation. Desktop and CLI items have separate creator access controls. Use the desktop executable for items added in Vault and the same trusted CLI executable for items added from the CLI. Use the creator to remove its items. Vault works without a connected workspace. Saving a credential grants no access.

The local desktop build is ad-hoc signed. Rebuilding or re-signing can change the identity Keychain uses for its access control, even at the same path. Keep the build that enrolled the credentials or remove its entries before replacing it. If the replacement cannot access an old item, enroll the credential again under a new name.

### Set reminders for a local credential

In **Vault → Saved credentials**, choose **Reminders** beside a credential. Set an optional **Expiry date** or **Rotate by date**, then choose **Save reminders**. Use **Clear reminders** to remove both dates. The Vault badge counts each credential once if either date is within 7 days or overdue, using the Mac’s local calendar.

Reminders are shown only in Purrmit. They store the credential name and dates and follow that name if you remove and add it again. They never change, rotate, or block a credential or send notifications.

### Limit local MCP use of a credential

In **Vault → Local credentials**, choose **Usage policy** beside a saved name. Select verified **Codex CLI**, verified **Claude Code**, **Either verified launcher**, or **Block all local MCP use**. Choose the action, a maximum of 1 to 10 upstream attempts, and a maximum of 1 to 15 minutes per session. To require biometric approval, select **Require Touch ID in the managed profile**. Choose **Save policy…** and review the credential name and scope in the native confirmation.

A saved policy blocks manual and unverified MCP sessions for that name. A managed profile must match the allowed launcher and action, fit both limits, and require Touch ID if the policy requires it. Every permitted session still needs human approval. Purrmit checks the policy before dispatch. Previously sent requests can still complete upstream.

Policies are opt-in and stored under `~/.purrmit/credential-policies` for the OS account. They follow the Vault name, including if a credential is removed and added again with the same name. **Reset policy…** requires native confirmation and restores the normal managed-profile and manual approval flows. Install current versions of both the desktop app and any CLI binaries used to connect agents. Older versions can run without enforcing these policies. This control applies to Purrmit’s local MCP entry points and provides no isolation from processes that can act directly on the host.

### Manage a GitHub App key in Vault

Open **Vault**, expand **GitHub App**, enter the decimal GitHub App ID, and choose **Add from PEM…**. Select the GitHub App's RSA private key PEM in the macOS file picker. The desktop validates the PEM locally and adds it to the default Keychain for your macOS user under service `agent-security.github-app` and account equal to the App ID. Keychain items are shared across workspaces for that user. Add preserves an existing item for the same ID. Keep the source PEM out of command arguments, environment variables, repository files, and Docker configuration.

Choose **Verify local key** to check whether the desktop can read a valid RSA private key for that ID. Verification makes no GitHub request and does not verify the App installation, repository, or permissions. **Remove key…** opens a native confirmation and can remove only a key added through the desktop. Manage manually created items in Keychain Access.

Vault is available with or without a connected workspace. Adding a key leaves the current broker configuration in place. For live access, configure the separate [macOS GitHub pilot](#opt-in-macos-github-pilot) and grant the trusted CLI executable separate access to the Keychain item in Keychain Access.

## Store a local secret from the CLI

The CLI vault stores secrets in the macOS user's default Keychain. It requires macOS, cgo enabled, and the Xcode Command Line Tools. Build from the trusted checkout and keep using the same executable path for Keychain access.

```sh
go build -o ./bin/purrmit ./cmd/agent-security
```

Names are public labels that appear in `vault list`. Use 1 to 63 characters, beginning with a lowercase letter, followed by lowercase letters, digits, underscores, or hyphens. The secret must arrive through a pipe. Keep the value out of command arguments, shell history, environment variables, and the repository. For example, pipe from an existing protected file outside the checkout.

```sh
cat /path/to/existing/private-token-file | ./bin/purrmit vault add example-token --stdin
./bin/purrmit vault list
./bin/purrmit vault remove example-token --confirm
```

The vault accepts 1 to 4096 bytes and strips one final LF or CRLF. Adding a name that already exists fails. Listing prints one managed name per line, and removal requires `--confirm`. The vault has no command to display secret values. GitHub App keys use the separate desktop flow above.

## List OpenAI models from an MCP client

On macOS, build the CLI and [store a dedicated OpenAI API key](#store-a-local-secret-from-the-cli) using the same trusted `purrmit` executable. The pilot requires an OpenAI key beginning with `sk-`. The CLI uses its creator access to read the named item from the default Keychain. Use a public name such as `openai-models`.

To use the manual approval flow, configure your local MCP client to run `./bin/purrmit agent models NAME --cap 3 --duration 5m` over stdio, replacing `NAME` with the public credential name. Use the absolute executable path if the client starts outside the checkout. For clients that use `mcpServers` configuration:

```json
{
  "mcpServers": {
    "openai-models": {
      "command": "/absolute/path/to/bin/purrmit",
      "args": ["agent", "models", "openai-models", "--cap", "3", "--duration", "5m"]
    }
  }
}
```

The client discovers one tool, `openai.models.list`, which takes empty arguments. The first call prompts the active macOS console user for approval. The native dialog times out after 30 seconds. Approval grants access to the connected stdio client for this process. Client-supplied names and metadata do not verify its identity. You can set a cap of 1 to 10 upstream attempts, including failures, and a duration from 1 second to 15 minutes. Access ends when the cap is consumed, the approval expires, the session is revoked, or the process stops. A denial ends the MCP session, including a denial after a failed upstream attempt. Use the desktop to revoke an active session, including after removing its Keychain item.

The CLI sends the key only to OpenAI on the fixed `GET https://api.openai.com/v1/models` request, and returns only model IDs to the client. The key stays outside the agent's configuration and tool results. Stdout carries MCP messages. Per-decision metadata goes to stderr on a best-effort basis. Records can be dropped if the reader falls behind. Run the CLI and client on a trusted host. The stdio connection provides no sandbox for a client that can act directly on the host. This pilot has offline test coverage. Live OpenAI and Keychain access remain unverified.

### Monitor and revoke local MCP sessions

In the desktop app, open **Sessions** to see active approvals, including the credential name, action, attempt usage, and deadline. Select **Revoke session…** and confirm in the native dialog. The CLI checks for revocation about every 300 milliseconds and cancels in-flight work on a best-effort basis. Requests already sent can still complete upstream. A process crash can leave a session showing as active until its deadline.

**Activity** opens on a newest-first timeline of recorded local MCP session events. Filter by agent or decision, search session details, or switch to **By session** for expandable request histories. Both views use the existing local activity records. These views work without a connected GitHub workspace broker. Purrmit stores local session metadata under `~/.purrmit/activity` and retains the newest 100 terminal sessions plus up to 32 active sessions. Records contain decisions and attempt counts and omit URLs, request and response bodies, and tokens.

**Activity alerts** reviews retained events from the past 24 hours in either Activity view. It flags at least 3 distinct sessions within 10 minutes for the same launcher and credential with policy, verification, or profile-related denials or closures, at least 8 started attempts in 60 seconds for the same launcher and credential, or both verified and unverified started attempts in 10 minutes for the same credential. Each group shows its latest matching window. Manual MCP clients are unverified and can appear during expected use. Pre-approval denials and events beyond local retention are outside the review. Alerts are advisory and never automatically block requests.

### Connect Codex CLI or Claude Code with a saved profile

In the desktop app, choose **Profiles → Set up an agent** for guided setup with a desktop Vault credential. Choose the launcher, select an integration and choose or add a credential, save permissions, and confirm **Connect…** in the native dialog. Then select **Check setup** to inspect the launcher file. For Claude Code, select the same project for both actions. You can run setup without a GitHub workspace broker. Saved credentials, profiles, and launcher entries remain in place if you leave setup.

In step 2, the **Integration** picker offers OpenAI model listing, the three bearer-token GET templates below, and **Custom HTTPS API** for a user-specified endpoint. The templates prefill a fixed endpoint and one top-level JSON field. Purrmit returns the selected field only on a successful HTTP response. You can omit the field in step 3 to return only the HTTP status. Choosing a template grants no additional permissions.

- **GitHub login** returns the authenticated account’s `login`. [GitHub API reference](https://docs.github.com/en/rest/users/users#get-the-authenticated-user)
- **GitLab.com username** returns the authenticated account’s `username`. [GitLab API reference](https://docs.gitlab.com/api/users/#retrieve-the-current-user)
- **Cloudflare user token verification** returns the top-level `success` flag for the API operation. The token’s active status is a separate field at `result.status`. [Cloudflare API reference](https://developers.cloudflare.com/api/resources/user/subresources/tokens/methods/verify/)

To configure an agent directly from the saved profiles list, use these steps.

1. [Add a credential in desktop Vault](#store-a-local-credential-in-vault). For OpenAI model listing, use a dedicated OpenAI key beginning with `sk-`.
2. In **Profiles**, choose **New agent profile**. Enter a unique profile name under the same naming rules as the Vault. Choose **Codex CLI** or **Claude Code**, select the action and credential, and set a cap of 1 to 10 upstream attempts and a lifetime of 1 to 15 minutes. Saving records the profile under `~/.purrmit/profiles` and grants no access. Agent profiles work without a connected workspace.
3. For a credential added in the desktop Vault, choose **Connect…** on the saved profile. Codex CLI uses `~/.codex/config.toml`, or `config.toml` under an absolute `CODEX_HOME` set in the desktop app’s environment. For Claude Code, choose the project directory to update its `.mcp.json`. Review the profile name, launcher, configuration file and executable path in the native confirmation. The entry contains the absolute path to the running desktop executable and the arguments `["agent", "profile", "NAME"]`. A project may share or commit `.mcp.json`, which will include that local executable path.
4. Restart or reload the launcher after configuring it. If Claude Code prompts to enable the project server, approve it there. Connect saves the MCP entry. Each MCP session still requires native approval on its first tool call. [Claude Code MCP setup](https://code.claude.com/docs/en/mcp#project-scope)

For manual setup, expand **Manual MCP configuration** and copy the snippet. Add the TOML table to the Codex config or merge the JSON server entry under `mcpServers` in the project’s `.mcp.json`. For a credential added from the CLI, use manual setup and set `command` to the absolute path of the same trusted `bin/purrmit` that added it. Keep the desktop app at a stable path. If it moves, remove the old entry before using Connect again or update the command manually.

Use **Check setup** beside a profile to read the same launcher file used by Connect. For Claude Code, select the project to inspect. The check reports whether the entry matches this desktop executable, is missing, or differs. A manual CLI entry uses a different executable path. The file check cannot verify launcher approval or runtime activity. See **Sessions** for recorded activity.

The desktop’s **Remove…** action deletes the saved permission profile. To remove the launcher entry independently, delete the profile’s table under `mcp_servers` in the Codex config or its property under `mcpServers` in `.mcp.json`, then restart or reload the launcher.

Purrmit checks that the selected signed native launcher is its direct parent. Use the native Claude Code executable for Claude Code profiles. Configure the client to launch Purrmit directly. Individual agents, projects, and conversations share the selected launcher identity. The profile fixes the credential, action, cap, and lifetime, and the first tool call in each MCP session requires native approval.

To add biometric approval to a new managed profile, turn on **Require Touch ID** before saving. It is off by default. If the option is unavailable, enroll a fingerprint in **System Settings → Touch ID & Password** on a supported Mac, then refresh **Profiles**. The saved profile shows a **Touch ID required** badge.

The requirement applies to the selected managed Claude Code or Codex CLI profile when Purrmit runs through either the desktop executable or `bin/purrmit`. On the first tool call of each MCP session, Purrmit asks for native approval, then requires a fresh Touch ID check within 30 seconds. Passwords and other fallback methods cannot satisfy this check. If Touch ID is unavailable, canceled, times out, or fails, Purrmit denies the session before dispatch. A [Vault usage policy](#limit-local-mcp-use-of-a-credential) can require this setting on any profile that uses the credential.

Purrmit rechecks the launcher and saved profile before dispatch. Removing a profile through the desktop’s native confirmation stops later dispatches. Requests already in flight can still complete. The profile applies to the `agent profile NAME` invocation. The manual `agent models` command has its own approval flow for credentials without a Vault usage policy.

### Draft setup permissions with local AI

In **Profiles → Set up an agent**, expand **Draft permissions with local AI** in step 1. This experimental assistant supports English requests for Codex CLI or Claude Code, one built-in integration, a cap of 1 to 10 upstream attempts, and a lifetime of 1 to 15 minutes. Start with one of these examples.

- Let Codex list OpenAI models for 5 minutes with 3 attempts.
- Let Claude read the GitHub login for 5 minutes with 3 attempts.
- Let Codex read the GitLab username for 5 minutes with 3 attempts.
- Let Claude verify the Cloudflare token for 5 minutes with 3 attempts.

In the **Local model** panel, choose **Download from Hugging Face** to fetch Qwen3.5 2B Q4_K_M (1.28 GB), or choose **Import GGUF** to select the matching file from your Mac. Purrmit verifies the file and stores it in a private cache, typically `~/Library/Caches/Purrmit/models` on macOS. It verifies the cached file again when you start the model. If verification fails, download or import it again. [Pinned model file](https://huggingface.co/unsloth/Qwen3.5-2B-GGUF/blob/f6d5376be1edb4d416d56da11e5397a961aca8ae/Qwen3.5-2B-Q4_K_M.gguf) · [Benchmark and checksum](benchmarks/local-ai/results/README.md)

Install a trusted build of llama.cpp, for example with `brew install llama.cpp`. Choose **Start model** and confirm the trusted `llama-server` executable in the native prompt. If Purrmit cannot find it, select a trusted local copy. **Stop model** ends the process Purrmit started. Quitting Purrmit also stops that process. Hiding the window or closing the panel leaves it running.

You can still start a trusted llama.cpp server yourself at the same loopback address. Purrmit leaves that server under your control. The panel reports the status of the server Purrmit manages. [Local AI setup guide](benchmarks/local-ai/README.md)

```sh
llama-server -m /path/to/Qwen3.5-2B-Q4_K_M.gguf \
  --host 127.0.0.1 --port 18473 --offline --no-webui --no-mmproj \
  -c 2048 -t 2 -tb 2 -np 1 -ngl auto --threads-http 2 \
  --cache-ram 0 --reasoning off --jinja
```

Model downloads and server starts require explicit action. Purrmit ships without model weights or a server executable, and drafting uses the loopback server. The manual wizard works without the server.

In **Strict wording**, choose **Draft permissions**. Include one supported agent, one action, an attempt cap, and a duration in whole minutes. You can phrase the request as a question, such as “Can Claude Code look up the login for the authenticated GitHub account with two tries for five minutes?” Purrmit asks targeted questions for missing, ambiguous, or out-of-range fields before contacting the model. Edit the full request and choose **Review updated request**. A complete request in supported wording reaches the local server at `127.0.0.1:18473`. A draft appears when the model agrees with Purrmit's independent check of all four values.

Choose **Conversational request** for a natural or incomplete request. For example, “I want to see which models OpenAI offers. Can Codex handle that for me? A cap of three attempts sounds right.” Choose **Send to local model** to submit the original text to the same loopback server. Purrmit uses a limited English vocabulary to screen for potentially sensitive text and may ask you to shorten or reword a request. Keep credentials, Vault labels, profile names, URLs, and unrelated details out of both modes. Run a server you control and trust because it can see the text. Purrmit does not persist request text.

Purrmit can suggest a clearly stated attempt cap or access duration when the model leaves it blank. If a limit is unclear or conflicts with the model’s response, enter the intended value yourself. Review each suggested value and confirm or replace it, then choose **Review confirmed permissions** to check the resulting choices. In either mode, **Use draft** prefills the integration and limits in the usual setup flow. Choose your own credential and profile name, review the Vault policy and Touch ID settings, then save and connect separately. Each MCP session still requires native approval. Use the manual wizard for custom HTTPS endpoints or if drafting fails.

You can review the same draft in a terminal. Pass the request on stdin and close the stream when it is complete. Add `--json` for a structured result with a `ready` or `clarify` status. With `--interpret --json`, the result has a `confirm` status and any unresolved fields are `null`. Confirm the suggested values and fill in missing ones when setting up the profile.

Add `--evidence` to `--interpret --json` to include an `evidence_spans` object keyed by `agent`, `action`, `attempts`, and `minutes`. Each `[start, end)` pair gives zero-based Unicode code point offsets in the original request, after removing one final line ending if present. The output contains offsets without source excerpts. A field without a supported suggestion has an empty list.

```sh
printf '%s\n' 'Could you let Codex list the available models from OpenAI for 5 minutes with 3 attempts?' | purrmit agent draft
printf '%s\n' 'Could Claude tell me who I am signed in as on GitHub? Give it five minutes, please.' | purrmit agent draft --interpret --json --evidence
```

### Read a custom HTTPS API using a saved profile

Choose a public HTTPS endpoint you trust to receive a dedicated bearer token. In **Vault**, select **Custom HTTPS API**, enter the public credential name, and set the GET or HEAD method and endpoint. Confirm the binding in the native dialog, then enter the token in the native password dialog. In the new profile, choose **Read a custom HTTPS API**, select the enrolled name, and enter the exact same method and endpoint. The name, method, endpoint, and selected field are public configuration.

The canonical URL must be at most 200 characters and contain a lowercase public DNS hostname and an explicit path, which can be just `/`. Use letters, digits, hyphens, dots, underscores, and tildes in path segments. Omit query strings, fragments, ports, user info, IP literals, encoded characters, and traversal segments. For an existing CLI workflow, enroll the bound credential using `purrmit vault add-api NAME METHOD URL --stdin` and configure the profile to use that same CLI executable.

The MCP server exposes `api.read` with empty arguments (`{}`). The result’s `data` contains the HTTP status as a string. For GET, you may also select one top-level JSON field using 1 to 64 letters, digits, or underscores, beginning with a letter or underscore. A successful GET can return the selected field as a second string if it is an allowed scalar, such as a boolean, a number, or a short identifier. Invalid projections fail closed. HEAD and GET without a field return status only. The profile fixes the request and caps total upstream attempts, including failures.

Purrmit restricts connections to public addresses and disallows redirects. The endpoint receives the bearer token and controls its response, including the selected field. Only enroll a token and field suitable for that endpoint and client. GET and HEAD can have side effects if the server implements them that way. Use the selected launcher on a trusted host. The local MCP connection has no client sandbox. This flow has offline coverage. Live endpoints and Keychain access remain unverified.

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

With `runtime_image` and `docker_socket` still set from the build, run the automated offline probe from the repository root.

```sh
AGENT_SECURITY_TEST_IMAGE="$runtime_image" AGENT_SECURITY_TEST_SOCKET="$docker_socket" \
  GOMAXPROCS=2 GOPROXY=off go test -p 1 ./cmd/agent-security -run '^TestOfflineDockerPilot$' -count=1 -v
```

The test requires cgo on macOS or Linux and skips unless both variables are set. It creates and cleans up its own broker state, uses the offline fixture, and sets a synthetic host `GITHUB_TOKEN` for the isolation check. It verifies a successful three-role run, denial of the second read when the first uses the full shared cap, and denial of approval and run replays. It also checks CLI output and state files for the canary and fixture response data.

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

## Opt-in macOS GitHub pilot

This path is for a dedicated pilot host and a dedicated macOS user. Before any live run, complete the review checklist below. The scripted workers still run offline. Only the host broker contacts GitHub. This pilot covers mediated calls and does not establish protection against host compromise, container escape, or unmanaged workflow traffic.

Review each item on the dedicated pilot host before enabling live access.

- Verify each worker reaches MCP only through its launcher-attached stream. Confirm direct GitHub access and arbitrary egress fail.
- Inspect worker environment and mounts for credentials, control sockets, and Docker access. Confirm a sibling worker cannot reuse another identity or invoke human approvals through MCP.
- Exercise the human interface and each permitted worker role. Confirm cross-repository and cross-PR requests, coordinator reads, merge actions, altered plans, replayed approvals, expired sessions, and revoked grants are denied. Verify checks stay pinned to the head SHA from the first verified PR read if the PR head changes.
- Race concurrent reads, pages, retries, and revocation against the shared request cap. Reconcile outbound data requests with the receipt. Restart around an interrupted request and confirm uncertain attempts stay charged.
- Confirm redirects, unexpected pages, upstream failures, and partial check data produce denial or `unknown` as appropriate. Check CLI output, agent responses, stored records, and logs for raw payloads or recognizable secrets.

Create a dedicated GitHub App and install it in exactly one selected repository. Grant only read access to **Pull requests** and **Checks**. Record its App ID, the installation ID, and the selected repository's numeric ID. Do not use a personal access token or a shared app credential.

On the dedicated macOS account, [add the key in Vault](#manage-a-github-app-key-in-vault) or use **Keychain Access** to add a **Generic Password** item to the default Keychain with name and service `agent-security.github-app`. For manual setup, set Account to the decimal GitHub App ID and Password to the complete RSA private key PEM, including its `BEGIN` and `END` lines and line breaks. In the item's Access Control settings, grant the reviewed `agent-security` host executable access without prompting. Limit access to trusted executables. Keep the key out of command arguments, environment variables, repository files, and Docker configuration. Keep the executable and its parent directories writable only by the trusted pilot account.

Rebuild the host CLI from the reviewed, trusted checkout with cgo on macOS and a C compiler available before trusting or allowing it to access Keychain. Then build the worker image using the Docker steps above. Use a new, private state directory dedicated to this exact App installation and repository. It binds to the three IDs supplied at startup and must not be reused with offline mode or another GitHub configuration.

```sh
go build -o ./bin/agent-security ./cmd/agent-security
```

Start the broker with all three positive numeric IDs, your dedicated state path, and the worker image and Docker socket settings from the preceding section. Replace the example numbers with the IDs you recorded. Keep this process running under the dedicated pilot account.

```sh
./bin/agent-security --state "$HOME/.agent-security-pilot-widget" serve \
  --repo acme/widget --pr 42 \
  --github-app-id 123456 --github-installation-id 98765432 --github-repository-id 123456789 \
  --runtime-image "$runtime_image" --docker-socket "$docker_socket"
```

In a second terminal, use the same state path. Preview the requested access and inspect the repository, pull request, roles, permission diff, deadline, request cap, and digest. Approve only the exact preview. Reject it otherwise. Use a fresh preview and approval for each run.

```sh
state="$HOME/.agent-security-pilot-widget"
./bin/agent-security --state "$state" plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
# Run the exact approve command printed by the preview, using its version and digest.
./bin/agent-security --state "$state" plan approve 1 --digest '<preview-sha256-digest>'
./bin/agent-security --state "$state" grant run grant-1
./bin/agent-security --state "$state" receipt show grant-1
./bin/agent-security --state "$state" grant revoke grant-1
```

`grant run` starts the scripted probe asynchronously. Keychain lookup is lazy and happens on the first authorized GitHub read, so a Keychain problem appears as a generic upstream failure during the run, not as a startup error. GitHub's installation-token authentication POST is separate from metered data attempts. Data reads, pages, and retries count against the approved cap. Check the receipt until it reaches a terminal status. A failed or uncertain data attempt remains charged. Use a new approval for another run and revoke the grant when finished. The adapter is limited to the configured repository and approved PR/check reads. Check results can remain `unknown` when data is missing, partial, or ambiguous.

To read through the same pilot broker from the host CLI, preview with `--human-only`, approve that version and digest, and use `grant read` with the same pilot state directory and the grant ID from approval. Startup still requires the runtime image and Docker socket settings. The broker applies the same Keychain, repository, and request-cap controls to this read.

If the run reports a generic upstream failure, check the Keychain item name, service, decimal App ID account, full PEM contents, and executable access setting. If startup rejects an ID or state binding, check that all three IDs are positive and that this fresh state path has not been used for another configuration. If Docker cannot launch workers, confirm the socket path, architecture, and locally built image ID. Any Keychain, installation, repository, policy, or durable-state validation failure must stop dispatch. Do not work around it by putting the key in an environment variable or file.
