# L3 Engineering Architecture Specification: Multi-Network Auto-Mesh, Pairing v2, and iCloud Device Interconnect

- **Status**: Superseded by [mesh-and-store.md](mesh-and-store.md) (pre-SQLite `hosts.json` and client-side `applecloud_sync.go` consolidated into `kongd` + `kong.db`)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-18
- **Related specifications**: [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [kong-remote-protocol.md](kong-remote-protocol.md)

---

## 1. Background and Design Goals

The current multi-host configuration and pairing flow has clear gaps:

1. A pairing code and pairing link can bind to only one Tailscale HTTPS address, so devices on the same Wi-Fi LAN cannot pair directly, and the client rejects multi-address pairing input.
2. `remoteServeHandler` performs the `RestrictAccount` account check before `/api/pair/exchange`, so cross-account devices and tagged nodes cannot redeem a pairing code, and a same-account `tailscale_owner` carrying a Bearer token is downgraded to `paired_bearer`.
3. The desktop app has no pairing redemption entry. The copy button and the QR overlay are disconnected, successful redemption does not notify the initiator, and countdown and regeneration are missing.
4. Even when the device already runs system Tailscale, Kong still steers users toward a separate embedded `tsnet`. Multi-endpoint dialing waits serially with fixed timeouts (`8s`/`90s`) and never switches back to the LAN after connecting over a slow route. Settings splits the UI into separate "Server" and "Remote" pages.
5. Macs, iPhones, and iPads signed into the same iCloud account must scan a code or type an address by hand instead of forming a mesh automatically.

This specification defines the clean final design. It does not keep the legacy single-URL `#pair=` compatibility path or the redundant two-page settings split:

- **Automatic mesh within one iCloud account**: Apple devices sync their host card, access token, and shared Tailscale key through the CloudKit private database (`iCloud.app.kong`) and iCloud Keychain. Devices appear as soon as the app opens, with no scan and no typing.
- **Zero-configuration LAN and Tailscale discovery**: by default, adopt the local system `tailscaled` and scan online nodes in the same account. At the same time, enable a self-signed TLS LAN listener with a pinned public-key fingerprint (SPKI) plus mDNS (`_kong._tcp`) discovery, and support mutual trust through a 6-digit pairing code.
- **Multi-network pairing bundle (Pairing Bundle v2)**: one scan, deep-link tap, pasted code, or LAN 6-digit code returns the complete `HostCard` (`host_id`, name, all usable addresses, `tls_fingerprint`) and a long-lived token.
- **Concurrent staggered dialing with automatic fallback**: dial concurrently on a `250ms` ladder, track RTT and error cause per route, and automatically probe for and switch to a higher-priority LAN when the system network path changes.
- **Unified Devices and Network settings page**: desktop and mobile share one structure that manages the local channel, auto-discovery list, my devices, and authorized devices.

---

## 2. Intention Groups (Orthogonal Workstreams)

### Group 1: `[Transport & Security]` Fingerprint-Pinned TLS, Unified LAN Listener, and Pairing Auth Fixes

- **Scope**
  - Add `internal/kongd/mesh_tls.go`. Persist a 10-year ECDSA P-256 self-signed certificate at `<ServerDir>/mesh-tls.{crt,key}` (`0600`) and compute its SPKI SHA-256 fingerprint (`sha256:<64hex>`). The dialer validates both a pinned SPKI fingerprint and system-trusted roots, so it works with a LAN self-signed certificate and a Tailscale MagicDNS certificate from the same host.
  - Update `ServerSettings` and `NetworkStatus` (`internal/kongd/management_types.go`, `management.go`): add `LANEnabled` (default `true`), `DirectPort` (default `0`, auto-allocated and persisted, preferring `8421`), and `TailscaleMode` (`"auto"` by default, `"tsnet"`, or `"off"`). Status adds `TLSFingerprint`, `LANAddresses`, `TailscaleAddresses`, and `ActiveTailscaleMode`.
  - Add `internal/kongd/lan_listener.go` and wire it into `internal/kongd/server.go`: one listener serves LAN direct connections and system `tailscaled` IP connections over TLS. In `.test` unit-test binaries it does not bind `0.0.0.0` by default, avoiding macOS firewall prompts. Connections from Tailscale CGNAT and ULA ranges authenticate through `AuthorizeHostTailscaledTCP`. LAN connections use the anonymous `lan` source and rely on pairing credentials or `/api/pair/exchange`.
  - Fix `remoteServeHandler` in `internal/kongd/pairing.go`: `/api/pair/exchange` allows cross-account and LAN devices to redeem a valid one-time `nonce` or 6-digit pairing code when `RestrictAccount=true`. A connection already authenticated as `tailscale_owner` is not overwritten and downgraded to `paired_bearer`. Successful redemption and revocation both broadcast `pairing_changed` to local subscribers.
  - Extend `ClientOptions.TLSFingerprint` in `internal/kongd/client.go` and honor it in `dialTransport` and `HTTPClientForOptions`.
- **Invariant**
  - When a client is configured with `tls_fingerprint`, both a matching LAN self-signed certificate and a valid domain certificate connect. A man-in-the-middle certificate with a forged or altered fingerprint is rejected 100% of the time.
  - With `RestrictAccount=true`, cross-account and LAN devices can redeem `/api/pair/exchange` with a valid pairing code, and a `tailscale_owner` carrying a Bearer token keeps `tailscale_owner` privileges.
  - After pairing succeeds or a device is revoked, the server broadcasts `pairing_changed` immediately.

### Group 2: `[Tailscale Auto-Adopt & Discovery]` System `tailscaled` Adoption and Pure-Go mDNS Discovery

- **Scope**
  - Update `internal/kongd/tailnet.go` and `internal/kongd/tailscaled.go` to support `TailscaleMode = "auto"` (on by default). Prefer a running local `tailscaled`. In `.test` binaries, probe only when `TailscaledSocket` or a test stub is explicitly supplied, and never touch the real host daemon. When `Running && HaveNodeKey` is detected, reuse it automatically and fill `TailscaleAddresses` (`100.x.y.z:<DirectPort>` plus any enabled HTTPS domain). It works without requiring a Tailscale MagicDNS HTTPS certificate. When the system client is not running, wait quietly without a 2-second high-frequency poll so the user can switch to embedded `tsnet` on demand.
  - Add same-account Tailnet node discovery (`DiscoverTailnetHosts`): read `LocalClient.Status`, select nodes where `Online && UserID == Self.UserID && ID != Self.ID`, and probe each `/api/status` concurrently for a live host card.
  - Add `internal/kongd/mdns.go`: a pure-Go mDNS service publication and on-demand single scan built on `golang.org/x/net/dns/dnsmessage` and `ipv4` (`_kong._tcp.local.`). TXT records carry only `hid`, `lbl`, `fp`, and `port`. No external subprocess and no background polling timers.
  - Add the local management RPC `hosts.discover`, which merges same-account Tailnet discovery and LAN mDNS discovery while filtering out this machine and saved hosts.
- **Invariant**
  - When the machine is already signed in to system Tailscale, Kong immediately serves direct addresses and discovers same-account machines without a second sign-in or MagicDNS HTTPS.
  - When device discovery is not open, both LAN and Tailscale keep zero external processes and zero periodic probing.

### Group 3: `[Pairing Bundle v2 & Unified Exchange]` Multi-Network Pairing Payload, 6-Digit LAN Code, and Cross-Platform Redemption

- **Scope**
  - Rewrite `internal/kongd/pairing_types.go`, `pairing.go`, and `client_pairing.go`:
    - Define `HostCard`, `PairingBundle` (compact JSON plus base64url-encoded `kong://pair?b=<payload>`), and `PairingInfo` (deep-link code `Code`, 6-digit short `PIN`, full `Bundle`, and `ExpiresAt`).
    - `pairingService.exchange` accepts both a 64-character hexadecimal `token` and a 6-digit `pin`. Five wrong `pin` attempts immediately invalidate the current pairing session. Success returns a long-lived Bearer token and the server's complete `HostCard` with LAN and Tailscale addresses plus `tls_fingerprint`.
  - Update `internal/kongd/hosts.go`, `host_methods.go`, and `client_host_store_mobile.go`:
    - `HostRecord` gains `TLSFingerprint`. `hostStore.put` merges and deduplicates by `HostID`, so re-pairing the same machine updates its address list and token in place instead of creating duplicate hosts.
    - Add the `hosts.pair` RPC, which supports either a full pairing code or "LAN endpoint plus 6-digit code". Desktop and mobile share the same redemption and merge logic.
- **Invariant**
  - QR scan, pasted pairing code, and 6-digit code all redeem a complete multi-network `HostRecord` and store every reachable route on both desktop and mobile. Five consecutive wrong 6-digit attempts invalidate the current pairing code immediately.
  - Pairing the same remote host repeatedly never creates duplicate same-name entries.

### Group 4: `[Happy Eyeballs & Smart Failback]` Concurrent Staggered Dialing, Per-Route Health, and Fast-Network Fallback

- **Scope**
  - Refactor the dialer in `server_hub.go` from a serial blocking loop to a `250ms` staggered concurrent dial (Happy Eyeballs). Tighten the single-route timeout to `4s` for direct HTTPS/WSS/HTTP/TCP and `45s` for SSH.
  - Add `endpointRouteState` to record each endpoint's transport, active state, probing flag, RTT, and per-route error. When all routes fail, earlier route errors are preserved.
  - Debounce (`800ms`) and re-probe on system network path changes. When the current connection runs on a suboptimal route (`activeRouteIndex > 0`) and a higher-priority LAN endpoint comes back, build the new connection in the background and switch smoothly, then close the old slow connection. Provide an on-demand per-route speed test.
- **Invariant**
  - When the first-priority LAN is unreachable, the second-priority Tailscale route takes over within 1 second instead of waiting 8 seconds.
  - When idle and the network has not changed, there is no periodic speed-test or connection-probe traffic.

### Group 5: `[Apple iCloud Mesh]` Native `internal/applecloud` Module and Adaptive Provisioning Profile Signing

- **Scope**
  - Add the MyGo Swift native module `internal/applecloud` (`applecloud.go` + `swift/Package.swift` + `Sources/Applecloud/Applecloud.swift`):
    - Before any iCloud or Data Protection Keychain API, verify with `SecTaskCopyValueForEntitlement` that the process holds `com.apple.developer.ubiquity-kvstore-identifier` (and the embedded profile on iOS). When unsigned or without an embedded profile, return `"not_provisioned"` directly. Never trigger a system framework crash.
    - With valid entitlements and a signed-in iCloud user (verified via `CKContainer(identifier: "iCloud.app.kong").accountStatus()` / `ubiquityIdentityToken`), sync per-device `HostCard` JSON entries (host ID, name, endpoint list, fingerprint, SSH Agent) through `NSUbiquitousKeyValueStore` (`kong.mesh.host.<host_id>`), and store host access tokens plus the optional shared Tailscale Auth Key through synchronizable iCloud Data Protection Keychain.
    - Provide `WatchNetwork`, combining `Network.NWPathMonitor` with `NSUbiquitousKeyValueStore.didChangeExternallyNotification` so interface transitions and remote iCloud device updates trigger re-sync without polling.
  - Add `internal/applecloud` to the protected native module paths in `internal/selfdev/patchstack.go`, `patchstack_test.go`, and `internal/codexsvc/self_edit_instructions.go`.
  - Add `applecloud_sync.go` and wire it into `app`: when the local `kongd` starts and when the network changes, issue or reuse a persistent credential for iCloud mesh and publish this machine's card. Pull other Apple devices in the same account plus user-saved Linux hosts, filter out this machine's `HostID`, and merge them into the host list. Allow fake implementations in unit tests.
  - Update `script/build-selfedit-bundle.sh` and add `cmd/kong-host/entitlements-icloud.plist`: when `script/Kong.provisionprofile` (or `KONG_PROVISION_PROFILE`) exists, embed `Contents/embedded.provisionprofile` and sign with CloudKit and Keychain entitlements. When absent, keep the base entitlements so local development and E2E test bundles always launch.
- **Invariant**
  - Without an embedded profile, `go test`, `cua-pool` VMs, and regular Developer ID builds all run normally, the UI clearly states that iCloud sync is not enabled, and the app does not crash at launch.
  - With valid iCloud sync enabled on two devices in the same account, they appear in each other's host lists and connect without scanning a code.

### Group 6: `[Unified UI & Copy]` Merged Devices and Network Settings, Pairing Dialog, and Bilingual Copy

- **Scope**
  - Remove the separate `"remote"` category from `settingsCategories` and `config_meta.go`. Rename the former `"server"` page to "Devices & Network" and expose the same entry on desktop and mobile (mobile can open it by default).
  - Rework `server_settings.go` and `remote_hosts_ui.go`:
    - **Local service card** (desktop): server status and smooth updates, LAN switch and copyable address pill, Tailscale status (automatic system-client reuse or embedded sign-in), iCloud status summary, and a primary "Pair new device…" button.
    - **Pairing dialog**: a centered modal showing the QR code, large 6-digit code, one-click "Copy pairing code" button, live second-level countdown, "Regenerate" after expiry, and an immediate success state after a `pairing_changed` event.
    - **Auto-discovery area**: scanning LAN and same-account Tailnet when the page opens or refresh is clicked. Same-account Tailscale devices offer "Connect directly", while LAN devices offer an "Enter pairing code" dialog.
    - **My devices and remote hosts**: desktop and mobile both support "Paste pairing code" for form-free pairing. Host rows show source badges, active route, and latency. Expanding a host shows per-route RTT, errors, priority up/down controls, and per-route retest.
    - **Authorized devices and advanced section**: add and remove paired devices live. SSH import, `TERM` Guard, client labels and remote control, embedded `tsnet` parameters, and the shared Auth Key collapse into one advanced section.
  - Update `locales/en.json` and `locales/zh-Hans.json`, remove redundant keys, and regenerate `locales/catalog_gen.go`.
- **Invariant**
  - `go tool mygo i18n check .`, the plain-language scan, `go tool mygo vet .`, and `ui.Tester` snapshot tests all pass. Coverage includes both languages, desktop and mobile, `Animation Style: Off`, pairing redemption, multi-network fallback, and the three `TrackScroll` input types.

---

## 3. Non-Goals

1. **No cross-internet NAT traversal or self-hosted traffic relay without Tailscale (Layer 2)**: this change does not exchange public ports through CloudKit signaling or perform UDP/QUIC hole punching. That work belongs to a separate specification.
2. **No legacy fragmented compatibility code**: do not support the single-URL `#pair=` fragment protocol and do not keep the separate `"remote"` settings category or orphaned shortcut copy.
3. **No static provisioning profile in the repository**: developer signing profiles are injected through a local environment variable or `script/Kong.provisionprofile`. A private account profile is never committed to source control.

---

## 4. Execution and Acceptance Contract

1. Implement strictly in order from Group 1 through Group 6, and verify each Group's invariant when it is complete.
2. After changing localized copy and specification files, run `scan_jargon.py` to check plain expression.
3. Complete Stage 1 (`i18n check`, `generate`, `native check`, `vet`, the full `go test` suite, and `ui.Tester` snapshots) first. Then run Stage 2 (`cua-pool` isolated sandbox) covering both platforms' pairing, multi-network switching, and `TrackScroll` interactions. Finally run Stage 3 with a release-signed build and install it to `/Applications/Kong.app`.
