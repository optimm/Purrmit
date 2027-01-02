# Test GitHub access with Purrmit

[Back to Purrmit](../README.md)

## Run the Docker isolation and MCP probe

Use a local Linux Docker engine, including Docker Desktop's Linux engine on macOS. Build the host CLI from the repository root with `go build -o ./bin/purrmit ./cmd/purrmit`. This caches the Go dependencies for the offline worker build. The worker Dockerfile expects the binary to be named `agent-security` inside its build context. Set `docker_socket` to that engine's absolute Unix socket path and set `worker_arch` to `arm64` or `amd64` to match the engine.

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
    go build -trimpath -buildvcs=false -o "$worker_context/agent-security" ./cmd/purrmit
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
  GOMAXPROCS=2 GOPROXY=off go test -p 1 ./cmd/purrmit -run '^TestOfflineDockerPilot$' -count=1 -v
```

The test requires cgo on macOS or Linux and skips unless both variables are set. It creates and cleans up its own broker state, uses the offline fixture, and sets a synthetic host `GITHUB_TOKEN` for the isolation check. It verifies a successful three-role run, denial of the second read when the first uses the full shared cap, and denial of approval and run replays. It also checks CLI output and state files for the canary and fixture response data.

In the first terminal, start the runtime-enabled broker with a fresh state directory.

```sh
./bin/purrmit --state "$HOME/.agent-security-runtime" serve --repo acme/widget --pr 42 \
  --runtime-image "$runtime_image" --docker-socket "$docker_socket"
```

In the second terminal, preview and approve the plan, then start the probe with the grant ID from approval. Run the exact approval command printed in your preview, or paste the digest into `read` below. With `--checks`, allow at least two requests for the scripted PR and checks calls. Without `--checks`, the PR reader uses one request.

```sh
export PATH="$PWD/bin:$PATH"
state="$HOME/.agent-security-runtime"
purrmit --state "$state" plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
read -r digest
purrmit --state "$state" plan approve 1 --digest "$digest"
purrmit --state "$state" grant run grant-1
purrmit --state "$state" receipt show grant-1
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

On the dedicated macOS account, [add the key in Vault](desktop.md#manage-a-github-app-key-in-vault) or use **Keychain Access** to add a **Generic Password** item to the default Keychain with name and service `agent-security.github-app`. For manual setup, set Account to the decimal GitHub App ID and Password to the complete RSA private key PEM, including its `BEGIN` and `END` lines and line breaks. In the item's Access Control settings, grant the reviewed `purrmit` host executable access without prompting. Limit access to trusted executables. Keep the key out of command arguments, environment variables, repository files, and Docker configuration. Keep the executable and its parent directories writable only by the trusted pilot account.

Rebuild the host CLI from the reviewed, trusted checkout with cgo on macOS and a C compiler available before trusting or allowing it to access Keychain. Then build the worker image using the Docker steps above. Use a new, private state directory dedicated to this exact App installation and repository. It binds to the three IDs supplied at startup and must not be reused with offline mode or another GitHub configuration.

```sh
go build -o ./bin/purrmit ./cmd/purrmit
```

Start the broker with all three positive numeric IDs, your dedicated state path, and the worker image and Docker socket settings from the preceding section. Replace the example numbers with the IDs you recorded. Keep this process running under the dedicated pilot account.

```sh
./bin/purrmit --state "$HOME/.agent-security-pilot-widget" serve \
  --repo acme/widget --pr 42 \
  --github-app-id 123456 --github-installation-id 98765432 --github-repository-id 123456789 \
  --runtime-image "$runtime_image" --docker-socket "$docker_socket"
```

In a second terminal, use the same state path. Preview the requested access and inspect the repository, pull request, roles, permission diff, deadline, request cap, and digest. Approve only the exact preview. Reject it otherwise. Use a fresh preview and approval for each run.

```sh
state="$HOME/.agent-security-pilot-widget"
./bin/purrmit --state "$state" plan preview --repo acme/widget --pr 42 --duration 5m --cap 4 --checks
# Run the exact approve command printed by the preview, using its version and digest.
./bin/purrmit --state "$state" plan approve 1 --digest '<preview-sha256-digest>'
./bin/purrmit --state "$state" grant run grant-1
./bin/purrmit --state "$state" receipt show grant-1
./bin/purrmit --state "$state" grant revoke grant-1
```

`grant run` starts the scripted probe asynchronously. Keychain lookup is lazy and happens on the first authorized GitHub read, so a Keychain problem appears as a generic upstream failure during the run, not as a startup error. GitHub's installation-token authentication POST is separate from metered data attempts. Data reads, pages, and retries count against the approved cap. Check the receipt until it reaches a terminal status. A failed or uncertain data attempt remains charged. Use a new approval for another run and revoke the grant when finished. The adapter is limited to the configured repository and approved PR/check reads. Check results can remain `unknown` when data is missing, partial, or ambiguous.

To read through the same pilot broker from the host CLI, preview with `--human-only`, approve that version and digest, and use `grant read` with the same pilot state directory and the grant ID from approval. Startup still requires the runtime image and Docker socket settings. The broker applies the same Keychain, repository, and request-cap controls to this read.

If the run reports a generic upstream failure, check the Keychain item name, service, decimal App ID account, full PEM contents, and executable access setting. If startup rejects an ID or state binding, check that all three IDs are positive and that this fresh state path has not been used for another configuration. If Docker cannot launch workers, confirm the socket path, architecture, and locally built image ID. Any Keychain, installation, repository, policy, or durable-state validation failure must stop dispatch. Do not work around it by putting the key in an environment variable or file.
