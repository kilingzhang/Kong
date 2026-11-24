# L3 Engineering Architecture Specification: Kong 1-to-N Multi-Host Workbench Architecture

- **Status**: Reviewed and hardened (deep review against the current repository code and security boundaries is complete; staged implementation follows the Intention Groups)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-17
- **Related specifications**: [2026-11-15-self-edit-architecture.md](2026-11-15-self-edit-architecture.md) · [2026-11-17-agent-native-observability.md](2026-11-17-agent-native-observability.md)

---

## 1. Why (Background and Non-Negotiable Constraints)

Today Kong's background daemon `kongd` and the desktop frontend are coupled as a **1-to-1 local single-server model**:

- The client keeps only one `unix://` connection to this machine at [`app.server`](../../main.go#L80) ([`serverRuntime`](../../server_client.go#L21-L65)). It has no remote host directory and no multi-connection pool.
- Remote Hosts in [`settings.go`](../../settings.go#L596-L607) ("Add host" and "Import SSH config") and the Tailscale notification switches in [`notifications.go`](../../notifications.go#L694-L700) are disabled placeholders.
- [`tailnetService`](../../internal/kongd/tailnet.go#L25-L37) uses only the embedded `tsnet` to expose a restricted web entry point, [`remoteHandler`](../../internal/kongd/pairing.go#L210-L274), which can remotely control only the local desktop window through 4 hardcoded actions. **The complete `/api/control` (`kong.control.v1`) and `/api/data` (`kong.terminal.v1`) surfaces are not exposed to Tailscale, SSH, or web and mobile clients.**
- [`termsvc`](../../internal/termsvc/pty_other.go) is still an empty implementation returning `ErrUnsupported` on non-macOS platforms and depends on the native `libghostty-vt` dynamic library shipped with the bundle.
- [`explorer.go`](../../explorer.go), [`file_preview.go`](../../file_preview.go), and [`file_preview_git.go`](../../file_preview_git.go) read the local disk directly and invoke the local `git`. Once a workspace points at a remote host, they read the wrong machine or fail.

This specification upgrades Kong to a **1-to-N multi-host workbench architecture** while fully preserving Kong's zero self-signing self-modification architecture and ultra-low idle footprint.

### Non-Negotiable Invariants

1. **Every trusted channel exposes the full control and terminal stream APIs**: whether a client connects through the local Unix socket, Tailscale (embedded `tsnet` or host `tailscaled`), an SSH tunnel, or a Login Server, once it passes that channel's admission checks it can use the complete `/api/control` and `/api/data` surfaces (sessions, Codex, terminal PTY, remote file browsing and preview, plugins).
2. **Host control and remote use are strictly separated**: a remote channel must not stop or reconfigure the host `kongd`, must not alter the Creation Mode build path, and must not manipulate desktop windows by bypassing client authorization:
   - `server.stop`, `management.*` (Tailscale start, stop, sign out, rename, and pairing management), all write operations under `selfdev.*`, and `bundle_info` field injection ([`selfdev_methods.go`](../../internal/kongd/selfdev_methods.go#L702-L758)) **require local same-user `peer_credentials` over the Unix socket**.
   - The reverse RPC `client.perform` ([`server_methods.go`](../../internal/kongd/server_methods.go#L496-L591)) must verify that the target client has `target.RemoteControl == true`, and `client.reply` must verify that the responder matches the target connection.
3. **The single-system-user daemon boundary is explicit and never silently exposed**: `kongd` runs shells and reads and writes files as the current system user. Any listener without explicit `--allow-anonymous` and any request that fails identity verification is rejected. When `AllowTailnetMembers` is enabled (allowing other accounts in the same Tailnet to connect) or an anonymous endpoint is used, the UI must state clearly that the other party will receive terminal and file access as the current system user.
4. **The desktop app keeps native OpenSSH compatibility and single-authentication reuse**: the Mac desktop dispatches the system `/usr/bin/ssh` through `kong __internal ssh-tunnel`. It first runs a remote `kong server start --json` probe or launch, then forwards through a controlled private multiplexed connection or falls back to `dial-stdio`, with native `SSH_ASKPASS` cards. This keeps `~/.ssh/config`, `ProxyJump`, FIDO2, and third-party agents 100% compatible while triggering hardware touch or password input only once per host connection.
5. **Zero background spinning and full bilingual sync**: preserve the core [`AGENTS.md`](../../AGENTS.md) constraints. When idle or when the host panel is collapsed, there are 0 background subprocesses, 0 no-op broadcasts, and 0 idle redraws. Every new UI surface, dialog card, error, and notification string is added to both `locales/en.json` and `locales/zh-Hans.json` and passes `go tool mygo i18n check .`.

---

## 2. Confirmed Architecture Decisions

| Decision | Confirmed approach |
| :--- | :--- |
| **Rollout** | Finalize this L3 architecture specification first, then implement and verify in six orthogonal Intention Groups |
| **Multi-client boundary (this repository)** | This repository implements the **Mac desktop 1-to-N `ServerHub`**. It **no longer maintains an embedded web workbench**. The **iOS client** is not created here, but this repository freezes and guarantees the `kongd` transport protocol, auth headers, tickets, and documentation contract |
| **Remote authentication (tiered admission)** | Direct same-account Tailscale connections (`tailscale_owner`) use the full API without pairing. Other members of the same Tailnet (`tailscale_identified`) are admitted according to a configured switch and a strong warning. External browsers and standalone devices can exchange a one-time QR code for a persistent Bearer token in `paired-clients.json` (and a same-origin `HttpOnly` cookie). A separate `kong login-server` reverse-proxy admission (`login_server`) is supported |
| **SSH access and remote support** | System OpenSSH tunnel (`ssh-tunnel` plus a private mux and `dial-stdio` fallback), `SSH_ASKPASS` native cards, third-party agent discovery, `~/.ssh/config` import, `TERM` Guard, Linux PTY and cross-platform artifacts, and `kong server install ssh://user@host` remote deployment |

---

## 3. Overall Architecture

```mermaid
flowchart LR
    subgraph Clients["1-to-N client ecosystem"]
        Mac["Kong Mac App<br/>ServerHub (1..N ServerConn)"]
        IOS["Future iOS client<br/>(Tailnet / NIOSSH contract ready)"]
        CLI["kong CLI (-S label / KONG_SERVER)"]
    end

    subgraph Transport["Client local access and tunnel layer"]
        LocalSock["Local unix://server.sock"]
        TSNetDial["Tailnet / HTTPS WSS<br/>(Bearer / Cookie / Tailscale Identity)"]
        SSHTunnel["kong __internal ssh-tunnel<br/>(/usr/bin/ssh private mux + dial-stdio + SSH_ASKPASS)"]
    end

    subgraph Daemon["Target host kongd daemon (macOS / Linux)"]
        Listeners["Multi-listener + Principal admission<br/>unix | tsnet | tailscaled/serve | login_server | tcp"]
        Core["kongd core services<br/>codexsvc | termsvc (darwin+linux) | hosts overlay | fs.* | plugins"]
    end

    Mac --> LocalSock
    Mac --> TSNetDial
    Mac --> SSHTunnel
    Web --> TSNetDial
    CLI --> LocalSock
    CLI --> SSHTunnel

    LocalSock --> Listeners
    TSNetDial --> Listeners
    SSHTunnel --> Listeners
    Listeners --> Core
```

### Cross-Host Identity Model

- **`server_id` / `host_record_id` (`host:<uuid>`, fixed to `"local"` for this machine)**: the host directory record ID, generated by the adding client. It provides idempotent synchronization between server and client lists and serves as the namespace prefix for client memory state and caches.
- **`instance_id`**: the ID of one `kongd` process instance. It changes on restart and is used to detect server restarts and validate reconnect recovery.
- **`host_id`**: a stable host identity persisted in the remote `<StateDir>/host_id` (`0600`) or derived from the UID. Two `kongd` instances report the same `host_id` only when they can see the same filesystem under the same user. Clients use it to decide whether two different access endpoints, such as local `unix://` and remote `ssh://`, point at the same machine.

---

## 4. Orthogonal Intention Groups

### Group 1: `[Protocol, Identity & Multi-Listener Admission]` Unified Multi-Listener, Tiered Admission, and Existing RPC Hardening

**Goal**: remove the restriction that only the local Unix socket can use `/api/control` and `/api/data`, establish one admission model based on transport origin and credentials, and harden every existing local-assumption RPC before exposing it remotely.

**Scope**
- Extend [`Principal`](../../internal/kongd/types.go#L47-L55) and [`ListenerInfo`](../../internal/kongd/types.go#L58-L64):
  - `Admission` values: `peer_credentials`, `tailscale_owner`, `tailscale_identified`, `paired_bearer`, `login_server`, and `anonymous`.
  - `Principal` adds `Path` (`unix`, `tailscale`, `tailnet`, `tailnet-serve`, `login-server`, `tcp`), `TailnetLogin`, `TailnetUserID`, `TailnetNode`, `PairedClientID`, and `LoginUser`.
- Add a unified HTTP and WebSocket admission layer that puts `/api/control`, `/api/data`, `/api/status`, `/api/help`, and `/llms.txt` behind trusted remote listeners:
  - Supported credentials: `peer_credentials`, `tailscale_owner`, `tailscale_identified` (when enabled), `login_server`, `Authorization: Bearer <token>`, the same-origin `__Host-kong_session` cookie issued after pairing (`HttpOnly; Secure; SameSite=Strict`), and a single-use 15-second `data_ticket` for cross-origin and warm-up flows.
- **Full inventory and hardening of existing RPC permissions before remote exposure**:
  - `server.stop` and `management.*`: only `sameUserManagement(p)` (`peer_credentials` with the same UID).
  - `selfdev.*` ([`selfdev_methods.go`](../../internal/kongd/selfdev_methods.go#L700-L780)): every method that extracts source, installs a toolchain, builds, or promotes a slot, plus any `selfdev.status` path that modifies `bundle_info.json` with a non-empty `selfDevBundleInfo`, requires `sameUserManagement(p)`. Remote connections may call only the parameterless read-only `selfdev.status`.
  - `client.perform` and `client.reply` ([`server_methods.go`](../../internal/kongd/server_methods.go#L496-L591)): when the caller is not local `sameUserManagement(p)`, or the target is another client, enforce `target.RemoteControl == true`. `pendingPerforms` records the expected target `controlConn` so other connections cannot forge `client.reply`.
- **CORS and WebSocket Origin checks**: WebSocket upgrades validate same-origin `Origin == Host` by default, except for non-browser clients with no `Origin` header. `--websocket-origin-pattern` explicitly allows trusted web origins, blocking cross-site WebSocket hijacking (CSWSH).
- **Remote transport performance**:
  - Implement `permessage-deflate` negotiation in [`ws.go`](../../internal/kongd/ws.go).
  - Let `server.bootstrap` return single-use short-lived `data_tickets` to reduce round trips when a remote terminal opens its first stream.
- Add a stable `host_id` field to `ServerStatus` and `server.whoami`.

**Invariant**
- A remote request without trusted credentials can never reach `/api/control` or `/api/data` unless `--allow-anonymous` is explicit.
- Remote calls to `server.stop`, `management.*`, any `selfdev.*` with write side effects, or `client.perform` against a desktop client without `RemoteControl` return `403 refused` 100% of the time.
- A cookie-bearing WebSocket upgrade from a malicious cross-site page is rejected with `403` because its `Origin` does not match.

**Likely files**
- [internal/kongd/types.go](../../internal/kongd/types.go), [internal/kongd/server.go](../../internal/kongd/server.go), [internal/kongd/management.go](../../internal/kongd/management.go), [internal/kongd/pairing.go](../../internal/kongd/pairing.go), [internal/kongd/selfdev_methods.go](../../internal/kongd/selfdev_methods.go), [internal/kongd/server_methods.go](../../internal/kongd/server_methods.go), [internal/kongd/terminal_methods.go](../../internal/kongd/terminal_methods.go), [internal/kongd/ws.go](../../internal/kongd/ws.go), and related unit tests.

**Verification**
- Unit tests for the allow and deny matrix of all 6 `Admission` values. Tests for `selfdev.*` parameter injection blocking, `client.perform` `RemoteControl` blocking, `client.reply` impersonation blocking, and CSWSH `Origin` blocking.

---

### Group 2: `[Tailscale 3-Mode Networking & Notifications]` Three Tailscale Modes, Forged-Proxy Prevention, and Status Notifications

**Goal**: cover desktop use without dependencies through `tsnet`, development machines reusing host `tailscaled`, and the `login-server` reverse-proxy gateway. Close the loopback-header forgery hole and activate Tailscale status notifications.

**Scope**
- **Mode A: complete embedded `tsnet` ([tailnet.go](../../internal/kongd/tailnet.go))**:
  - [`ServerSettings`](../../internal/kongd/management.go#L21-L27) adds `TailscaleMode` (`"tsnet"`, `"tailscaled"`, `"off"`), `AllowTailnetMembers`, `AdvertiseTags`, and the write-only input `AuthKey`.
  - **Isolate the `tsnet` state directory by `control_url`**: the default official control plane keeps the existing `<ServerDir>/tailnet` with zero migration, while a custom control plane uses `<ServerDir>/tailnet-<sha256[:12]>`.
  - Add RPCs `server.tailscale.enable`, `disable`, `login`, `logout`, and `rename` (live node rename), plus precise states for small MTU, MagicDNS disabled, and `NeedsMachineAuth` (waiting for administrator approval).
- **Mode B: adopt host system `tailscaled` plus `tailscale serve` (forgery-resistant design)**:
  - `kong server run` adds `--tailscaled-socket`, `--extra-listen tailnet://[:port]`, and `--extra-listen tailnet-serve://unix/<path>`.
  - **Critical security constraints**:
    - `tailnet://:port` direct connections: every connection must call the host `tailscaled` `LocalClient.WhoIs(ctx, r.RemoteAddr)` to obtain the real node and account identity. Never trust HTTP headers.
    - `tailnet-serve` reverse proxy: **never blindly trust `Tailscale-User-Login` headers on an ordinary `127.0.0.1:<tcp>` listener**, because any local process or browser SSRF can connect to the loopback port and forge the header. `tailnet-serve` must listen on a dedicated `0600` Unix domain socket (configure `tailscale serve` to forward to `unix:/...`), or reverse-verify the socket ownership with `tailscaled` for TCP loopback connections.
- **Mode C: standalone reverse-proxy gateway `kong login-server`**:
  - Add a `kong login-server` subcommand in [`internal/servercli`](../../internal/servercli/cli.go). After external identity authentication it forwards through a dedicated `0600` Unix domain socket (or HMAC-signed headers) to the backend `kongd` `login-server` listener (`admission: "login_server"`).
- **Pairing management and system notification activation**:
  - Extend [`pairing.go`](../../internal/kongd/pairing.go) to list and individually revoke paired devices in `paired-clients.json`, disconnecting their active `controlConn` on revocation.
  - Activate the `notif-ts-signin`, `notif-ts-approval`, and `notif-ts-failures` switches in [`notifications.go`](../../notifications.go#L694-L700). Send notifications only on state transitions.

**Invariant**
- A regular local TCP connection that forges `Tailscale-User-*` or `X-Kong-Login-*` headers can never obtain `tailnet-serve` or `login_server` identity.
- `auth_key` is used only to register a `tsnet` node. It never appears in `settings.json`, `ServerStatus`, or diagnostic logs.
- After a paired client is revoked, its active WebSocket connections terminate immediately with `1008 Policy Violation`.

**Likely files**
- [internal/kongd/tailnet.go](../../internal/kongd/tailnet.go), [internal/kongd/tailnet_iface.go](../../internal/kongd/tailnet_iface.go), [internal/kongd/tailnet_stub.go](../../internal/kongd/tailnet_stub.go), new `internal/kongd/tailscaled.go`, `internal/kongd/login_server.go`, [internal/kongd/pairing.go](../../internal/kongd/pairing.go), [internal/kongd/management.go](../../internal/kongd/management.go), [internal/servercli/cli.go](../../internal/servercli/cli.go), [notifications.go](../../notifications.go), [server_settings.go](../../server_settings.go), and `locales/*.json`.

**Verification**
- Tests for rejecting forged `Tailscale-User-Login` headers on a loopback port, identity passthrough over a `0600` Unix socket for `tailnet-serve` and `login-server`, immediate disconnect on paired-device revocation, and edge-triggered notifications.

---

### Group 3: `[Linux Server Portability, Host Directory Overlay & Workspace FS/Git]` Linux Daemon Port, Host Directory, and Remote File and Git Services

**Goal**: run the full PTY terminal, file, and Git services of `kongd` on mainstream Linux development machines, and establish a server-authoritative host directory.

**Scope**
- **Linux daemon and PTY port (fixing the unusable [`pty_other.go`](../../internal/termsvc/pty_other.go))**:
  - Add `internal/termsvc/pty_linux.go` (`//go:build linux`) using standard `/dev/ptmx` with `TIOCSPTLCK`, `TIOCGPTN`, and `TIOCSWINSZ` ioctls plus `Setsid` and `Setctty` for a complete Linux PTY lifecycle and process-group cleanup.
  - Complete [`ensureGhosttyLibraryEnv`](../../internal/termsvc/service.go#L46-L66) and [`staging.go`](../../internal/kongd/staging.go) so Linux looks for `libghostty-vt.so` next to the executable under `lib/` or in `<StateDir>/bin/`. Extend the release pipeline ([`script/publish-release.sh`](../../script/publish-release.sh)) to build and sign `kong-<ver>-{linux-amd64,linux-arm64,darwin-arm64,darwin-amd64}.tar.gz` (containing `kong` plus the matching `libghostty-vt`) and `SHA256SUMS`.
- **Host directory overlay storage (`internal/kongd/hosts.go`)**:
  - `HostRecord` fields: `id` (`host:<uuid>`), `label` (case-insensitive unique), `endpoints` (ordered list), `host_id`, `icon`, `ssh_agent`, `disabled`, `source`, and `updated_at`.
  - Store in `<StateDir>/hosts.json` (1 MiB cap, `0600`, atomic writes), merged with declarative configuration. Removing a declarative host writes a tombstone instead of editing the user's configuration file.
  - RPCs: `hosts.list` (including a list `hash` and diagnostics), `hosts.put`, and `hosts.remove`. Broadcast `hosts_changed` only when the `hash` changes.
- **CLI multi-host support ([`internal/servercli`](../../internal/servercli/cli.go) and [`cmd/kong/main.go`](../../cmd/kong/main.go))**:
  - Add `kong hosts <list|add|remove|check> [--json]` and support global `-S <label|endpoint>` routing plus `KONG_SERVER`.
- **Remote workspace filesystem and Git/attachment RPCs (`internal/kongd/fs_methods.go`)**:
  - `fs.list`: expand `~`, filter hidden files, truncate at 2000 entries with a marker, and reuse the same call for the remote "Add project" folder picker.
  - `fs.stat`: metadata, symlink resolution, and text, binary, or SQLite type detection.
  - `fs.read`: chunked reads with offset and limit, maximum `512 KiB` per response so the JSON encoding stays well below the 1 MiB `MaxMessageBytes`.
  - `fs.git_info` and `fs.git_diff`: run bounded read-only `git status`, `log`, and `diff` in the remote repository so [`file_preview_git.go`](../../file_preview_git.go) shows change state for a workspace on another machine without invoking the local `git`.
  - `fs.upload_attachment`: stream an image or attachment dragged or pasted locally to the remote `<StateDir>/uploads/` temporary directory for a remote `codex` session to reference.

**Invariant**
- The `Kong.app` installer **does not bundle** Linux binaries, keeping the desktop package small. Linux artifacts are downloaded from the release source with version and `SHA256SUMS` verification, or imported offline with `--tarball`.
- `fs.*` strictly validates path format and handles symlink loops. No response exceeds `MaxMessageBytes`.

**Likely files**
- New `internal/termsvc/pty_linux.go`, `internal/kongd/hosts.go`, and `internal/kongd/fs_methods.go`; changes to [internal/termsvc/pty_other.go](../../internal/termsvc/pty_other.go), [internal/termsvc/service.go](../../internal/termsvc/service.go), [internal/kongd/staging.go](../../internal/kongd/staging.go), [internal/servercli/cli.go](../../internal/servercli/cli.go), [cmd/kong/main.go](../../cmd/kong/main.go), and [script/publish-release.sh](../../script/publish-release.sh).

**Verification**
- `GOOS=linux GOARCH=arm64/amd64` cross-compilation checks, plus real Linux PTY read, write, resize, and exit-reap tests in a container. Unit tests for host overlay idempotency and tombstones, `fs.*` chunking, symlinks, and `fs.git_info`.

---

### Group 4: `[OpenSSH Private Mux Tunnel, SSH_ASKPASS Cards, Agent Discovery & Remote Install]` Full SSH Stack

**Goal**: deliver `ssh://user@host` connections without repeated authentication, fully cover interactive prompt cards, detect third-party agents, and enable one-command remote deployment.

**Scope**
- **Two-stage controlled multiplexed tunnel (`internal/kongd/sshtunnel` plus `kong __internal ssh-tunnel` / `dial-stdio`)**:
  - **Fix the defects of blind `-N -L` forwarding**. The remote `server.sock` path differs by OS, and `-N` cannot start a service that is not running. Disabling `ControlMaster` makes every terminal stream trigger another FIDO2 touch when falling back to `dial-stdio`.
    1. **Private control master**: for each target host, create a Kong-exclusive `mux.sock` in `/tmp/kong-ssh-<hash>/` (`0700`, path contains no `%` and is shorter than 96 bytes) with `-o ControlMaster=yes -o ControlPath=/tmp/kong-ssh-<hash>/mux.sock -o ControlPersist=no`. This isolates stale user multiplexing sockets while sharing one authenticated SSH session for later channels.
    2. **Remote discovery and auto-start**: run `kong server start --json` over that master to learn the real remote `unix://` path and ensure `kongd` is running. If `kong` is not installed remotely, return a clear not-installed status code that guides one-command deployment.
    3. **Forwarding and automatic fallback**: prefer `ssh -S <mux.sock> -O forward -L <local.sock>:<remote.sock> <dest>`. If the remote `sshd` disables `StreamLocalForwarding`, listen locally on `<local.sock>` and, for each connection, spawn `kong __internal dial-stdio --socket <remote.sock>` over the same `<mux.sock>`, achieving **zero extra handshakes and zero repeated password or hardware touches**.
- **`SSH_ASKPASS` native UI bridge (`internal/kongd/sshaskpass` plus `kong __internal askpass`)**:
  - Set `SSH_ASKPASS`, `SSH_ASKPASS_REQUIRE=force`, and a local `0600` socket `KONG_ASKPASS_SOCK` carrying a random token.
  - Recognize and forward 6 structured prompt types: `host_key_confirm` (first-use fingerprint confirmation), `host_key_changed` (strong host-key-change warning with fingerprint comparison and one-click `ssh-keygen -R` repair), `passphrase` (private-key passphrase with optional add to agent), `security_key_pin` (FIDO2 PIN), `security_key_touch` (non-blocking card while waiting for a hardware key touch), and `generic_prompt` (other dynamic prompts such as OTP/2FA, as text or masked input).
- **On-demand third-party SSH agent discovery (`internal/kongd/sshagent`)**:
  - On demand, probe the macOS system agent, Secretive, 1Password, Bitwarden, `yubikey-agent`, `gpg-agent`, and custom `.sock` files. Read status and public-key fingerprints with a timeout-bounded `/usr/bin/ssh-add -L`. Never poll in the background.
- **`~/.ssh/config` parsing and `TERM` Guard (`internal/kongd/sshconfig`)**:
  - Parse `~/.ssh/config` and `Include` files (expanding with `ssh -G`), filter wildcard rules, and let the user select entries to import as `HostRecord`.
  - Detect `/usr/bin/ssh -V` (`AcceptsSetEnv`). Only when the user enables it, maintain a controlled `Include` Guard configuration with one-click removal.
- **Remote automatic deployment (`kong server install ssh://user@host [--tarball FILE]`)**:
  - Probe remote `uname -sm` over SSH, fetch (or read from `--tarball`) the official release matching version and architecture, verify `SHA256SUMS` strictly, upload and extract to `~/.local/share/kong/`, create an entry at `~/.local/bin/kong`, configure Linux `systemd --user` (detect `loginctl` linger and prompt) or a macOS `launchd` LaunchAgent, and write `hosts.put` after a successful start.
- **Creation Mode build-domain sync ([`internal/selfdev/patchstack.go`](../../internal/selfdev/patchstack.go#L43-L52))**:
  - Place every new SSH and remote helper package under `internal/kongd/` or `internal/servercli/` (or update `MatchesServerDomain`) so self-edit changes to that code automatically rebuild the `kong` helper.

**Invariant**
- Connecting one SSH host, running `bootstrap`, and opening 10 terminal splits triggers **at most 1** key passphrase or FIDO2 touch.
- When the tunnel closes, the user cancels, or the parent process exits, the associated private `mux` master and `askpass` child processes exit within `<= 200ms` and clean up `/tmp/kong-ssh-<hash>/`.

**Likely files**
- New `internal/kongd/sshtunnel/`, `internal/kongd/sshaskpass/`, `internal/kongd/sshagent/`, `internal/kongd/sshconfig/`, and `internal/servercli/install.go`; changes to [internal/kongd/client.go](../../internal/kongd/client.go), [internal/servercli/cli.go](../../internal/servercli/cli.go), and [internal/selfdev/patchstack.go](../../internal/selfdev/patchstack.go).

**Verification**
- Real testing against an isolated local `sshd`: normal forwarding, `StreamLocalForwarding no` fallback to `dial-stdio` with zero second authentication, all 6 `askpass` prompt types, and zero residual processes after the parent exits.

---

### Group 5: `[Desktop 1-to-N ServerHub & Multi-Host Workspace UI]` Desktop Multi-Host Hub and Workspace UI

**Goal**: upgrade the desktop app from the single-instance `a.server` to a 1-to-N `ServerHub`, with remote folder selection, attachment upload, per-host state isolation, and all settings and dialog surfaces.

**Scope**
- **`ServerHub` and composite-key isolation (replacing the single [`serverRuntime`](../../server_client.go#L21-L65))**:
  - Maintain `local` plus N remote `serverConnState` entries, support ordered multi-endpoint dialing (Ladder Dialer, for example preferring `https://<tsnet>` and falling back to `ssh://`), and keep local snapshot caches.
  - **Eliminate cross-machine ID collisions completely**:
    - [`UIBlock`](../../layout.go#L64-L82) adds `ServerID string`. Empty values normalize to `"local"` during decoding, keeping 100% compatibility with older layout saves.
    - Convert `sessions` and `sessionLayouts` in [`terminalRuntime`](../../terminal_block.go#L37-L47), the session and project indexes in [`codexFrontendState`](../../codex_client.go), `composerPreferences.Projects` in [`preferences.go`](../../preferences.go#L48), and `gitInfoCache` in [`file_preview_git.go`](../../file_preview_git.go#L41-L44) to composite `(ServerID, ID)` keys.
- **Complete remote workspace loop**:
  - **Remote folder picker**: when "Add project" is clicked on a remote host, do not open the local macOS `NSOpenPanel`. Show a remote directory browser backed by `fs.list` with manual path entry, `~` jump, and new-folder creation.
  - **Remote file browsing, preview, and attachment sending**: when `host_id != local.host_id`, `explorerPane` and `filePreviewPane` use `fs.list`, `fs.stat`, `fs.read`, and `fs.git_info`. For oversized remote binaries or SQLite files, show a clear size-limit notice or fetch a read-only snapshot on demand. Pasting a screenshot or dragging a local file into a remote Codex session uploads it through `fs.upload_attachment` and references the remote path.
  - **Creation Mode always belongs to the local machine**: the sidebar Creation Mode and Atelier always bind to the `local` server (modifying Kong.app on this Mac), so they never accidentally connect to a headless remote Linux daemon and trigger a macOS `.dylib` build.
- **Sidebar, Remote Hosts settings, Server settings, and `SSHPromptCenter`**:
  - With no remote hosts, keep the current minimal sidebar. After adding a remote host, group the sidebar by host and show online state, transport badges (Local, Tailscale, SSH), and the project and session tree.
  - Fully implement the `Remote Hosts` settings page (host create, read, update, delete, reorder, enable and disable, `~/.ssh/config` import dialog, SSH agent selection and test, and anonymous public endpoint warnings) plus native `SSHPromptCenter` question cards.
  - Complete the `Server` settings page (Tailscale mode switching, `AllowTailnetMembers` with a strong warning, tags, one-time `AuthKey`, live rename, and the paired-device list with revocation).

**Invariant**
- When any remote host is disconnected, has high latency, or is waiting for input through `SSH_ASKPASS`, the local and other remote hosts keep zero UI frame drops, input stalls, or scroll stalls (including all three `TrackScroll` input types).
- Upgrading legacy single-machine `preferences.json` and window layout snapshots loses nothing, and all entries default to `"local"`.

**Likely files**
- Refactor [server_client.go](../../server_client.go) and [main.go](../../main.go); add `server_hub.go`, `remote_hosts_ui.go`, `remote_folder_picker.go`, and `ssh_prompt_ui.go`; change [layout.go](../../layout.go), [preferences.go](../../preferences.go), [codex_client.go](../../codex_client.go), [codex_ui.go](../../codex_ui.go), [terminal_block.go](../../terminal_block.go), [explorer.go](../../explorer.go), [file_preview.go](../../file_preview.go), [file_preview_git.go](../../file_preview_git.go), [settings.go](../../settings.go), [server_settings.go](../../server_settings.go), [tray_panel.go](../../tray_panel.go), and `locales/*.json`.

**Verification**
- Stage 1: `go tool mygo i18n check .`, `vet`, the full unit-test suite, and `ui.Tester` snapshots covering the single-host and multi-host sidebar, remote folder picker, Remote Hosts, SSH import, all 6 SSH question card types, both languages, and `Animation Style: Off`.
- Stage 2: start two `kongd` instances in an isolated `cua-pool` sandbox and walk through cross-machine switching, creating remote projects, sessions, and terminals, file preview, SSH prompt dialogs, and the physical feel of `TrackScroll` under all input types.

---

### Group 6: `[iOS & Third-Party Protocol Contract]` iOS and Third-Party Client Protocol Contract

**Goal**: freeze the `kong.control.v1` and `kong.terminal.v1` protocols, authentication, and ticket rules for iOS and third-party clients so independent clients can implement them. This repository no longer maintains an embedded web workbench.

**Scope**
- **iOS and third-party client protocol contract (`docs/specs/kong-remote-protocol.md`)**:
  - Freeze the `kong.control.v1` and `kong.terminal.v1` frame formats, binary PTY frame types, authentication, Cookie/Bearer/Ticket rules, `permessage-deflate`, `host_id` determination, and error codes.

**Invariant**
- The protocol document must match the actual behavior of `kongd`. Client timelines must follow the [`AGENTS.md`](../../AGENTS.md) rule that reasoning and tool calls stay strictly interleaved in chronological order.

**Likely files**
- `docs/specs/kong-remote-protocol.md` and the protocol implementation in [internal/kongd/pairing.go](../../internal/kongd/pairing.go) and [internal/kongd/server.go](../../internal/kongd/server.go).

**Verification**
- Protocol contract tests: `WhoIs` no-pairing and QR-pairing connection, WebSocket Origin validation, Codex streaming event order, and bidirectional terminal PTY interaction.

---

## 5. Impact and Risk Matrix

| Risk / impact | Mitigation |
| :--- | :--- |
| **Linux remote hosts lack PTY and native library support** | Group 3 adds `pty_linux.go` and cross-platform release packages (`kong` + `libghostty-vt.so` + `SHA256SUMS`). `kong server install` fetches and verifies on demand without increasing `Kong.app` size on macOS. |
| **`tailnet-serve` and `login-server` loopback header forgery** | Group 2 requires reverse-proxy listeners to use a `0600` Unix domain socket (or verify socket ownership through `tailscaled` `WhoIs`) and forbids trusting identity headers on an ordinary local TCP port. |
| **Existing local RPCs could escalate after `/api/control` opens remotely** | Group 1 adds upfront blocking and regression tests for `selfdev.*` parameter injection, the `client.perform` `RemoteControl` switch, `client.reply` ownership, and WebSocket `Origin`. |
| **SSH `dial-stdio` fallback causes repeated hardware-key touches** | Group 4 uses a Kong-private `ControlMaster` directory to carry `dial-stdio` over one authenticated SSH connection, isolating stale user sockets while preserving single-authentication reuse. |
| **`a.server` replacement and cross-machine ID conflicts** | Group 5 introduces a compatible `ServerHub` layer first, then converts blocks, sessions, terminals, preferences, and Git caches to `(ServerID, ID)` keys. An empty `ServerID` automatically becomes `"local"`. |

---

## 6. Non-Goals

1. **Do not create a native iOS Xcode project or introduce a Node/Vite frontend toolchain in this repository**: iOS integrates through the frozen protocol document. This repository no longer maintains an embedded web workbench; web and WASM clients are separate work.
2. **Do not implement a Windows remote daemon (ConPTY + Named Pipe) in the first version**: the first version focuses on the most important developer targets, **Linux (`amd64`/`arm64`) and macOS (`arm64`/`amd64`)**, and reserves `npipe://` in the protocol layer.
3. **Do not embed a pure-Go or Swift SSH2 stack in the Mac desktop app**: the desktop dispatches the system `/usr/bin/ssh` plus `SSH_ASKPASS` and fully reuses the system OpenSSH configuration and hardware-key ecosystem.

---

## 7. Phased Execution

1. **Phase 1 (server security admission + host directory + Linux PTY and remote FS/Git)**: implement **Group 1 + Group 3**. Harden the existing RPC permission boundary, open multi-channel `/api/control` and `/api/data`, and add Linux PTY, the `hosts` directory, and the `fs.*` APIs.
2. **Phase 2 (three Tailscale modes + client protocol contract)**: implement **Group 2 + Group 6**. Complete `tsnet`, host `tailscaled` (including the `0600` Unix socket `tailnet-serve`), and `login-server`, notification triggers, and the iOS and third-party client protocol contract.
3. **Phase 3 (SSH private multiplexed tunnel + `SSH_ASKPASS` + agent discovery + remote install)**: implement **Group 4**. Complete `ssh://` discovery and auto-start, forwarding and `dial-stdio` reuse, all 6 prompt types, `~/.ssh/config` import, and `kong server install`.
4. **Phase 4 (desktop 1-to-N `ServerHub` and multi-host workspace UI)**: implement **Group 5**. Complete the composite-key state migration, multi-host sidebar, remote folder picker, attachment upload, Remote Hosts settings, `SSHPromptCenter` cards, and full Stage 1 and Stage 2 acceptance.
