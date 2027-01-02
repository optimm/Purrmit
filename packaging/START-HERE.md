# Purrmit v0.1.0-alpha.1

This alpha ZIP targets Apple Silicon Macs running macOS 14 or later. It contains `Purrmit.app`, the `purrmit` command-line executable, this guide, and `VERSION.txt` with build information. Extract the ZIP and keep the app at a stable path, such as in your Applications folder. Both executables are ad hoc signed. The app is unnotarized, and macOS Gatekeeper may block it. If it does, stop and contact whoever supplied the ZIP.

## Start offline

1. Open **Purrmit.app**. On first launch, select **Start offline workspace**. The demo uses a fixture for `acme/widget` PR #42 and needs no account, credential, agent, or network connection. If a broker is already running in the default workspace, the app may attach to it. Confirm that the workspace is offline before continuing.
2. In **Approvals**, select **New request**. Keep **Human-only access** selected and choose **Create preview**. Review the repository, permissions, lifetime, and attempt cap, then select **Approve access**.
3. In **Sessions**, select **Read pull request**. Review the fixture results, revoke the grant, and open **Activity** to see the receipt.

For the terminal walkthrough, change to the extracted folder and run these commands.

```sh
./purrmit --version
./purrmit demo
```

The walkthrough uses fixture data and shows an approval, a shared request budget, a denied merge, and revocation. Its ledger stays in memory by default.

## Try a real read with Codex CLI or Claude Code

Use a trusted Mac with the signed native **Codex CLI** or **Claude Code** already installed. Purrmit verifies the selected launcher as its direct parent. For this example, use a dedicated OpenAI API key beginning with `sk-` from a test project. The call reaches OpenAI and returns only model IDs.

1. In **Profiles → Set up an agent**, select your launcher. Choose **OpenAI models** and add the key under a public label such as `alpha-openai`. Enter the key only in the native macOS password dialog. The app stores it in your Keychain.
2. Name the profile, for example `alpha-models`. Set **Upstream attempt cap** to **2** and **Session lifetime** to **2 minutes**, then select **Save profile**. This leaves one attempt after the first successful read so you can try revocation while the session is active.
3. Select **Connect…** and review the profile, executable path, and launcher configuration file in the native confirmation. For Claude Code, choose a test project. Select **Next** and **Check setup**. For Claude Code, select the same project again.
4. Restart or reload the launcher. In Claude Code, open the configured project and enable the project MCP server if prompted. Ask the agent to call the Purrmit `openai.models.list` MCP tool once. Review the native approval prompt and approve if it matches the launcher, credential, action, and limits you intended. Each new MCP session requires approval on its first tool call.
5. Keep the launcher open. In Purrmit, open **Sessions** to see the active session, its deadline, and attempts used. Select **Revoke session…** and confirm. **Activity** shows recorded decisions and usage. If the session has already ended, look in **Activity** for its terminal record. A request already sent may still complete upstream.

The profile applies to mediated MCP calls. Use a launcher you trust with access to your Mac. Keep using the same app build and path for this profile and its Keychain item. Replacing the app or moving it can require reconnecting the launcher and enrolling the key again.

[Release notes](https://github.com/optimm/Purrmit/releases/tag/v0.1.0-alpha.1) · [MCP guide](https://github.com/optimm/Purrmit/blob/main/docs/mcp.md)
