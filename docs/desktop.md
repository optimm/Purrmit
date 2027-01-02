# Use the macOS Access desk

[Back to Purrmit](../README.md) · [Alpha desktop quickstart](../packaging/START-HERE.md)

## Build from source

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
go build -o ./bin/purrmit ./cmd/purrmit
./bin/purrmit serve --repo acme/widget --pr 42
```

Launch the desk after starting the broker, or select **Retry connection** if the desk is already showing workspace setup or a disconnected state. The desk shows the broker's configured repository and pull request. Use a worker grant with a [runtime-enabled broker](github.md#run-the-docker-isolation-and-mcp-probe) to start the worker probe.

If the broker was started with `--state DIR`, use the same directory when launching the desk. Passing `--state` selects external broker mode and disables desktop workspace startup. Quit the desk before relaunching with new arguments.

```sh
open './desktop/build/Purrmit.app' --args --state "$HOME/.agent-security-pr43"
```

Run the desktop bridge tests with `(cd desktop && go test ./...)`.

### Reuse GitHub access limits with a profile

Open **Profiles** and choose **New profile**. Give the template a unique name of up to 32 characters. Start with a lowercase letter and use lowercase letters, digits, and hyphens. Choose human-only access for direct reads or delegated workers for agent execution. Then set whether the template allows check results, its maximum lifetime, and its shared request cap. A workspace holds up to 16 profiles.

Profiles are request templates for the trusted workspace operator. The broker supplies the credential reference, either the offline adapter or its configured GitHub App ID. Profiles store no secrets and grant no separate identity or access. Delegated worker sessions require a [runtime-enabled broker](github.md#run-the-docker-isolation-and-mcp-probe).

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

Vault is available with or without a connected workspace. Adding a key leaves the current broker configuration in place. For live access, configure the separate [macOS GitHub pilot](github.md#opt-in-macos-github-pilot) and grant the trusted CLI executable separate access to the Keychain item in Keychain Access.
