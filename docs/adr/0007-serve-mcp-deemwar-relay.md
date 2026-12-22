# ADR 0007: Outbound Deemwar MCP Store relay for `aos serve mcp`

- Status: **Accepted**
- Date: 2026-12-13
- Issue: muthuishere/aos#141

## Context

`aos serve mcp` (in `internal/groups/serve.go`) already exposes every supported
AOS command as a typed MCP tool over Streamable HTTP backed by ToolNexus,
guarded by a bearer token on loopback (`127.0.0.1:14320/mcp`) or a `0600` Unix
socket for SSH `RemoteForward`.

Reaching a desktop machine from remote AI clients (ChatGPT, Claude, mobile
assistants, LiveConv) currently requires opening inbound ports or managing SSH
tunnels by hand. Deemwar MCP Store (`mcpconsoleapi.deemwar.com`) already
implements an outbound HTTPS Cloud Relay (Spec 007 / Spec 009) used by Android
AOS (`feat/android-location-mcp`, ADRs 0005–0006), where the device initiates
all connections outbound and receives revocable device-scoped credentials.

Constraints:
- Do not build a second MCP server or duplicate the CLI command registry.
- Existing local `aos serve mcp` behaviour must remain unchanged.
- Stay small, cgo-free, and never invoke PowerShell on Windows.

## Decision

Attach a pluggable outbound exposure provider (`internal/relay`) directly to the
existing guarded local MCP server in `aos serve mcp`:

- **Pair / manage credentials (under `serve`):**
  - `aos serve deemwar pair <pair-uri-or-code> [--api=<url>] [--name=<name>] [--device=<hostname>]`
  - `aos serve deemwar status [--json]`
  - `aos serve deemwar unpair`
- **Expose over Deemwar MCP Store:**
  - `aos serve mcp --via=deemwar [--pair=<uri-or-code>] [--groups=<a,b>] [--gui=on|off|auto] [--addr=<host:port>] [--token=<k>] [--quiet]`
- **Forwarding architecture:**
  - `aos serve mcp` starts the existing ToolNexus server + `serveGuarded`
    loopback proxy with bearer-token authentication.
  - When `--via=deemwar` is set, the Deemwar relay client connects outbound to
    the Store over HTTPS (`POST /session`, long-poll `GET /events` NDJSON,
    `POST /push` NDJSON) and forwards incoming `method: "mcp"` JSON-RPC payloads
    to the guarded loopback `/mcp` endpoint with the local bearer token.
  - Relay-layer Spec 007/009 guarantees are enforced before forwarding:
    - `params.deadline` expiry returns JSON-RPC `-32005` with `data: {notRun: true}`.
    - `_meta["com.deemwar/idempotencyKey"]` deduplicates retried tool calls (5m TTL).
    - `cancel` events cancel the in-flight HTTP request context.
    - `resources/list`, `resources/read`, `skills/list`, `skills/read` serve
      `skill://aos/SKILL.md` directly from the embedded `internal/skill` bundle.
    - Token refresh (`401` or proactive 2m before `expires_at`) happens in place
      without dropping the active session; credentials are wiped only on explicit
      revocation (`device_revoked`, `owner_removed`, `token_revoked`,
      `refresh_reuse_detected`), never on `409` or transient failures.

## Platforms and host (required)

1. **macOS:** Outbound HTTPS uses Go's `net/http` with system roots. Device
   credentials are stored in the macOS login Keychain via `/usr/bin/security`
   (`aos.deemwar.relay`), falling back to a `0600` file in `cli.ConfigDir` when
   the keychain is locked/unavailable (e.g. headless SSH).
   **Windows:** Outbound HTTPS uses Go's `net/http`. Device credentials are
   stored in Windows Credential Manager via native Win32 `advapi32.dll`
   (`CredWriteW`, `CredReadW`, `CredDeleteW`, `CredFree`) through
   `golang.org/x/sys/windows` — no PowerShell, no cgo. Falls back to a `0600`
   file in `cli.ConfigDir` if Credential Manager is unavailable.
   **Linux:** Supported. Outbound HTTPS uses Go's `net/http`; device credentials
   are stored in a `0600` file inside `0700` `cli.ConfigDir` (`deemwar-relay.json`).
2. **Host side:** `local` (`"serve": false` is already classified in `hostTable`
   in `internal/cli/host.go`).
   - Under WSL: `aos serve mcp --via=deemwar` runs inside WSL where it was
     started (screen commands invoked through it still follow `hostTable` to
     `aos.exe` on the Windows desktop as usual).
   - Over SSH: runs on the machine where `aos serve mcp --via=deemwar` is
     started.
3. **From WSL:** Run `aos serve deemwar pair <code-or-uri>` followed by
   `aos serve mcp --via=deemwar --groups=battery,exec,window`. Credentials live
   in `$XDG_CONFIG_HOME/aos/deemwar-relay.json` (`0600`), and remote MCP calls
   to `battery status` or `window list` transparently hop to `aos.exe` per
   ADR 0001.

## Consequences

- Zero duplicate MCP server or command registry: desktop and future mobile/Go
  builds share the exact same Spec 007/009 relay client in `internal/relay`.
- Local `aos serve mcp` without `--via` is completely untouched.
- Future outbound providers (e.g. self-hosted relay, Tailscale funnel) can
  implement `relay.Provider` without changing `internal/groups/serve.go`.

## Alternatives considered

- **Separate `aos connect` top-level group:** Rejected to keep the command
  surface compact and keep all MCP exposure under `serve` (already classified
  `local` in `hostTable`).
- **Second MCP server for relay traffic:** Rejected by #141; forwarding through
  the existing guarded loopback `/mcp` keeps one tool registry, one bearer gate,
  and one observability path.
- **External keyring dependency:** Rejected to avoid cgo/DBus build bloat and
  PowerShell; native `security` on macOS and Win32 `advapi32.dll` on Windows
  require zero new dependencies.
