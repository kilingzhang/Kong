# Kong Remote Protocol Contract (`kong.control.v1` & `kong.terminal.v1`)

Status: Superseded by [mesh-and-store.md](mesh-and-store.md) (legacy `ServerHub`, `hosts.json`, single-URL `#pair`, and 6-tier admission replaced by `GatewayClient`, server mesh, `kong.db`, and 2-tier local/external admission)  
Audience: Kong Desktop (`Kong.app`), `kong` CLI, Kong iOS, and third-party clients.

---

## 1. Endpoint Schemes & Ladder Dialing

A `HostRecord` stores an ordered `endpoints: string[]` list. Multi-host clients try each endpoint in order with bounded timeouts (`<= 3s` for direct sockets/HTTP, `<= 10s` for SSH tunnels) and use the first healthy connection.

| Scheme | Example | Transport | Default Admission |
| --- | --- | --- | --- |
| `unix://` | `unix:///Users/example/Library/Application%20Support/Kong/server.sock` | Local Unix domain socket (`0600`) | `peer_credentials` (same UID) |
| `https://` / `wss://` | `https://kong-mac.tailnet.ts.net` | TLS 1.2+ HTTP / WebSocket | `tailscale_owner`, `tailscale_identified`, or `paired_bearer` |
| `http://` / `ws://` | `http://100.64.0.12:8421` | Plaintext HTTP / WebSocket (Tailnet / loopback) | `tailscale_*`, `login_server`, or `paired_bearer` |
| `tcp://` | `tcp://127.0.0.1:8421` | HTTP / WebSocket over TCP | `paired_bearer` (or `anonymous` when `--allow-anonymous` is set) |
| `ssh://` | `ssh://dev@buildbox:2222` | Private OpenSSH `ControlMaster` tunnel forwarding remote Unix socket | `peer_credentials` on remote host |

### Server-Only Extra Listener Schemes (`--extra-listen`)
- `tailnet://[host]:port`: Direct TCP listener verified strictly via host `tailscaled` `WhoIs(remoteAddr)`. `Tailscale-User-*` HTTP headers are ignored on TCP so callers cannot spoof identity.
- `tailnet-serve://unix/<abs_path>`: `0600` Unix socket behind local `tailscale serve`. Verifies same-UID peer credentials on the Unix socket before reading `Tailscale-User-Login` / `Tailscale-User-Name`.
- `login-server://unix/<abs_path>` or `login-server://[host]:port`: Reverse-proxy listener verified by `X-Kong-Login-*` headers and HMAC-SHA256 (`KONG_LOGIN_SERVER_SECRET` / `--login-server-secret`, `+-60s` timestamp window).

### Host Identity Equivalence (`host_id`)
Every `kongd` instance persists a random 128-bit identifier at `<StateDir>/host_id` (`hostid:<32-hex>`) with `0600` permissions and returns it in `GET /api/status`, `server.status`, `server.whoami`, and `server.bootstrap`. Clients compare `remote.host_id == local.host_id` to detect when a remote URL points back to the local machine.

---

## 2. Six-Tier Admission Matrix & Privilege Boundaries

| Admission (`Principal.admission`) | `Principal.kind` | Allowed Operations | Blocked Operations (`403 refused`) |
| --- | --- | --- | --- |
| `peer_credentials` | `peer` (`uid == server_uid`) | All workspace, terminal, FS/Git, `hosts.*` (with tokens), `management.*`, `server.stop`, `selfdev.*` | None |
| `tailscale_owner` | `tailscale_owner` | Workspace (`codex.*`), `terminal.*`, `fs.*`, `hosts.list` (secrets redacted), `client.*` (subject to `RemoteControl`) | `management.*`, `server.tailscale.*`, `server.stop`, mutating `selfdev.*`, `hosts.put`/`hosts.remove` |
| `tailscale_identified` | `tailscale_identified` | Same as `tailscale_owner` **only when** `allow_tailnet_members == true && restrict_account == false` | Same as `tailscale_owner` |
| `paired_bearer` | `paired_bearer` | Same as `tailscale_owner` until revoked via `management.pairing.revoke` | Same as `tailscale_owner` |
| `login_server` | `login_server` | Same as `tailscale_owner` | Same as `tailscale_owner` |
| `anonymous` | `anonymous` | Allowed only when `--allow-anonymous` is explicitly passed; same privilege ceiling as `paired_bearer` | Same as `tailscale_owner` |

### Pairing Exchange & Session Cookies
1. A local peer calls `POST /api/pairing` or `management.pairing.create` to mint a 2-minute single-use URL: `https://<tailnet-domain>/#pair=<64-hex-nonce>`. The fragment is not sent to the server on the initial `GET /`.
2. The client scrubs `location.hash` and sends:
   ```http
   POST /api/pair/exchange HTTP/1.1
   Content-Type: application/json

   {"token": "<64-hex-nonce>", "label": "iPhone 17 Pro"}
   ```
3. Response (`200 OK`):
   ```json
   {"token": "<64-hex-bearer-token>"}
   ```
   On HTTPS, the server also sets `Set-Cookie: __Host-kong_session=<token>; Path=/; HttpOnly; Secure; SameSite=Strict; Max-Age=31536000` (or `kong_session` on local HTTP).
4. Native clients store `<token>` in Keychain / `hosts.json` and send `Authorization: Bearer <token>`. Browser-based clients rely on the `HttpOnly` session cookie.
5. Revoking a paired client (`management.pairing.revoke`) removes the credential hash from `<ServerDir>/paired-clients.json` and immediately closes all active WebSocket connections for that `paired_client_id` with close code `1008` (`WSClosePolicyViolation`).

### WebSocket Origin & Compression Rules
- When a browser sends an `Origin` header, `kongd` requires same-origin (`Origin` host == `Host` header) unless the origin matches `--websocket-origin-pattern`. Missing `Origin` headers are allowed only for header-authenticated (`Authorization: Bearer`), `peer_credentials`, `tailscale_*` WhoIs, or single-use `ticket` upgrades. They are never allowed for cookie-authenticated upgrades.
- `kongd` negotiates RFC 7692 stateless `permessage-deflate; server_no_context_takeover; client_no_context_takeover` when offered by the client. Every message remains capped at `1 MiB` (`MaxMessageBytes = 1048576`) after decompression.

---

## 3. Control Plane Protocol (`kong.control.v1`)

### Endpoint & Handshake
Connect to `GET /api/control` with header `Sec-WebSocket-Protocol: kong.control.v1`.

1. **Client sends `hello` within 5 seconds** (text JSON frame):
   ```json
   {
     "type": "hello",
     "protocol": "kong.control.v1",
     "api_revision": 1,
     "api_min_revision": 0,
     "reconnect_token": "",
     "client_info": {
       "name": "Kong iOS",
       "kind": "ios",
       "version": "0.2.5",
       "label": "Dev iPhone",
       "actions": [],
       "remote_control": false
     }
   }
   ```
2. **Server replies with `welcome`**:
   ```json
   {
     "type": "welcome",
     "protocol": "kong.control.v1",
     "limits": {"max_message_bytes": 1048576},
     "client": {
       "id": "client:4a8b...",
       "reconnect_token": "9f1c...",
       "resumed": false
     },
     "features": [
       "moejs_plugins",
       "moejs_scripts",
       "compat_translator",
       "reverse_rpc",
       "permessage_deflate",
       "data_tickets",
       "hosts_overlay",
       "workspace_fs"
     ],
     "api_revision": 1,
     "api_server_revision": 1,
     "api_min_revision": 0
   }
   ```
   `reconnect_token` is valid for 60 seconds after an unclean disconnect and only resumes when the new connection authenticates as the same principal identity (`UID`, `TailnetUserID`/`TailnetLogin`, `PairedClientID`, or `LoginUser`).

### Request / Response / Event Envelopes
- **Client Request**:
  ```json
  {"type": "request", "id": "req-1", "method": "server.bootstrap", "payload": {"want_data_tickets": true}}
  ```
- **Server Response**:
  ```json
  {"type": "response", "id": "req-1", "seq": 4, "payload": { ... }}
  ```
  or on failure:
  ```json
  {"type": "response", "id": "req-1", "seq": 4, "error": {"code": "refused", "message": "...", "status": 403}}
  ```
- **Server Event**:
  ```json
  {"type": "event", "seq": 5, "payload": {"type": "codex_session_event", "payload": { ... }}}
  ```

### Core Multi-Host RPC Methods
- `server.bootstrap` (`{"want_data_tickets": true}`) -> returns `server_status`, `state`, `plugins`, `codex_index`, `terminals`, `data_tickets` (`terminal_id -> single-use 15s ticket`), and `hosts`.
- `terminal.ticket` (`{"id": "<terminal_id>"}`) -> `{"ticket": "<single-use 15s hex token>", "expires_in_sec": 15}` for opening `/api/data` on clients that cannot attach custom headers.
- `hosts.list`, `hosts.put`, `hosts.remove` -> reads/mutates the `<StateDir>/hosts.json` + `<StateDir>/hosts.toml` host directory overlay (`hosts_changed` event emitted only when effective state changes).
- `fs.list`, `fs.mkdir`, `fs.stat`, `fs.read` (`<= 512 KiB` per chunk, `utf8` or `base64`), `fs.git_info`, `fs.git_diff` (`<= 384 KiB`), `fs.upload_attachment` (`<= 512 KiB` per chunk, `<= 32 MiB` total).
- Reverse RPC: `client.perform` -> `client_perform_requested` event -> `client.reply`. Non-local callers require `target.remote_control == true`, and only the exact target connection may answer `client.reply`.

---

## 4. Binary Terminal Data Plane (`kong.terminal.v1`)

### Endpoint
Connect to `GET /api/data?terminal_id=<id>&ticket=<single_use_ticket>` (or with session cookie / `Authorization: Bearer`) and `Sec-WebSocket-Protocol: kong.terminal.v1`. All frames use WebSocket **Binary** messages (`opcode = 2`). Each frame begins with a 1-byte opcode:

| Byte `0` | Name | Direction | Wire Payload (`frame[1:]`) |
| --- | --- | --- | --- |
| `1` | `OpFrame` | Server -> Client | `[cols: uint16BE][rows: uint16BE][vt_bytes...]`: initial full screen snapshot on attach, followed by live PTY VT output chunks. |
| `2` | `OpMeta` | Server -> Client | UTF-8 JSON `SessionInfo` (`id`, `cwd`, `shell`, `title`, `cols`, `rows`, `running`, `exit_code`). |
| `3` | `OpInput` | Client -> Server | Raw UTF-8 / VT input bytes written to the PTY master (`\r`, `\x1b[A`, bracketed paste, etc.). |
| `4` | `OpResize` | Client -> Server | `[cols: uint16BE][rows: uint16BE]` (4 bytes total after opcode; applies `TIOCSWINSZ`). |
| `5` | `OpClear` | Client -> Server | Empty payload: clears server-side VT scrollback/screen state. |
| `6` | `OpTheme` | Client -> Server | `[fgR,fgG,fgB, bgR,bgG,bgB, curR,curG,curB, hasCur(0|1), p0R,p0G,p0B ... p15R,p15G,p15B]` (58 bytes after opcode): updates server-side `libghostty-vt` OSC 10/11/4 color query responses. |
| `7` | `OpReset` | Server -> Client | Empty payload: instructs the client terminal emulator to reset state before the next `OpFrame`. |
