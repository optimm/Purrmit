# Connect an agent over MCP

[Back to Purrmit](../README.md)

## Store a local secret from the CLI

The CLI vault stores secrets in the macOS user's default Keychain. It requires macOS, cgo enabled, and the Xcode Command Line Tools. Use an [installed Purrmit CLI](../README.md#cli-on-macos-and-linux) or build from a trusted checkout. Keep using the same executable for Keychain access.

```sh
go build -o ./bin/purrmit ./cmd/purrmit
```

Names are public labels that appear in `vault list`. Use 1 to 63 characters, beginning with a lowercase letter, followed by lowercase letters, digits, underscores, or hyphens. The secret must arrive through a pipe. Keep the value out of command arguments, shell history, environment variables, and the repository. For example, pipe from an existing protected file outside the checkout.

```sh
cat /path/to/existing/private-token-file | ./bin/purrmit vault add example-token --stdin
./bin/purrmit vault list
./bin/purrmit vault remove example-token --confirm
```

The vault accepts 1 to 4096 bytes and strips one final LF or CRLF. Adding a name that already exists fails. Listing prints one managed name per line, and removal requires `--confirm`. The vault has no command to display secret values. GitHub App keys use the separate desktop flow above.

## List OpenAI models from an MCP client

On macOS, [store a dedicated OpenAI API key](#store-a-local-secret-from-the-cli) using the same trusted `purrmit` executable. The pilot requires an OpenAI key beginning with `sk-`. The CLI uses its creator access to read the named item from the default Keychain. Use a public name such as `openai-models`.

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

1. [Add a credential in desktop Vault](desktop.md#store-a-local-credential-in-vault). For OpenAI model listing, use a dedicated OpenAI key beginning with `sk-`.
2. In **Profiles**, choose **New agent profile**. Enter a unique profile name under the same naming rules as the Vault. Choose **Codex CLI** or **Claude Code**, select the action and credential, and set a cap of 1 to 10 upstream attempts and a lifetime of 1 to 15 minutes. Saving records the profile under `~/.purrmit/profiles` and grants no access. Agent profiles work without a connected workspace.
3. For a credential added in the desktop Vault, choose **Connect…** on the saved profile. Codex CLI uses `~/.codex/config.toml`, or `config.toml` under an absolute `CODEX_HOME` set in the desktop app’s environment. For Claude Code, choose the project directory to update its `.mcp.json`. Review the profile name, launcher, configuration file and executable path in the native confirmation. The entry contains the absolute path to the running desktop executable and the arguments `["agent", "profile", "NAME"]`. A project may share or commit `.mcp.json`, which will include that local executable path.
4. Restart or reload the launcher after configuring it. If Claude Code prompts to enable the project server, approve it there. Connect saves the MCP entry. Each MCP session still requires native approval on its first tool call. [Claude Code MCP setup](https://code.claude.com/docs/en/mcp#project-scope)

For manual setup, expand **Manual MCP configuration** and copy the snippet. Add the TOML table to the Codex config or merge the JSON server entry under `mcpServers` in the project’s `.mcp.json`. For a credential added from the CLI, use manual setup and set `command` to the absolute path of the same trusted `bin/purrmit` that added it. Keep the desktop app at a stable path. If it moves, remove the old entry before using Connect again or update the command manually.

Use **Check setup** beside a profile to read the same launcher file used by Connect. For Claude Code, select the project to inspect. The check reports whether the entry matches this desktop executable, is missing, or differs. A manual CLI entry uses a different executable path. The file check cannot verify launcher approval or runtime activity. See **Sessions** for recorded activity.

The desktop’s **Remove…** action deletes the saved permission profile. To remove the launcher entry independently, delete the profile’s table under `mcp_servers` in the Codex config or its property under `mcpServers` in `.mcp.json`, then restart or reload the launcher.

Purrmit checks that the selected signed native launcher is its direct parent. Use the native Claude Code executable for Claude Code profiles. Configure the client to launch Purrmit directly. Individual agents, projects, and conversations share the selected launcher identity. The profile fixes the credential, action, cap, and lifetime, and the first tool call in each MCP session requires native approval.

To add biometric approval to a new managed profile, turn on **Require Touch ID** before saving. It is off by default. If the option is unavailable, enroll a fingerprint in **System Settings → Touch ID & Password** on a supported Mac, then refresh **Profiles**. The saved profile shows a **Touch ID required** badge.

The requirement applies to the selected managed Claude Code or Codex CLI profile when Purrmit runs through either the desktop executable or `bin/purrmit`. On the first tool call of each MCP session, Purrmit asks for native approval, then requires a fresh Touch ID check within 30 seconds. Passwords and other fallback methods cannot satisfy this check. If Touch ID is unavailable, canceled, times out, or fails, Purrmit denies the session before dispatch. A [Vault usage policy](desktop.md#limit-local-mcp-use-of-a-credential) can require this setting on any profile that uses the credential.

Purrmit rechecks the launcher and saved profile before dispatch. Removing a profile through the desktop’s native confirmation stops later dispatches. Requests already in flight can still complete. The profile applies to the `agent profile NAME` invocation. The manual `agent models` command has its own approval flow for credentials without a Vault usage policy.

### Draft setup permissions with local AI

In **Profiles → Set up an agent**, expand **Draft permissions with local AI** in step 1. This experimental assistant supports English requests for Codex CLI or Claude Code, one built-in integration, a cap of 1 to 10 upstream attempts, and a lifetime of 1 to 15 minutes. Start with one of these examples.

- Let Codex list OpenAI models for 5 minutes with 3 attempts.
- Let Claude read the GitHub login for 5 minutes with 3 attempts.
- Let Codex read the GitLab username for 5 minutes with 3 attempts.
- Let Claude verify the Cloudflare token for 5 minutes with 3 attempts.

In the **Local model** panel, choose **Download from Hugging Face** to fetch Qwen3.5 2B Q4_K_M (1.28 GB), or choose **Import GGUF** to select the matching file from your Mac. Purrmit verifies the file and stores it in a private cache, typically `~/Library/Caches/Purrmit/models` on macOS. It verifies the cached file again when you start the model. If verification fails, download or import it again. [Pinned model file](https://huggingface.co/unsloth/Qwen3.5-2B-GGUF/blob/f6d5376be1edb4d416d56da11e5397a961aca8ae/Qwen3.5-2B-Q4_K_M.gguf) · [Benchmark and checksum](../benchmarks/local-ai/results/README.md)

Install a trusted build of llama.cpp, for example with `brew install llama.cpp`. Choose **Start model** and confirm the trusted `llama-server` executable in the native prompt. If Purrmit cannot find it, select a trusted local copy. **Stop model** ends the process Purrmit started. Quitting Purrmit also stops that process. Hiding the window or closing the panel leaves it running.

You can still start a trusted llama.cpp server yourself at the same loopback address. Purrmit leaves that server under your control. The panel reports the status of the server Purrmit manages. [Local AI setup guide](../benchmarks/local-ai/README.md)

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
