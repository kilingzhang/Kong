# L3 Architecture Spec: Zero-Account Cross-Network Direct Connect (Layer 2 P2P Hole Punching & Optional Self-Hosted Relay)

- **Status**: Superseded by [mesh-and-store.md](mesh-and-store.md) (pure-Go `internal/kongd/p2p` and client `server_hub.go` replaced by native `internal/irohp2p` and unified server mesh)
- **Complexity**: `L3 Architectural`
- **Date**: 2026-11-19
- **Related Specs**: [2026-11-18-multi-network-pairing-and-icloud-mesh.md](2026-11-18-multi-network-pairing-and-icloud-mesh.md) · [kong-remote-protocol.md](kong-remote-protocol.md)

---

## 1. Background & Design Goals

Building on Layer 1 multi-network pairing and iCloud automatic mesh networking, devices signed into the same Apple ID can already connect directly on the same LAN, but cross-network access (such as home Wi-Fi to an office Mac, or cellular 5G to a home Mac) still relies on Tailscale.

This specification defines the complete target architecture for Layer 2 **zero-third-party-account cross-network direct connect and optional self-hosted relay**:

1. **Zero-account cross-network direct connect (P2P)**:
   - Automatically discover public IPv6 addresses and router UPnP IGD / NAT-PMP mapped ports to support zero-signaling direct connections (`quic://<ip>:<port>`).
   - Probe NAT type and public mapped ports via free public STUN servers (domestic and international), and reuse Apple iCloud `NSUbiquitousKeyValueStore` as a private signaling channel for devices under the same Apple ID to trigger simultaneous dual-end UDP/QUIC hole punching (`p2p://<host_id>`).
   - Control signaling WebSockets, terminal streams, and file HTTP requests all multiplex over the same QUIC connection, so each remote device only needs to punch a hole once.
2. **Optional self-hosted encrypted relay (`kong relay serve` & standard TURN)**:
   - When both peers sit behind strict symmetric NAT (such as 4G/5G hotspots and strict corporate firewalls) or networks blocking UDP, automatically fall back to a user-configured self-hosted relay:
     - **One-command deployment**: Run `kong relay serve` on any VPS with a public IP to start a transparent encrypted byte relay over HTTPS/WebSocket (defaults to port 443/8443 to traverse UDP-blocking firewalls).
     - **Standard TURN compatibility**: Also supports existing RFC 5766 `turn://` / `turns://` server URLs, carrying QUIC traffic directly over a `net.PacketConn`.
   - **End-to-end encrypted, zero-trust relay**: The relay server only forwards ciphertext already encrypted with end-to-end TLS 1.3 (SPKI fingerprint pinned); relay nodes cannot decrypt or tamper with session contents.
   - **iCloud relay URL sync**: Entering a relay URL on any Apple device automatically syncs it via iCloud to all other Macs / iPhones / iPads on the same Apple ID.
3. **Low-power and bounded-retry invariants**:
   - When idle with no relay configured, perform zero background STUN polling, zero relay heartbeats, and zero external subprocess spawns.
   - Connection failures strictly follow the policy of stopping after at most 3 automatic retries and clearly reporting dual-end symmetric NAT causes until the user manually clicks "Retry" in Settings.

---

## 2. Orthogonal Intention Groups

### Group 1: `[P2P Base Transport]` UDP Socket Multiplexing, STUN/NAT Probing, IPv6 & UPnP/NAT-PMP

- **Scope**
  - Add pure-Go dependency `github.com/quic-go/quic-go` (supporting macOS, Linux, iOS).
  - Add `internal/kongd/p2p` package:
    - `demux.go`: RFC 7983 first-byte demultiplexer `demuxPacketConn`, sharing a single `*net.UDPConn` across STUN (first byte `0x00..0x03` with magic cookie `0x2112A442`), authenticated hole-punch packets (`KPG1`: first byte `0x1b` + `"KPG1"` + `kind` + 16-byte `sessionID` + 24-byte HMAC-SHA256), and QUIC traffic (`>= 0x40`).
    - `stun.go`: Pure-Go RFC 5389 STUN client querying multiple public STUN servers in parallel (defaults: `stun.miwifi.com:3478`, `stun.qq.com:3478`, `stun.cloudflare.com:3478`, `stun.l.google.com:19302`; injectable local STUN servers in tests), comparing `XOR-MAPPED-ADDRESS` to classify NAT type (`public` / `cone` / `symmetric` / `unknown`).
    - `portmap.go`: Pure-Go router NAT-PMP (RFC 6886) and UPnP IGD (SSDP + SOAP `AddPortMapping` / `DeletePortMapping`) with a 1.5s per-probe deadline; renews leases on demand only when mapping succeeds and releases mappings on exit.
    - `ipv6.go`: Enumerates global unicast IPv6 addresses (`2000::/3`), excluding link-local, loopback, Tailscale ULA `fd7a:115c:a1e0::/48`, and virtual bridge interfaces.
    - `punch.go`: Authenticated hole-punch coordinator sending `KPG1` probes and acknowledgments to peer candidate addresses; supports small-step port prediction bursts for single-sided Easy-Symmetric NAT; stops sending immediately upon the first received packet or timeout.
- **Invariants**
  - STUN probes, hole-punch packets, and QUIC share the exact same OS UDP socket so NAT-mapped ports match identically.
  - `KPG1` packets failing HMAC verification are silently dropped with zero reply (preventing UDP reflection amplification).
  - Zero periodic STUN polling and zero external command invocations when idle; `.test` binaries do not listen on `0.0.0.0` by default.
  - Deterministic unit tests cover `demuxPacketConn` routing, Cone vs Symmetric classification against two local STUN servers, and Cone↔Cone punching + invalid HMAC rejection under a virtual dual-NAT harness.

### Group 2: `[QUIC Server & Client]` `quic://` Direct Connect, `p2p://` Session Multiplexing & Local RPC

- **Scope**
  - Extend `ServerSettings` and `NetworkStatus` (`internal/kongd/management_types.go`, `management.go`):
    - Add `P2PEnabled` (default `true`), `RelayURL` (optional; supports `kong-relay://`, `https://`, `turn://`, `turns://`), and `STUNServers` (optional override list) to `ServerSettings`.
    - Add `P2PEnabled`, `P2PPort`, `NATType`, `PublicAddresses` (statically reachable `quic://` addresses: public IPv6 / UPnP mapped addresses), `P2PAddresses` (`p2p://<host_id>`), `RelayState` (`disabled` / `connecting` / `connected` / `error`), and `RelayError` to `NetworkStatus`.
  - Add `internal/kongd/p2p_listener.go` and wire into `internal/kongd/server.go`:
    - Start a UDP + QUIC listener paired with `DirectPort` in `kongd` (reusing existing `mesh-tls.{crt,key}`, TLS 1.3, ALPN `kong-p2p/1`, `KeepAlivePeriod: 15s`, `MaxIdleTimeout: 60s`).
    - Adapt each accepted bidirectional `*quic.Stream` into a `net.Conn` and pass it into `http.Server{Handler: s.remoteServeHandler(s.authorizeP2PRequest)}`.
    - `authorizeP2PRequest` returns an anonymous `p2p` source; existing `remoteServeHandler` enforces pairing Bearer token authentication. Disallow redeeming 6-digit pairing codes over public `p2p` and `relay` channels (6-digit codes remain LAN-only), and enable QUIC handshake rate limiting (RFC 9000 Retry on bursts) plus a max concurrent connection cap.
  - Extend `internal/kongd/client.go`:
    - Support `quic://<host>:<port>` and `p2p://<host_id>` (the latter via `ClientOptions.P2PDial` injecting signaling and punch/relay dialers). Cache the established `*quic.Conn` on `Client` on first connect so subsequent control WebSockets, terminal WebSockets, and `Client.HTTPClient` multiplex via `OpenStreamSync` and close cleanly when `Client` closes.
  - Add local management RPCs (`internal/kongd/p2p_methods.go`, `client_p2p.go`):
    - `p2p.probe` (refresh NAT type and public candidate addresses on demand).
    - `p2p.accept_offer` (for the desktop iCloud signaling bridge to wake local `kongd`: verify HMAC, gather local candidates, asynchronously punch toward the initiator, and return the answer payload).
- **Invariants**
  - `quic://` and `p2p://` enforce SPKI fingerprint pinning and Bearer token auth 100% of the time; forged certificates are rejected 100% of the time.
  - Multiple control and terminal streams to the same host multiplex over a single connected QUIC connection without re-punching.
  - Existing LAN / Tailscale / SSH channel behavior remains 100% unchanged.

### Group 3: `[Optional Self-Hosted Relay]` `kong relay serve` Transparent Encrypted Relay & Standard TURN Client

- **Scope**
  - Add `internal/kongd/relay` package:
    - **Kong self-hosted relay server & client** (`kong_relay.go`):
      - Server listens on a single HTTPS/TLS port (supporting custom certificates or auto-generating a persistent self-signed cert and printing `tls_fingerprint`; also supports `--insecure-http` behind Caddy/Nginx TLS reverse proxies).
      - Exposes two WebSocket endpoints: `/relay/host?host_id=...` (long-lived server registration carrying the relay shared token) and `/relay/dial?host_id=...` (client dial carrying the relay shared token).
      - Once matched on `host_id`, bridges the two connections transparently via full-duplex binary WebSocket frames (`net.Conn`). The client performs end-to-end TLS 1.3 handshake (pinned to `host.TLSFingerprint`) directly over that `net.Conn` before running Kong control/terminal protocols.
      - Prints a concise shareable URL: `kong-relay://<token>@<host>:<port>?fp=sha256:...` (or `kong-relay://<token>@<host>:443`).
    - **Standard RFC 5766 TURN UDP client** (`turn_client.go`):
      - Parses `turn://user:pass@host:port`, executes Allocate (with 401 Nonce/Realm MD5 auth), Refresh, CreatePermission, and Send/Data Indication, wrapped as a `net.PacketConn` directly usable by `quic.Transport`.
  - Register `kong relay serve` in `internal/servercli/cli.go` and `cmd/kong/main.go`, supporting `--listen`, `--token`, `--cert`, `--key`, `--state-dir`, and `--insecure-http`, auto-generating a random token on first launch and printing a relay URL ready to paste into Kong Settings.
  - Wire relay registration client into `internal/kongd/server.go`: start a single lightweight registration session only when `ServerSettings.RelayURL` is non-empty (exponential backoff, state written to `NetworkStatus.RelayState`); disconnect immediately and drop to zero background connections when `RelayURL` is cleared.
- **Invariants**
  - End-to-end encryption: relay nodes forward only ciphertext, cannot inspect session data, and cannot spoof the target host's `tls_fingerprint`.
  - Zero network requests and zero resident goroutines when `RelayURL` is unset.
  - Integration tests cover end-to-end Kong RPC traffic through `kong relay serve`, invalid relay token rejection, mismatched host `tls_fingerprint` rejection, and data relay through a local mock TURN server.

### Group 4: `[iCloud Signaling & Cross-Device Sync]` `internal/applecloud` Native Extension & `applecloud_sync.go` Bridge

- **Scope**
  - Extend `internal/applecloud` (`applecloud.go`, `swift/Sources/Applecloud/Applecloud.swift`; regenerate `applecloud_native.go` and verify with `go tool mygo native check internal/applecloud`):
    - `PublishP2PSignal(ctx, key, payloadJSON string) error`: write time-bounded hole-punch signals (key prefix `kong.p2p.sig.`) to private `NSUbiquitousKeyValueStore` and synchronize immediately.
    - `FetchP2PSignals(ctx, prefix string) ([]P2PSignal, error)`: read non-expired signals matching the prefix and automatically purge stale signal keys older than 60 seconds.
    - `SaveSharedRelayURL(ctx, relayURL string) error` / `LoadSharedRelayURL(ctx) (string, error)`: all secrets (per-host pairing tokens, shared Tailscale Auth Keys, shared self-hosted relay/TURN URLs) **sync strictly via end-to-end encrypted iCloud Data Protection Keychain**, never `NSUbiquitousKeyValueStore`; KVS stores only non-sensitive host coordinates and 60s ephemeral punch signals.
  - Extend `applecloud_sync.go`:
    - When publishing the local `CloudHostCard`, include static public `quic://` (IPv6 / UPnP) and `p2p://<host_id>` alongside LAN / Tailscale addresses in the candidate list.
    - On `NSUbiquitousKeyValueStore.didChangeExternallyNotification`, fetch incoming punch offers targeting the local `HostID` (`kong.p2p.sig.req.<selfHostID>.<sessionID>`), invoke local `kongd`'s `p2p.accept_offer` to start concurrent punching, and write the answer back to `kong.p2p.sig.ans.<sessionID>`.
    - When dialing `p2p://<targetHostID>`, `dialP2PWithICloud` gathers candidates on a temporary local UDP socket → publishes `req` → awaits `ans` → sends `KPG1` punch packets concurrently with the peer → establishes QUIC; if both peers are `symmetric` or punching times out with a relay configured, automatically falls back to the encrypted relay (`kong-relay://` or `turn://`).
    - Automatically sync and pull the shared relay URL for the same Apple ID into local config.
- **Invariants**
  - Continues reusing the existing `SD58V5WA54.app.kong` provisioning profile with no extra CloudKit production schema deployment; degrades gracefully without crashing when the entitlement is absent.
  - Signaling keys enforce strict 60-second TTL cleanup so KVS quota is never exhausted.
  - Unit tests use a fake iCloud backend to verify full dual-node "offer → answer → concurrent punch → QUIC connect" and "dual symmetric NAT → automatic relay fallback" end to end.

### Group 5: `[Multi-Route Dialing & Bounded Retries]` `server_hub.go` Happy Eyeballs Priority & Clear Diagnostics

- **Scope**
  - Update route classification, ordering, and dialing in `server_hub.go`:
    - Priority order: **LAN (`https://192.168...`) → Static direct QUIC (`quic://`) → Tailscale (`https://100...` / `*.ts.net`) → P2P hole punch (`p2p://`) → SSH (`ssh://`)**.
    - Set `p2p://` route timeout to 12 seconds (covering iCloud signaling round-trip + UDP hole punching + optional relay fallback), staggered concurrently behind higher-priority routes (if LAN connects immediately, cancel P2P signaling right away to avoid wasted traffic).
    - Label the active transport accurately: `lan`, `p2p` (covering `quic://` and direct UDP hole punch), `relay` (via `kong-relay` / TURN), `tailscale`, `ssh`.
    - When P2P fails due to dual-end symmetric NAT with no relay configured, record clear, actionable error copy and strictly stop after at most 3 automatic retries until the user clicks Retry.
    - When the active connection is `p2p` / `relay` / `tailscale` and a system network change brings back LAN reachability, probe in the background and smoothly fail back to LAN.
- **Invariants**
  - When LAN is reachable, P2P signaling cancels immediately upon LAN connect with zero superfluous iCloud writes.
  - Under dual-end symmetric NAT with no relay, attempts stop after at most 4 tries (initial + 3 backoff retries) without entering an infinite retry loop.

### Group 6: `[Unified UI & Copy]` Devices & Network P2P / Relay Settings, Status Badges & Two-Stage Verification

- **Scope**
  - Update `devices_settings.go` and `devices_remote_ui.go`:
    - **This Mac Service card**: add a "Cross-Network Direct (P2P)" toggle and current NAT status description (Public Direct / Hole-Punchable / Symmetric NAT / Connected via Self-Hosted Relay), plus an on-demand "Check Network" button.
    - **My Devices cards**: display `P2P Direct` / `Relay` transport badges and live latency; expanding the route list clearly shows each candidate route (LAN / QUIC / P2P / Tailscale) and error reasons.
    - **Advanced Network & SSH collapsible section**: add a "Self-Hosted Relay / TURN (Optional)" input and Save button, plus a one-click Copy `kong relay serve` command button; saving syncs across devices on the same Apple ID via iCloud.
  - Update `locales/en.json` and `locales/zh-Hans.json`, regenerate `locales/catalog_gen.go`, and run `scan_jargon.py` to keep copy clear and direct.
  - Add headless UI tests and EN/zh-Hans PNG snapshots (covering P2P direct connect, relay connect, dual-symmetric-NAT retry stop, self-hosted relay config, and `Animation Style: Off`).
- **Invariants**
  - `go tool mygo i18n check .`, `go tool mygo generate .`, `go tool mygo native check internal/applecloud`, `go tool mygo vet .`, all targeted tests, and headless snapshots pass.
  - Stage 2 `cua-pool` isolated VM real-app verification and Stage 3 Developer ID signed install to `/Applications/Kong.app` pass.

---

## 3. Impact Scope & Compatibility Boundaries

- **Shared modules & new dependencies**:
  - Adds pure-Go dependency `github.com/quic-go/quic-go`.
  - Modifies native Swift module `internal/applecloud` (protected native path).
  - Extends `ServerSettings`, `NetworkStatus`, `ClientOptions`, `servercli`, and `server_hub.go`.
- **Compatibility policy**:
  - All new JSON fields carry `omitempty` and sensible defaults (`P2PEnabled` defaults to `true`, `RelayURL` defaults to empty), staying backward-compatible with existing config files and older clients.

---

## 4. Non-Goals

- Do not host or rely on Kong-operated public signaling or relay servers.
- Do not build a separate standalone signaling server for non-iCloud cross-account or Linux devices (non-iCloud devices can connect via static public `quic://` or self-hosted `kong relay`).
- Zero background STUN polling and zero heartbeat traffic when idle with no relay configured.
- Keep code changes strictly scoped to the 6 intention groups above without unrelated refactors or reformatting.

---

## 5. Execution & Acceptance Contract

1. Implement strictly in order from Group 1 → Group 6, running targeted tests for each group's invariants before advancing.
2. Run `scan_jargon.py` on all edited docs and `locales/` copy to ensure plain, direct wording.
3. After all 6 groups complete, run in order:
   - **Stage 1**: local headless checks (`i18n check`, `generate`, `native check`, `vet`, targeted and affected package tests, EN/zh-Hans `ui.Tester` snapshot review).
   - **Stage 2**: isolated `cua-pool` VM GUI verification (P2P toggle, NAT probe, self-hosted relay setup & end-to-end connectivity, dual-symmetric-NAT bounded retry stop, route expansion, `Animation Style: Off`, and clean process teardown).
   - **Stage 3**: Developer ID + iCloud-entitled build via `./script/build-creation-bundle.sh` and install to `/Applications/Kong.app` via `kong update install`.
