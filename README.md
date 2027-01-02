# Purrmit

<p align="center">
  <img src="docs/assets/purrmit.png" width="580" alt="Purrmit’s tuxedo cat presses a glowing approval button beside a vault.">
</p>

Give an AI agent permission to make a specific read without handing it your API key. Purrmit shows you the requested action, lets you approve it with a time and attempt limit, and records the result. You can revoke access to stop further requests.

[Try the browser demo](https://optimm.github.io/Purrmit/#demo) · [Alpha release](https://github.com/optimm/Purrmit/releases/tag/v0.1.0-alpha.1) · [Desktop quickstart](packaging/START-HERE.md)

## Install

### Desktop on Apple Silicon

Download [Purrmit-v0.1.0-alpha.1-macos-arm64.zip](https://github.com/optimm/Purrmit/releases/download/v0.1.0-alpha.1/Purrmit-v0.1.0-alpha.1-macos-arm64.zip) on an Apple Silicon Mac running macOS 14 or later. Unzip it, open **Purrmit.app**, and select **Start offline workspace**. The ZIP includes the CLI and the quickstart. Both executables are ad hoc signed. The app is unnotarized, so Gatekeeper may block it.

Or install the same desktop package with Homebrew.

```sh
brew install --cask optimm/tap/purrmit-desktop
```

### CLI on macOS and Linux

Use Homebrew on Intel or ARM64. The macOS CLI binaries require macOS 14 or later.

```sh
brew install optimm/tap/purrmit
purrmit --version
```

Or build with Go 1.24 or later, cgo, and a C compiler.

```sh
CGO_ENABLED=1 go install github.com/optimm/Purrmit/cmd/purrmit@v0.1.0-alpha.1
```

## Run an offline demo

```sh
purrmit demo
```

Follow a sample pull request approval, a shared request budget, a denied merge, and a revocation. The final receipt shows which requests ran and what Purrmit denied. The demo uses fixture data and needs no account, credentials, or network. Add `--db ./demo.sqlite` with a fresh file path to save the receipt locally.

You can also run the demo from the versioned container. Docker downloads the image on first use and runs the demo with networking disabled.

```sh
docker run --rm --network none ghcr.io/optimm/purrmit:0.1.0-alpha.1 demo
```

## Use Purrmit in GitHub Actions

Set up Go 1.24 or later and use a Linux or macOS runner with a C compiler. The action installs the pinned alpha CLI and adds it to the job’s path. This example also runs the offline demo.

```yaml
jobs:
  purrmit-demo:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/setup-go@v6
        with:
          go-version: '1.24.x'
          cache: false
      - uses: optimm/Purrmit@v0.1.0-alpha.1
        with:
          demo: 'true'
```

## Try an MCP integration on macOS

With the desktop app, open **Profiles → Set up an agent**, choose the native **Codex CLI** or **Claude Code** launcher, and pick **OpenAI models**. Use a dedicated OpenAI test key and set a cap of two attempts and a lifetime of two minutes. Save and connect the profile, reload your launcher, and ask the agent to call `openai.models.list`. Review the native prompt on the first call. The tool returns model IDs. In Purrmit, use **Sessions** to revoke an active session and **Activity** to see its recorded decisions. [Walk through the setup](packaging/START-HERE.md#try-a-real-read-with-codex-cli-or-claude-code)

For a trusted stdio MCP client, you can also enroll a key using the CLI and configure the client with the same executable. Use the absolute path to the installed binary in place of `/absolute/path/to/purrmit`.

```sh
cat /path/to/private-openai-key-file | purrmit vault add openai-models --stdin
```

```json
{
  "mcpServers": {
    "purrmit-models": {
      "command": "/absolute/path/to/purrmit",
      "args": ["agent", "models", "openai-models", "--cap", "2", "--duration", "2m"]
    }
  }
}
```

## Alpha scope and limits

- macOS and Linux support the offline CLI workflows. Keychain, the desktop app, and local credential-backed MCP require macOS. The distributed desktop ZIP targets Apple Silicon.
- Local MCP supports OpenAI model listing and fixed HTTPS GET or HEAD requests. Managed profiles verify a supported native launcher and ask for approval on the first tool call of each session. The manual stdio example trusts the connected client. This applies to calls through Purrmit. Use a trusted host and launcher.
- GitHub PR and check reads use sample data by default. The separate live pilot requires a dedicated GitHub App and macOS account, a reviewed Docker runtime, and one configured repository. [GitHub pilot guide](docs/github.md#opt-in-macos-github-pilot)

## Documentation

| Guide | What it covers |
|---|---|
| [Desktop quickstart](packaging/START-HERE.md) | Run the offline workspace and connect a test credential to Codex CLI or Claude Code |
| [CLI](docs/cli.md) | Start the offline broker, preview permissions, approve a read, and inspect its receipt |
| [Desktop](docs/desktop.md) | Build the app, manage approvals and Vault, and limit credential use |
| [MCP](docs/mcp.md) | Configure clients, revoke sessions, require Touch ID, and set up fixed API reads |
| [GitHub and Docker](docs/github.md) | Run the offline worker probe and review the opt-in GitHub pilot |

## Development

From the repository root, run `go test ./...` and `go run ./cmd/purrmit demo`. On Apple Silicon, use Go 1.26 or later, Node.js 22.12 or later, and the Xcode Command Line Tools to build and verify the desktop ZIP.

```sh
./packaging/build-alpha-macos.sh
./packaging/verify-alpha-macos.sh dist/Purrmit-v0.1.0-alpha.1-macos-arm64.zip
```

The build writes the ZIP and its SHA-256 checksum to `dist/`.
