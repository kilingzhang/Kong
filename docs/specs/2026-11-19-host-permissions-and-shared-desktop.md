# L3 Architecture Spec: Host Permission Unification & Shared Desktop

- **Status**: Superseded by [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) (historical implementation record)
- **2026-11-23 Evolution Note**: The path where Terminal / Agent / CUA delegated screenshots and desktop control via the `kong remotehost` CLI has been removed. The internal host-side native module and adapter layer were renamed to `internal/remotehost` and `internal/remotehostsvc` (paired with client-side `internal/remoteview`), unifying the wire protocol (`remotehost.*` RPC / `kong.remotehost.v1`) and internal implementation.
- **Source Baseline**: Local workspace, `HEAD 4283f5a`. Section 2 records historical machine observations; Section 20 lists pending acceptance tests.
- **Complexity**: `L3 Architectural`
- **Date**: 2026-11-19
- **Related Specs**: [kong-remote-protocol.md](kong-remote-protocol.md) · [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) · [2026-11-19-p2p-direct-and-relay.md](2026-11-19-p2p-direct-and-relay.md)

---

## 1. Conclusion

`Kong Server.app` (`app.kong.server`) is the sole owner of these host capabilities, ending the split where `Kong.app` and `Kong Server` each requested their own Screen Recording and Accessibility permissions.

Target model:

```text
┌─────────────── Clients (Display & Dispatch Only — Hold Zero Host TCC) ──────────────────┐
│  Local Kong.app (Unix Socket)   Remote Mac Kong.app / iPad / iPhone (LAN/Tailnet/P2P)  │
└──────────────────────┬───────────────────────────────────────────┬─────────────────────┘
                       │ kong.control.v1 + kong.remotehost.v1         │
                       ▼                                           ▼
┌────────────────────── Mac Server Hub: Kong Server.app (app.kong.server) ───────────────┐
│                                                                                        │
│  [Same Process: Sole Owner of Screen Recording & Accessibility TCC]                    │
│   ├── kongd           Unified RPC gateway, auth, control lease, audit, /api/host/stream│
│   ├── serverui        Hidden AppKit loop (Accessory mode) + permissionflow + tray stop │
│   ├── remotehost      ScreenCaptureKit + VideoToolbox + AXUIElement + CGEvent          │
│   ├── agentsvc ──────► Spawns & manages codex app-server subprocesses ─┐               │
│   └── termsvc  ──────► Spawns & manages Terminal PTY / shell children ─┼─► Uses server │
│                                                                │   remotehost via      │
│                                                                │   local Unix Socket   │
│                                                                └───────────────────────┘
└────────────────────────────────────────────────────────────────────────────────────────┘
```

Calls in the diagram fall into two categories:

- **Internal server sharing**: `remotehost`, `agentsvc` (managing Codex), and `termsvc` (managing terminals) all live inside Server. Subprocesses call back into the same Server via `kong remotehost` (over local Unix Socket) for screenshots or desktop actions. `KONG_SERVER_SOCK` is only used to locate the service address; Server still validates the caller's origin and authorization.
- **Local / remote client connections**: `Kong.app` on Mac and `Kong` on iPad / iPhone are clients that share the same `Kong Server.app` capabilities over RPC and media streams.

- **Screen Recording**: Owned solely by `app.kong.server`.
- **Accessibility**: Owned solely by `app.kong.server`.
- **`Kong.app`**: Retains its own client permissions such as Microphone, Camera, and Notifications, but no longer requests or invokes macOS Screen Recording or Accessibility directly.
- **iPad / iPhone**: Pure clients. They only request their own Microphone, Camera, Photos, Notifications, and Local Network permissions, with no macOS host-level TCC dependencies.
- **Terminal / Codex / CUA**: Run inside the `Kong Server` process tree, but product workflows no longer rely on their own TCC identity; instead they invoke Server's remotehost RPCs rather than calling `screencapture`, `osascript`, or raw AX APIs directly.
- **No separate Host Agent**: Per explicit product decision, `Kong Server` owns this directly. A standalone agent would add another resident process, IPC layer, and signing identity without sufficient benefit.

Actual Screen Recording and Accessibility API calls must execute inside `Kong Server` itself so that permission checks, authorization guides, and system API invocations always resolve to the single bundle identity `app.kong.server`. Subprocesses use capabilities via RPC without assuming a product-level TCC identity.

---

## 2. Background & Confirmed Facts

### 2.1 Historical Machine Permission State

Read-only inspection on 2026-11-19 recorded four TCC entries:

```text
kTCCServiceScreenCapture | app.kong        | granted
kTCCServiceScreenCapture | app.kong.server | granted
kTCCServiceAccessibility | app.kong        | denied
kTCCServiceAccessibility | app.kong.server | granted
```

The user observing `Kong Server` requesting permissions was real, not a misattribution.

### 2.2 Actual Trigger Behind the Screen Recording Prompt

During a live test on 2026-11-19, a Codex session ran:

```sh
/usr/sbin/screencapture -x /Users/dev/Kong/.cua-xcode-cloud/shell-screen.png
```

Which returned:

```text
could not create image from display
```

Simultaneous TCC logs showed:

```text
responsible = app.kong.server
responsible_path = .../Kong Server.app
accessing = com.apple.screencapture
requesting = com.apple.replayd
```

This demonstrates:

1. `Kong Server` did not contain product code explicitly taking screenshots on its own.
2. A CUA test command invoked `screencapture`.
3. macOS attributed that access to `Kong Server.app` as the responsible process.
4. `LSUIElement=true` only hides the Dock icon and menu bar; it does not suppress TCC attribution.

Therefore, we can no longer state "Kong Server never requests permissions." The accurate statement is:

> In this incident, macOS attributed subprocess-triggered screen access to `Kong Server.app`. Product-provided screenshot and desktop control actions must be executed directly by Server. System permission attribution for arbitrary user-launched tools is determined by macOS.

### 2.3 `Kong.app` Is Not Pure UI

`Kong.app`'s `Contents/MacOS/Kong` is a thin launcher that `dlopen`s `Contents/Frameworks/libKongCore.dylib`. UI, sessions, service management, and Codex client logic live inside `libKongCore.dylib`.

However, "the UI contains logic" does not mean "the UI should hold host-level TCC." The boundary in this spec is:

- `Kong.app` keeps UI, sessions, and Agent client logic.
- `Kong.app` no longer calls Screen Recording or Accessibility APIs directly.
- `Kong.app` calls `Kong Server`'s remotehost RPCs over the local Unix socket.

### 2.4 Signing & TCC Upgrade Breakpoint

As of the 2026-11-19 read-only inspection:

- The running helper is already Developer ID signed with `Identifier=app.kong.server`.
- The helper already includes `CFBundleIconFile=AppIcon.icns` and `Contents/Resources/AppIcon.icns`.
- However, the `csreq` stored in TCC for `app.kong.server` still held the old ad-hoc helper's cdhash.

This means:

- The missing icon issue is already fixed in source and the current helper bundle.
- Existing TCC records do not yet match the new Developer ID helper.
- Grants from an old ad-hoc signature may not match the Developer ID helper. After switching, prompt the user based on Server's actual permission check result. Whether a system prompt appears, whether a restart is needed, and whether grants survive across versions are verified by the Section 20 VM cases.

Never use `tccutil reset` or wipe the TCC database to "solve" this.

---

### 2.5 Existing Pre-Implementation Code Behavior

| Entry Point | Current Behavior & Design Dependencies |
| --- | --- |
| [terminal_methods.go](../../internal/kongd/terminal_methods.go), [management.go](../../internal/kongd/management.go), [tunnel.go](../../internal/kongd/sshtunnel/tunnel.go) | `terminal.create` does not currently retain the creator's Principal; SSH can forward to the local Unix socket; `sameUserManagement` only checks same UID. Tool attribution and local UI verification required by Section 10 must be added |
| `applecloud_sync.go` (migrated to [mesh_registry.go](../../internal/kongd/mesh_registry.go)), [pairing.go](../../internal/kongd/pairing.go) | `ensureICloudMeshToken` issues (and upgrades legacy records in place to) view+control desktop credentials by default for devices on the same iCloud account, synced via end-to-end encrypted iCloud Keychain. `remoteServeHandler` must still verify desktop credentials even when `tailscale_owner` matches |
| [tickets.go](../../internal/kongd/tickets.go) | `consume` returns the issuing principal by ticket and resource. New media routes add redeemer and live-authorization checks per §12.1 while keeping legacy terminal paths intact |
| [staging.go](../../internal/kongd/staging.go), [paths.go](../../internal/kongd/paths.go), [server_update.go](../../server_update.go) | Version directory is shared across endpoints; current `Versions/Current` points directly to the app; updates check active Agent turns mainly. Sections 18 and 19 specify new activation and rollback behavior |

---

## 3. Goals & Non-Goals

### 3.1 Goals

1. `Kong Server` becomes the sole TCC owner for macOS Screen Recording and Accessibility.
2. `Kong.app`, Terminal, Codex, CUA, and iPad all consume Server's capabilities through the same remotehost RPCs.
3. `Kong.app` and iPad no longer trigger macOS Screen Recording or Accessibility prompts.
4. Support screen snapshots, live screen viewing, remote mouse/keyboard input, and Accessibility semantic actions.
5. Remote capabilities are disabled by default and authorized per device.
6. All remote screen viewing and desktop control actions are audited without logging pixel contents or typed text.
7. Helper updates no longer invalidate permissions repeatedly due to changing ad-hoc signatures.
8. iPad/iOS connects to Macs in pure-client mode with zero macOS TCC dependencies.

### 3.2 Non-Goals

- Do not split out a separate `Kong Host Agent`.
- Do not implement system audio capture.
- Do not move the microphone to the server; microphone remains on the recording client device.
- Do not allow iPad to remotely click macOS TCC permission dialogs.
- Do not expose AppleScript, arbitrary script execution, or arbitrary shell execution.
- Do not treat the TCC database as the source of product state.
- Do not auto-click or reset TCC dialogs on physical machines.
- Do not modify an active running server until the user finishes active sessions and confirms the switch.

---

## 4. Core Design Decisions

### D1. `Kong Server` Is the Sole Host Capability Owner

Screen Recording and Accessibility belong to `app.kong.server`. `Kong.app` displays status and issues requests, never acting as a TCC principal.

`Kong.app` still holds its own Microphone, Camera, and Notification permissions because those are local client capabilities rather than host-wide "control this entire Mac" capabilities.

### D2. `Kong Server` Runs a Hidden MyGo UI Loop on macOS

`permissionflow.Guide` must run inside the process that owns TCC; otherwise it inspects the wrong process state.

Therefore Server adds an explicit `--ui` mode:

- Starts a hidden AppKit event loop via `mygo.App.Run()` (built on `purego`, fully compatible with `cmd/kong`'s `CGO_ENABLED=0` build).
- **Must call explicitly before `mygo.App.Run()`**:
  - `mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)` (otherwise MyGo `Backend.Init` defaults to `Regular` and calls `activateIgnoringOtherApps`, ignoring `Info.plist`'s `LSUIElement=true` and showing a second Kong icon in the Dock);
  - `mygo.App.SetMenu(nil)` (prevents loading a default top application menu);
  - `mygo.App.OnWindowAllClosed(func() {})` (otherwise closing any temporary floating window or Flyout when `len(Windows()) == 0` causes MyGo to call `App.Quit()` and kill the daemon).
- Server hides its sharing indicator when idle. Before starting remote sharing, Server's menu bar shows active viewers and provides a local Stop button. Native views must report both ready before delivering the first remote frame or executing the first control action; if the stop entry becomes unavailable, remote sharing terminates immediately. Quitting `Kong.app` does not affect this menu bar control.
- Remote desktop is served only in the logged-in user's graphical session by a verified official helper. Host-embedded and standalone releases follow the same signature and UI-readiness checks (see §18).
- Disabled by default in headless mode, tests, and Linux.

With this design:

- `remotehost.request` calls `permissionflow.Request` inside the server process.
- `remotehost.guide` calls `permissionflow.Guide(ctx, perm, GuideOptions{App: stableServerAppPath, Name: "Kong Server"})` inside the server process, pinning the drag target to the stable `Kong Server.app` path.
- `remotehost.open_settings` also executes safely inside the server process.
- No cross-process drag guide guessing panel is needed on the UI side.

### D3. Use Native Apple Frameworks Without Third-Party Capture or Accessibility SDKs

- Screen capture: `ScreenCaptureKit`.
- Single-frame snapshot: `SCScreenshotManager` (macOS 14+), falling back to a short-lived `SCStream` on macOS 13.
- Video encoding: `VideoToolbox` H.264.
- Accessibility: `AXUIElement`, `AXObserver`.
- Mouse & keyboard: `CGEvent`.
- Permission check, request, and guide: MyGo `permissionflow`, running inside the server process.
- Client display (shared by remote macOS viewing and iPad / iPhone): snapshots and low-FPS JPEG decode into pure-Go `*ui.Bitmap`; live H.264 prefers `VTDecompressionSession` decoding into `CVPixelBuffer` fed into MyGo's zero-copy GPU texture `*native.Texture` (or `ui.NativeView` hosting `AVSampleBufferDisplayLayer`).

| Option | Best For | Why Not in v1 |
| --- | --- | --- |
| `ScreenCaptureKit` + `VideoToolbox` | Native macOS capture, window enumeration, low-latency H.264 | Native, zero external accounts or cloud dependencies, clearest TCC and responsible-process attribution |
| WebRTC | Browser clients, complex poor-network adaptation, standard AEC | Existing P2P/QUIC, pairing, and Tailnet already handle connectivity and auth; adding WebRTC duplicates ICE, transport, and auth models |
| LiveKit / Cloud recording SDK | Multi-party meetings and cloud transcoding | Requires external services, accounts, and upload paths—violates the "keep local capabilities local" boundary |
| OBS / ffmpeg / external capture process | Recording and streaming tools | Introduces new process identities and TCC attribution—the exact fragmentation we are eliminating |
| RustDesk / VNC frameworks | Standalone third-party remote desktop products | Protocol, auth, and input security models overlap heavily with Kong's connection layer |

v1 uses Apple-native APIs to keep "permission attribution, capture, encoding, transport, and auditing" in a single controlled pipeline. If browser clients or stronger weak-network adaptation are needed later, WebRTC can be evaluated separately rather than introducing a second transport now.

### D4. Screen Video Uses a Dedicated Binary Stream Instead of Control Events

Regular control events are capped at `MaxMessageBytes = 1 MiB` and `MaxEventBacklog = 8 MiB` and cannot carry video frames.

Add:

```text
GET /api/host/stream?session_id=<id>&ticket=<ticket>
Sec-WebSocket-Protocol: kong.remotehost.v1
```

The control plane continues using JSON RPC; the media plane uses binary frames and chunking.

### D5. Remote Capabilities Are Authorized Per Client Device

By default, remote clients can only inspect permission status; they cannot view the screen or control the desktop.

Add two independent capabilities:

- `HostScreenView`: View the Mac screen.
- `HostDesktopControl`: Send mouse, keyboard, and AX actions.

Macs, iPads, and iPhones signed into the same iCloud account automatically sync encrypted credentials over iCloud and complete desktop pairing with both view and control enabled by default; cross-account or non-iCloud manually paired devices start with both permissions disabled and require local confirmation on the controlled Mac. Remote control requires both view and control permissions.

- Same-iCloud-account devices automatically share `dd_icloud_*` desktop credentials with view and control enabled by default (revocable or toggleable anytime in Devices settings on the Mac); non-iCloud devices pair individually to receive a `desktop_device_id` and device-local credential. Tailnet accounts, SSH, and general network admission govern transport reachability only; Server still validates desktop credentials across routes.
- Each viewer holds an independent session. Media connections verify the independent identity, single-use ticket, session ownership, and live permissions simultaneously. Revoking a device cuts its video and input immediately and invalidates unused tickets without affecting other devices.
- Local Unix peers supply UID and process identity. System authorization, guides, and device permission changes must go through trusted local UI interaction. Terminal, Codex, and CUA use granted capabilities only within verified session scopes. General OS capabilities already accessible to a same-user shell lie outside Kong's desktop toggles (see Section 10).

### D6. Helper Must Carry a Stable Developer ID Signature

The resident `Kong Server.app` must have:

- `Identifier=app.kong.server`
- Developer ID Application signature
- Stable `TeamIdentifier`
- Hardened Runtime
- Secure timestamp
- Never `Signature=adhoc`

Production desktop capabilities are offered only by helpers passing §18.6 verification. Staging copies pre-signed bundles verbatim. Bare CLIs or unsigned/unqualified Creation slots still serve Terminal and Agent features, with desktop capabilities marked unavailable. Real TCC acceptance runs inside isolated VMs using trusted signed bundles.

### D7. Remote Actions Are Off by Default and Always Stoppable

- Remote screen viewing and desktop control are disabled by default.
- A single macOS login desktop permits at most one active controller at a time across all displays and endpoints. v1 supports display control and single-window viewing.
- The local sharing indicator exposes an emergency Stop button. Screen lock, secure input, indicator loss, or Server exit immediately ends affected shares, flushes pending frames, and releases held keys/mouse buttons. A single viewer disconnecting ends only its own input; other authorized viewers continue watching.

---

## 5. Permission Ownership Matrix

| Permission or Capability | Owner | Notes |
| --- | --- | --- |
| Screen Recording `kTCCServiceScreenCapture` | `app.kong.server` | Mac displays, windows, snapshots, and live streams |
| Accessibility `kTCCServiceAccessibility` | `app.kong.server` | AX tree, AX actions, `CGEvent` input |
| Input Monitoring `kTCCServiceInputMonitoring` | Not requested | v1 only injects events, never monitors global keystrokes |
| Microphone | Current client device | `Kong.app` on Mac; iOS/iPad app on mobile |
| Camera | Current client device | QR pairing on iPad; no current macOS requirement |
| Notifications | Current client device | Requested independently per app |
| Photos | iPad | Attachment picker |
| Local Network | iPad | Discovering and connecting to Macs |
| Keychain | Each app independently | Not TCC, but still requires a stable code signature |

Key distinction:

- Screen Recording and Accessibility are host-level capabilities and must be consolidated in Server.
- Microphone and Camera are per-device capabilities; Mac and iPad holding their own is not duplication.
- Keychain is not TCC, yet ad-hoc signatures break Keychain item continuity, so stable signing is required for both.

---

## 6. Overall Architecture

```mermaid
flowchart TB
    subgraph CLIENTS["Client Layer (Holds Zero macOS Host TCC)"]
        APP["Mac Kong.app<br/>Local desktop client"]
        PAD["iPad / iPhone Kong<br/>Pure remote client"]
    end

    subgraph SERVER["Mac Server Layer: Kong Server.app (app.kong.server)"]
        RPC["kongd RPC + /api/host/stream<br/>Auth / Leases / Audit"]
        UI["serverui<br/>Hidden MyGo App loop + Menu bar"]
        PERM["permissionflow<br/>Check / Request / Guide"]
        MANAGER["remotehost manager<br/>Shared capture / Session management"]
        NATIVE["libRemotehost.dylib<br/>ScreenCaptureKit / VideoToolbox / AX / CGEvent"]
        AGENT["agentsvc -> codex app-server subprocess"]
        TERM["termsvc -> Terminal PTY subprocess"]
    end

    APP <-->|Local Unix Socket| RPC
    PAD <-->|LAN / Tailnet / P2P / Relay<br/>Per-device credential + 1-time ticket| RPC
    AGENT -->|kong remotehost CLI / internal call| RPC
    TERM -->|kong remotehost CLI| RPC
    RPC --> UI
    UI --> PERM
    RPC --> MANAGER
    MANAGER --> NATIVE
```

### 6.1 Control Plane

Continues using `kong.control.v1`:

- Status queries
- Permission requests and guides
- Display and window enumeration
- Session creation, stop, and ticket issuance
- AX actions
- Remote capability settings
- Audit log queries

### 6.2 Media Plane

Adds `kong.remotehost.v1`:

- Screen snapshots
- Live JPEG or H.264 frames
- Input events
- Flow control and keyframe requests

### 6.3 Process Tree

```text
launchd
└── Kong Server.app/Contents/MacOS/kong server run --ui
    │   [server main process; app.kong.server; TCC owner]
    ├── shell / PTY                         [terminal subprocess]
    ├── codex app-server                    [Codex subprocess]
    └── Tool processes spawned by Codex/PTY [grandchild processes]

Kong.app                                    [separate process; client only]
iPad / iPhone                               [separate device; remote client]
```

"Inside Server" has two distinct meanings in this spec:

- **Same process**: remotehost manager, permission requests, and ScreenCaptureKit/AX/CGEvent calls.
- **Under Server's process tree**: Terminal, Codex, and CUA subprocesses. They share Server's capabilities without holding product-level TCC directly.

When Kong's managed subprocess tools invoke remotehost, Server preserves trusted caller provenance. If a shared terminal's writer changes, its permissions are re-evaluated. Desktop operations from unknown sources are rejected while ordinary terminal functionality continues.

---

## 7. Code Structure

### 7.1 New `internal/remotehost`

The server-side native module targets macOS only. Its Swift package declares macOS 13 minimum deployment target, and Go server adapter files use `darwin && !ios` build tags. iOS clients import only portable RPC types and decoding modules. Build verification checks dependencies and bundle contents to confirm no host capture module is linked into iOS builds.

```text
internal/remotehost/
  remotehost.go
  remotehost_native.go              # generated by mygo native check; do not hand-edit
  swift/
    Package.swift
    Sources/Remotehost/
      Remotehost.swift
      Remotehost.mygo.swift         # generated; do not hand-edit
      Capture.swift
      Encoder.swift
      Accessibility.swift
      Input.swift
```

Responsibilities:

- Enumerate displays, windows, and apps.
- Drive ScreenCaptureKit.
- Encode JPEG or H.264.
- Read AX trees and perform AX actions.
- Dispatch `CGEvent`s.
- Does **not** handle TCC Check, Request, or Guide; permission flows live on Server's Go side via `permissionflow`.

### 7.2 New `internal/remotehostsvc`

Adapter layer bridging `internal/remotehost` and `internal/kongd`:

```text
internal/remotehostsvc/
  backend.go
```

Responsibilities:

- Adapts `remotehost.Service` into `kongd.RemoteHostBackend`.
- Converts native `iter.Seq2[Frame, error]` into Go frame channels consumed by Server.
- Maps native errors into Server error codes.
- Keeps `internal/kongd` free of direct imports of `internal/remotehost`.

### 7.3 Pure-Go Contracts in `internal/kongd`

```text
internal/kongd/
  remotehost.go
  remotehost_types.go
  remotehost_methods.go
  remotehost_manager.go
  remotehost_stream.go
  remotehost_permissions_darwin.go
  remotehost_permissions_other.go
  client_remotehost.go
  remotehost_test.go
```

`kongd` depends strictly on pure-Go interfaces. Extend `internal/kongd/tickets.go` to distinguish terminal resources from screen sessions. Terminal tickets keep existing redemption rules; screen tickets verify caller device identity, session ownership, and live permissions at media handshake (see §12.1).

Add to `internal/kongd.Config`:

```go
type Config struct {
    // ...
    RemoteHostFactory func() (RemoteHostBackend, error)
    ServerUI          bool
}
```

`servercli` injects `remotehostsvc.New`. `libKongCore.dylib` UI builds do not inject a remotehost factory.

### 7.4 New `internal/serverui`

Built only on macOS (`!ios`):

```text
internal/serverui/
  run_darwin.go
  run_other.go
  tray.go
```

Responsibilities:

- Run a hidden `mygo.App.Run()` loop when `--ui` is passed.
- Run `srv.Run(ctx)` on a background goroutine.
- Create the menu bar status item when remote sharing begins and report indicator readiness / loss to the session manager.
- Make `permissionflow.Guide` available inside the Server process.
- Shut down the App when Server exits, and cancel the Server context if the App exits.

### 7.5 `--ui` Flag on `cmd/kong` `server run`

```sh
kong server run --listen ... --state-dir ... --ui
```

- Helper bundles staged from host `Kong.app` pass `--ui` by default.
- Manual `kong server run` omits `--ui` by default so tests and headless environments do not spin up AppKit.
- Headless instances continue serving terminals and Agents; authorization guides direct the user to act on the Mac, and remote viewing/control require an active local sharing indicator and stop button.

### 7.6 `kong remotehost` Subcommand in `internal/servercli` (Shared by Terminal / Codex)

So Terminal and Codex sessions spawned by Server can reuse `Kong Server.app`'s granted permissions instead of calling `/usr/sbin/screencapture` or raw `osascript`, add a `remotehost` command group to the `kong` CLI (automatically using inherited `KONG_SERVER_SOCK` or `-S <host>`):

```sh
kong remotehost status [--json]
kong remotehost authorize <screen_recording|accessibility>   # prints guidance to authorize in local Mac settings
kong remotehost displays [--json]
kong remotehost windows [--display <id>] [--json]
kong remotehost screenshot [--display <id> | --window <id>] [-o <file.jpg>]
kong remotehost capture start --display <id> --mode live
kong remotehost control acquire --session <display-session>
kong remotehost ax apps --session <id> --lease <id> [--json]
kong remotehost ax tree --pid <pid> --session <id> --lease <id> [--window <id>] [--json]
kong remotehost ax perform --session <id> --lease <id> --element <id> --action <action>
kong remotehost input <click|move|scroll|key|text> --session <id> --lease <id> [flags]
kong remotehost control release --session <id> --lease <id>
```

**Zero-config `PATH` bootstrap & large screenshot channel**:

1. Terminals and Agents inherit connection addresses from Server's environment (`internal/termsvc/service.go`, `internal/agentsvc/env.go`). `kongd` reuses launcher generation logic to prepend `<StateDir>/bin` to managed process `PATH`. Targeting a remote host via `-S <remote>` validates device identity per §10.
2. `kong remotehost screenshot -o <file.jpg>` writes directly from `Client.DialHostStream` (binary snapshot stream) to disk rather than Base64-encoding multi-MB images through `/api/control` JSON RPC (1 MiB cap) or hitting `kong api call`'s fixed `8s` timeout.
3. `capture start --mode live` keeps the tool session's control and media connections open in the foreground and prints the session ID. Subsequent subcommands using the same tool delegation pass session, lease, and element IDs explicitly; Server binds control to the long-lived session holder. Short commands exiting do not release the lease; the holder exiting releases the lease and invalidates element IDs. One-shot snapshots do not create a control lease.
4. CLI `authorize` returns a local manual-action prompt. Only trusted local UI per Section 10 can initiate OS authorization or device authorization. Managed tools receive session-scoped delegation from Server; remotely initiated tools remain constrained by the originating device's permissions.
5. Shell-disabled ACP / MCP sessions can later expose the same tools via `ctrlmcp.Gateway`, likewise passing authenticated provenance.

---

## 8. Remotehost Go Contracts

The code below is a draft contract; signatures generated by `go tool mygo native check internal/remotehost` are authoritative.

### 8.1 Native Interface

```go
//go:build darwin && !ios

package remotehost

import (
    "context"
    "iter"
)

//mygo:native
type Service interface {
    Info(ctx context.Context) (Info, error)

    Displays(ctx context.Context) ([]Display, error)
    Windows(ctx context.Context) ([]Window, error)

    Capture(ctx context.Context, encoderID string, opts CaptureOptions) iter.Seq2[Frame, error]
    RequestKeyframe(ctx context.Context, encoderID string) error

    AXApps(ctx context.Context) ([]AXApp, error)
    AXTree(ctx context.Context, opts AXTreeOptions) (AXTreeResult, error)
    AXPerform(ctx context.Context, elementID, action string) error
    AXSetValue(ctx context.Context, elementID, value string) error
    AXRaiseWindow(ctx context.Context, pid int, windowID uint32) error

    SendInput(ctx context.Context, events []InputEvent) error
}
```

`encoderID` is an internal encoder-output ID assigned by Server. The manager maps viewer `stream.request_keyframe` calls to that output and rate-limits concurrent requests. Multiple encoder outputs may reference the same capture source. The native adapter manages refcounts separately for capture and encoder parameters per §13.5, releasing resources as soon as the last subscriber leaves. Device, session, and lease checks for AX and input run in the manager before calling these native methods, and the native layer re-verifies current desktop and protected-target state upon dispatch.

### 8.2 Core Types

```go
type Permission string

const (
    PermissionScreenRecording Permission = "screen_recording"
    PermissionAccessibility   Permission = "accessibility"
)

type PermissionState string

const (
    PermissionGranted      PermissionState = "granted"
    PermissionDenied       PermissionState = "denied"
    PermissionUnknown      PermissionState = "unknown"
    PermissionUnsupported  PermissionState = "unsupported"
)

type Info struct {
    Platform      string
    BundleID      string
    BundlePath    string
    Version       string
    TeamID        string
    CDHash        string
    ProcessID     int
    StartedAtUnix int64
}

type Display struct {
    ID     uint32
    Width  int
    Height int
    Scale  float64
    X      float64
    Y      float64
    IsMain bool
    Name   string
}

type Window struct {
    ID         uint32
    PID        int
    AppName    string
    BundleID   string
    Title      string
    Width      int
    Height     int
    X          float64
    Y          float64
    IsOnScreen bool
}
```

### 8.3 Capture Types

```go
type CaptureMode string

const (
    CaptureSnapshot CaptureMode = "snapshot"
    CaptureLive     CaptureMode = "live"
)

type Codec string

const (
    CodecJPEG Codec = "jpeg"
    CodecH264 Codec = "h264"
)

type CaptureTarget struct {
    Kind      string // "display" | "window"
    DisplayID uint32
    WindowID  uint32
    PID       int
}

type CaptureOptions struct {
    Target      CaptureTarget
    Mode        CaptureMode
    Codec       Codec
    MaxWidth    int
    MaxHeight   int
    FPS         int
    Quality     float64
    ShowCursor  bool
    ExcludeKong bool
}

type Frame struct {
    Data      []byte
    Codec     Codec
    Keyframe  bool
    Width     int
    Height    int
    PTSMicros int64
    AVCC      []byte // H.264 decoder config, included on keyframes
}
```

### 8.4 AX Types

```go
type AXApp struct {
    PID      int
    Name     string
    BundleID string
    Active   bool
}

type AXTreeOptions struct {
    PID      int
    WindowID uint32
    MaxDepth int
    MaxNodes int
    MaxText  int
    Values   bool
}

type AXTreeResult struct {
    Nodes     []AXNode
    Truncated bool
}

type AXNode struct {
    ID       string
    ParentID string
    Role     string
    Subrole  string
    Title    string
    Value    string
    Desc     string
    Enabled  bool
    Focused  bool
    X        float64
    Y        float64
    Width    float64
    Height   float64
}
```

Current MyGo `nativegen` rejects recursive value types. Swift returns flat nodes in pre-order with `ParentID`, preserving sibling order. Go validates unique IDs, parent-child links, and depth, then constructs a nested tree for RPC output and scopes external element IDs to the active session and lease. Both native traversal and serialized output enforce budgets per §9.6.

### 8.5 Input Types

```go
type InputEvent struct {
    Kind      string   // mouse_move, mouse_down, mouse_up, scroll, key_down, key_up, text
    DisplayID uint32
    X         float64  // normalized 0..1
    Y         float64  // normalized 0..1
    Button    string   // left, right, middle
    DeltaX    float64
    DeltaY    float64
    Key       string
    Modifiers []string // cmd, ctrl, alt, shift, fn
    Text      string
}
```

---

## 9. RPC Contract

All methods register via `Server.RegisterMethod` or `dispatchMethod`. New capabilities are advertised in welcome `features`:

```text
remotehost_v1
remotehost_permissions_v1
remotehost_stream_v1
remotehost_ax_v1
remotehost_input_v1
```

Clients render features advertised by the server and ignore unknown features. Newer clients receiving `method_not_found` from older servers fall back gracefully to "Not supported by this host version."

Network admission, desktop device identity, and local user confirmation are verified separately. Both control calls and media connections derive identity from the authenticated connection itself; client-supplied device names, IDs, or `local=true` flags never prove identity. Every desktop operation follows the Section 10 matrix.

### 9.1 Status

#### `remotehost.status`

Request:

```json
{}
```

Response:

```json
{
  "available": true,
  "platform": "darwin",
  "server_bundle_id": "app.kong.server",
  "server_path": ".../Kong Server.app",
  "server_pid": 1234,
  "server_ui": true,
  "indicator_ready": true,
  "team_id": "SD58V5WA54",
  "cdhash": "60aafb...",
  "signature_mode": "developer_id",
  "screen_recording": "granted",
  "accessibility": "granted",
  "screen_capture_ready": true,
  "accessibility_ready": true,
  "needs_restart": false,
  "guide_available": true,
  "secure_input": false,
  "screen_locked": false,
  "active_sessions": 0,
  "remote_screen_view": false,
  "remote_desktop_control": false
}
```

Constraints:

- Passive check only; never pops up OS prompts.
- `screen_recording` and `accessibility` come from `permissionflow.Check` inspecting the running Server process.
- The example above shows the diagnostic view returned to trusted local UI. `indicator_ready` means the logged-in desktop can create a working sharing indicator and local stop button (which must also be visibly displayed before the first remote frame or control action). `screen_capture_ready` indicates the running process can capture immediately; if a restart is required for grants to take effect, it is `false`.
- Admitted remote callers receive only a trimmed host capability status plus their own effective permissions (`remote_screen_view`, `remote_desktop_control` derived from their device-specific credential and current authorization); process paths, other devices, and session details are omitted. Only trusted local UI receives `guide_available=true` when Server's graphical session is active.

### 9.2 Permissions

#### `remotehost.request`

Request:

```json
{"permission": "screen_recording"}
```

Response:

```json
{"permission": "screen_recording", "state": "denied", "guide_available": true}
```

Constraints:

- Authorization requires explicit user confirmation in trusted local UI on the Mac. `Kong.app` Settings initiates over the verified local UI connection and is confirmed via `serverui`'s local view. Direct CLI, automation, SSH, or other RPC calls return `local_action_required` without displaying OS prompts or local confirmation sheets (see Section 10).
- Cold launch, background tasks, and opening Settings perform passive checks only.
- At most one active flow (from local confirmation through request, re-check, and guide completion) may run per permission. Another entry point or repeated click reads current state without triggering a second confirmation, system dialog, or drag card. Canceling confirmation, dismissing the OS prompt, or closing the drag card ends the flow without auto-reopening.
- Settings exposes a single "Authorize" entry: on the first attempt for the current signing identity, it runs `permissionflow.Request` in the background, awaits user response, and re-checks the current process's permission; if still denied, the same flow chains directly into `remotehost.guide`'s drag card rather than sending the user to a second button. `prompted_identities` records only that the signing identity has attempted a request so future clicks can skip straight to guide if appropriate; it neither proves an OS dialog appeared nor grants permission. Signed builds match by bundle ID and designated requirement so normal upgrades under the same identity do not reset prompt history per cdhash.
- After local confirmation, `remotehost.request` returns the current passive state immediately while the OS dialog and drag card continue asynchronously in the background without timing out the RPC or blocking Settings UI. The dialog result only updates prompt history; whether to advance to the guide depends on the subsequent passive re-check.

#### `remotehost.guide`

Request:

```json
{"permission": "accessibility"}
```

Response:

```json
{"permission": "accessibility", "state": "granted"}
```

Constraints:

- Enforces the same trusted local UI and user-action checks as `remotehost.request`.
- Requires Server `--ui` because `permissionflow.Guide` requires `App.Run`.
- Executes inside the Server process with the drag target pinned to the current `Kong Server.app`.
- Returns current permission state if the user closes System Settings or cancels.

#### `remotehost.open_settings`

Request:

```json
{"permission": "screen_recording"}
```

Constraints:

- Enforces the same trusted local UI and user-action checks as `remotehost.request`.
- Requires Server `--ui`.
- Triggered when the Mac user selects "Open Settings." CLI prints instructions to open Settings on the Mac. If permission is not yet granted, follows the same drag-card path as `remotehost.guide`; if already granted, opens the corresponding System Settings pane directly.

### 9.3 Displays & Windows

Both enumerations validate view permission and current OS grant on the server first. Remote requests must carry an authorized device identity per Section 10. When ungranted, enumeration APIs that could trigger OS prompts are never called and window titles/thumbnails are never leaked.

#### `remotehost.displays`

Response:

```json
{
  "displays": [
    {
      "id": 1,
      "name": "Built-in Retina Display",
      "width": 1728,
      "height": 1117,
      "scale": 2,
      "x": 0,
      "y": 0,
      "is_main": true
    }
  ]
}
```

#### `remotehost.windows`

Request:

```json
{"display_id": 1, "on_screen_only": true}
```

Constraints:

- Returns only windows visible to `SCShareableContent`.
- Excludes `app.kong.server` and `app.kong` windows by default to avoid infinite mirror loops.

### 9.4 Capture Sessions

#### `remotehost.capture.start`

Request:

```json
{
  "mode": "snapshot",
  "codec": "jpeg",
  "target": {"kind": "display", "display_id": 1},
  "max_width": 2048,
  "max_height": 2048,
  "quality": 0.8,
  "fps": 1,
  "show_cursor": true,
  "exclude_kong": true
}
```

Live stream:

```json
{
  "mode": "live",
  "codec": "h264",
  "target": {"kind": "display", "display_id": 1},
  "max_width": 1280,
  "max_height": 720,
  "fps": 15,
  "quality": 0.7,
  "show_cursor": true
}
```

Response:

```json
{
  "session_id": "rhs_...",
  "ticket": "one-time-15s-token",
  "ttl_sec": 15,
  "stream_url": "/api/host/stream?session_id=rhs_...",
  "codec": "h264",
  "width": 1280,
  "height": 720,
  "fps": 15,
  "reused": false
}
```

Constraints:

- Trusted local UI and session-bound local Terminal / Agent callers are governed by local usage policy and audited. Remote callers must present a valid per-device credential with `HostScreenView`. When OS permissions are missing, only Mac users are offered local authorization entry points.
- Each viewer gets its own `session_id` and media connection; a shared underlying capture source may serve multiple viewers. `reused` indicates whether a matching resource existed at request time for diagnostics only; after handshake, §13.5 matching runs again and never bypasses filtering or authorization. The response reports negotiated format, dimensions, and FPS; capture does not start until the first stream connects.
- Before remote start, validate signature, graphical login session, and local stop-button availability; after media handshake and before capturing the first frame, visibly display the sharing indicator. If creation fails or the indicator fails mid-stream, terminate affected remote sessions, flush queues, and release leases.
- `snapshot` mode sends one frame and closes the session automatically.

#### `remotehost.capture.stop`

```json
{"session_id": "rhs_..."}
```

#### `remotehost.capture.list`

Remote principals may list or stop only their own sessions. Trusted local UI may inspect and stop all sessions. Stopping one viewer does not disrupt other authorized subscribers.

Response:

```json
{
  "sessions": [
    {
      "id": "rhs_...",
      "mode": "live",
      "target": {"kind": "display", "display_id": 1},
      "owner": "Kong.app",
      "viewers": 1,
      "codec": "h264",
      "width": 1280,
      "height": 720,
      "fps": 15,
      "started_at": "...",
      "last_activity": "..."
    }
  ]
}
```

#### `remotehost.ticket`

Request:

```json
{"session_id": "rhs_..."}
```

Response:

```json
{"ticket": "one-time-15s-token", "ttl_sec": 15}
```

Purpose:

- Only the session owner may request a fresh ticket during the reconnect grace period. Re-issuing re-verifies the principal and current view permissions and invalidates unused prior tickets for that session.
- Tickets are single-use with a 15-second max TTL and never extend session lifetime. Redemption still authenticates the active connection independently. Initial connect and reconnect expiry rules are defined in §15.1.

### 9.5 Remote Control Leases

#### `remotehost.control.acquire`

Request:

```json
{"session_id": "rhs_...", "mode": "desktop"}
```

Response:

```json
{"lease_id": "lease_...", "expires_in_sec": 30}
```

#### `remotehost.control.release`

```json
{"session_id": "rhs_...", "lease_id": "lease_..."}
```

Constraints:

- Accepts only a connected display session owned by the calling principal. Remote devices require `HostScreenView`, `HostDesktopControl`, host Accessibility permission, and an active local indicator. v1 window sessions are view-only; requesting control returns `target_read_only`.
- At most one input lease exists per macOS login desktop across all displays, windows, keyboard/mouse, and AX. Control is scoped per graphical login session and bound to principal, `session_id`, and `lease_id`. Subscribing to another display cannot mint a second lease.
- Auto-releases after 30 seconds with no valid input or AX operation; local users can preempt or stop immediately via trusted UI. On release, disconnect of the holder's control or media connection, permission revocation, screen lock, secure input, indicator loss, or graceful shutdown, immediately drop queued actions, release keys/buttons held by that lease, and invalidate its AX element IDs.

### 9.6 Accessibility

Every method below (including read-only queries) passes `session_id` and `lease_id` explicitly. Server checks principal, bound display session, active lease, and current permissions on every call before reading AX or executing actions. All remote actions obey the local protection rules in §14.5.

#### `remotehost.ax.apps`

Request:

```json
{"session_id": "rhs_...", "lease_id": "lease_..."}
```

Response:

```json
{
  "apps": [
    {"pid": 123, "name": "Safari", "bundle_id": "com.apple.Safari", "active": true}
  ]
}
```

#### `remotehost.ax.tree`

Request:

```json
{
  "session_id": "rhs_...",
  "lease_id": "lease_...",
  "pid": 123,
  "window_id": 456,
  "max_depth": 12,
  "max_nodes": 2000,
  "max_text": 4096,
  "values": true
}
```

Response includes `root` and `truncated`. `root` is a tree with `id`, `role`, `title`, `value`, `bounds`, and `children`. When depth, node, text, or byte budgets are reached, complete nodes are preserved and `truncated=true` is returned.

Constraints:

- Remote calls require `HostDesktopControl` and an active control lease.
- Element IDs are valid only within the active session and control lease.
- All AX requests, including `ax.apps` and `ax.tree`, carry `session_id` and `lease_id`. Server verifies the current holder and target desktop and enumerates only permitted apps, windows, and nodes. System authorization prompts and local permission-management windows are excluded from actionable elements.
- Secure text fields always return `••••`, never plaintext.
- Swift traversal enforces §14.1 caps and cumulative text byte budgets. Go measures the full UTF-8 JSON serialized size, reserves headroom for the RPC envelope, and keeps the entire response `<= MaxMessageBytes`. Traversal stops before writing any node that would exceed the cap, returning a valid partial tree; oversized root nodes trim text first. Verify truncation behavior with CJK and quoted strings.

#### `remotehost.ax.perform`

```json
{"session_id": "rhs_...", "lease_id": "lease_...", "element_id": "ax_...", "action": "press"}
```

Action allowlist:

```text
press
show_menu
raise
confirm
cancel
increment
decrement
pick
```

#### `remotehost.ax.set_value`

```json
{"session_id": "rhs_...", "lease_id": "lease_...", "element_id": "ax_...", "value": "hello"}
```

Permitted only on writable roles such as text fields, checkboxes, and sliders. Secure text fields, OS authorization dialogs, System Settings, and SecurityAgent are unconditionally rejected.

#### `remotehost.ax.raise`

```json
{"session_id": "rhs_...", "lease_id": "lease_...", "pid": 123, "window_id": 456}
```

### 9.7 Input

#### `remotehost.input.send`

Request:

```json
{
  "session_id": "rhs_...",
  "lease_id": "lease_...",
  "events": [
    {"kind": "mouse_move", "display_id": 1, "x": 0.42, "y": 0.51},
    {"kind": "mouse_down", "button": "left"},
    {"kind": "mouse_up", "button": "left"}
  ]
}
```

Constraints:

- Max 120 events/sec and 64 KiB per request.
- v1 input accepts only active display sessions. Clients strip viewport scaling/letterboxing and submit normalized 0..1 coordinates relative to the display image. Server maps within the display's current global logical point bounds (preserving negative-origin display offsets), converting pixel-to-point only once. Reject the whole batch if the display mismatches, disappears, or coordinates are out of range.
- Input over RPC and media streams shares the exact same lease, permission, protected-target, and rate-limit checks, re-checking immediately before posting OS events. Remote clients cannot interact with local permission confirmations or stop panels.

### 9.8 Settings & Audit

#### `remotehost.settings.get`

Returns:

```json
{
  "allow_local_screen_view": true,
  "max_session_minutes": 60,
  "audit_retention_days": 14
}
```

#### `remotehost.settings.set`

Modifiable only by trusted local UI after explicit user action. Per-device view and control permissions are managed by the method below.

#### `remotehost.device.set_permissions`

```json
{"desktop_device_id": "dd_...", "host_screen_view": true, "host_desktop_control": false}
```

Trusted local UI only. A Server-owned local confirmation sheet displays the device, capabilities being granted, and direction of change before committing on user confirmation. Enabling control requires view to be enabled; disabling view automatically revokes control. Disabling control alone immediately releases that device's lease and queued actions while keeping permitted viewing active. Revoking view or unpairing closes all streams for that device, flushes queues, and invalidates leases and unredeemed tickets before returning success, without affecting other devices.

#### `remotehost.stop_all`

- Local stop button and trusted local UI: immediately stops all captures, control leases, AX sessions, and unused tickets.
- Other authenticated callers: stops only their own or delegated session subscriptions and releases matching leases.

#### `remotehost.audit.list`

Trusted local UI only. Returns audit summaries; never replays pixels or typed text.

---

## 10. Permission Matrix

| Verified Source | Status | OS Auth, Guide, Device Mgmt | View & Display/Window List | AX, Mouse/Keyboard | Stop |
| --- | --- | --- | --- | --- | --- |
| Trusted local UI | Local diagnostics | Explicit local user action | Local view policy | Display session, Accessibility grant, lease | All |
| Dedicated local Terminal / Codex / CUA tool session | Self | Denied | Local view policy & session scope | Local session scope, Accessibility grant, lease | Self |
| Desktop-paired device (any admitted route, incl. SSH forward) | Self | Denied | Device has view permission | Device has view & control permissions, Accessibility grant, lease | Self |
| Tool session delegated by remote device | Self | Denied | Intersection of device permissions & session scope | Same as left, plus display session, Accessibility grant, lease | This delegated session |
| Tailnet account, legacy pairing, unattributed same-UID call | Admitted callers see summary | Denied | Denied | Denied | None |
| `moejs` internal scripts (`Kind=="peer" && Transport=="internal"`) | Summary | Denied | Denied | Denied | None |
| Anonymous, login server | Denied | Denied | Denied | Denied | None |

**Local operations.** `sameUserManagement` checks only Unix peer UID and cannot distinguish `Kong.app`, remote PTYs, or SSH forwarding. Management entry points accept only Server's own local UI actions or a direct same-user `Kong.app` connection whose process identity matches the official bundle's designated requirement, confirmed via Server's own local confirmation view. Remote input is blocked on both OS and product confirmation buttons; `client.perform`, plugins, and scripts may never proxy these local actions. RPC arguments, self-reported PIDs, environment variables, and UI screenshots never constitute confirmation. Menu bar emergency Stop acts immediately.

**Tool provenance.** `termsvc`, `agentsvc`, and CUA adapters record session provenance from the authenticated originating connection and issue managed CLI calls a delegated credential scoped strictly to that tool session, capability set, and lifetime; socket path is only an address. Server resolves delegation on every call and re-checks live device and session permissions. Remotely writable or reattached terminals cannot retain their creator's local identity; changing writers invalidates prior delegations. Calls with multiple writers or unverifiable provenance are rejected. OS capabilities already available to any same-UID shell lie within the macOS user trust boundary; these rules govern Kong's product interfaces.

**Device identity.** Devices under the same iCloud account receive (or upgrade legacy `iCloud Mesh` records in place to) `purpose="desktop"` `dd_icloud_*` credentials via `ensureICloudMeshToken`, synced over end-to-end encrypted iCloud Keychain to Macs, iPads, and iPhones on the same account with view and control enabled by default—no QR scan or PIN needed. Cross-account or non-iCloud devices use the locally initiated manual pairing flow where Server issues a dedicated pairing credential and `desktop_device_id` with both permissions initially off, stored in the client's private non-synced credential store. Legacy manual pairings lacking desktop binding fields grant general connectivity only.

When iCloud is active, local Settings notes that same-account devices are already paired by default and keeps "Pair Another Device" for non-same-account devices, issuing a one-time "desktop device" invitation tagged with purpose in the pairing challenge record. Native clients redeem it via `POST /api/pair/exchange`. Desktop exchange responses include `desktop_device_id` and the dedicated credential; callers cannot upgrade a normal invite via request parameters. Legacy clients cannot redeem desktop-exclusive invites so older builds never store desktop credentials in generic `HostRecord.Token`. Display name and short device ID are shown to the local user during authorization.

Native clients open a dedicated control connection for remotehost, identifying the device in the handshake via `Authorization: Bearer <device-specific pairing credential>`. This credential reuses normal pairing admission checks. Remote device credentials travel only over verified-peer TLS, QUIC, or SSH encrypted channels—never plaintext TCP endpoints. Over LAN, Tailnet, QUIC, Relay, or desktop SSH, existing route admission runs first, followed by independent verification of the dedicated credential, retaining both transport identity and desktop device identity. Even if `remoteServeHandler` identifies `tailscale_owner`, remotehost still checks the desktop credential. Network switches re-verify the same device and never silently fall back to account-level authorization. Mobile uses only its supported routes.

Remote calls to `remotehost.request`, `remotehost.guide`, and `remotehost.open_settings` always return:

```json
{
  "code": "local_action_required",
  "message": "Authorize this permission on the Mac running Kong Server."
}
```

---

## 11. Error Codes

Add:

```text
permission_required
permission_denied
permission_needs_restart
local_action_required
screen_locked
secure_input_active
session_limit
remote_disabled
desktop_identity_required
indicator_unavailable
invalid_ticket
session_expired
target_read_only
control_lease_required
control_lease_conflict
target_not_found
unsupported
```

Mapping:

| Error Code | HTTP or RPC Status | Meaning |
| --- | --- | --- |
| `permission_required` | 403 | Mac has not granted OS permission yet; remote shows local-Mac guidance only |
| `permission_denied` | 403 | Denied; requires guide or System Settings |
| `permission_needs_restart` | 409 | Screen Recording enabled, but running Server needs a restart |
| `local_action_required` | 403 | Remote callers cannot trigger TCC; must act on the Mac |
| `screen_locked` | 409 | Mac screen is locked |
| `secure_input_active` | 409 | Secure input is active; capture and input are blocked |
| `session_limit` | 429 | Concurrent session limit exceeded |
| `remote_disabled` | 403 | Client lacks the requested remote capability |
| `desktop_identity_required` | 403 | Missing dedicated desktop device credential or managed tool provenance |
| `indicator_unavailable` | 409 | Graphical session, sharing indicator, or local stop entry unavailable; remote desktop paused |
| `invalid_ticket` | 403 | Media ticket invalid, redeemed, revoked, or principal mismatch |
| `session_expired` | 410 | Initial connect window, reconnect grace, or max session duration expired; must restart |
| `target_read_only` | 409 | v1 window sessions are view-only |
| `control_lease_required` | 403 | No active control lease |
| `control_lease_conflict` | 409 | Another client holds the control lease |
| `target_not_found` | 404 | Display or window no longer exists |
| `unsupported` | 501 | Non-macOS host or remotehost unavailable |

---

## 12. Binary Stream Protocol

### 12.1 Endpoint

```text
GET /api/host/stream?session_id=<session_id>&ticket=<ticket>
Sec-WebSocket-Protocol: kong.remotehost.v1
```

Rules:

- Handshake must supply both the one-time ticket and independent connection proof of identity. Native clients send the same device-specific `Authorization: Bearer` credential as the control connection; local UI verifies trusted peer, and managed tools verify session delegation. Ticket-only requests or callers missing valid identity proof are rejected; long-lived device credentials are never placed in URLs.
- Generalize `internal/kongd/tickets.go` storage using `"hoststream:" + sessionID` as the resource key. Existing `consume(token, resource)` only returns the issuing identity; add live-principal validation and atomic redemption for remotehost: verify ticket is unexpired and unused, matches resource, session owner, principal, and current device authorization version, then consume and register the active stream atomically with revocation so unverified callers receive zero pixels. Ticket TTL is capped at 15s and invalidates immediately upon device permission revocation or session close. Terminal streams keep their existing auth compatibility rules.
- Register the route on both the local mux and `remoteServeHandler`'s route table. Preserve normal remote admission without copying `/api/data?ticket=`'s header-less shortcut. Clients dial via `c.dialTransport(ctx)` and `dialWebSocketWithOptions`, re-authenticating on the separate media connection; identical permission checks apply across Unix, LAN TLS, Tailnet, QUIC, Relay, and desktop SSH.
- Both sides explicitly set `DisableCompression: true` and keep existing WebSocket message caps (JPEG/H.264 are already compressed).
- Connected media streams idle for `20s` may send a WebSocket Ping to keep idle-timeout proxies alive. Cancel keepalives when no active connection remains, and never re-encode idle frames on static screens.

### 12.2 Frame Envelope

Binary frame layout:

```text
byte 0      version = 1
byte 1      type: 1=video, 2=audio (reserved), 3=control (reserved)
byte 2      codec: 1=JPEG, 2=H264_AVCC
byte 3      flags: bit0=keyframe, bit1=config
byte 4..5   header_len uint16 big endian
byte 6..    header JSON UTF-8
rest        payload
```

Example header:

```json
{
  "session_id": "rhs_...",
  "frame_id": 42,
  "chunk_index": 0,
  "chunk_count": 1,
  "pts_us": 123456,
  "width": 1280,
  "height": 720,
  "scale": 2
}
```

Limits:

- Max 64 KiB payload per chunk. Flow control relies on bounded per-viewer queues and underlying transport backpressure.
- Max 8 KiB header.
- Complete WebSocket message never exceeds `MaxMessageBytes = 1 MiB`.
- Keyframes may span multiple chunks.
- One media connection serves one viewer session. Server stamps shared encoder output with that viewer's `session_id` and monotonically increasing `frame_id`. Clients reassemble full frames per session, validating chunk index/count up to a 4 MiB per-frame reassembly limit, freeing buffers immediately on overflow or disconnect.
- Every JPEG frame decodes independently. H.264 begins every initial connect, reconnect, and config change with fresh `stream.config` and an independently decodable IDR frame.

### 12.3 `stream.config`

Before the first video frame, Server sends a text JSON message:

```json
{
  "type": "stream.config",
  "session_id": "rhs_...",
  "codec": "h264",
  "width": 1280,
  "height": 720,
  "fps": 15,
  "avcc": "base64-encoded-avcC",
  "preset": "standard"
}
```

JPEG mode omits `avcc`.

When a new H.264 viewer joins, Server sends the active encoder config followed by an IDR frame. If the screen is static while other viewers are already subscribed, the encoder may force-encode an IDR from the latest captured frame under the same filter criteria. If a client loses a reference frame or fails decoding, it drops queued reference frames and sends `{"type":"stream.request_keyframe","session_id":"rhs_..."}` over its authenticated media connection. Server accepts requests only for that connection's session, coalesces in-flight keyframe requests per encoder, and sends `stream.config` plus the next IDR before resuming predicted frames. On resolution or `avcC` changes, Server sends updated config first and the client rebuilds its decoder session.

### 12.4 Input Events

Client-to-server text JSON:

```json
{
  "type": "input",
  "session_id": "rhs_...",
  "lease_id": "lease_...",
  "seq": 123,
  "events": [
    {"kind": "mouse_move", "x": 0.42, "y": 0.51},
    {"kind": "scroll", "delta_x": 0, "delta_y": -12}
  ]
}
```

Input from control RPCs and media connections routes through the same handler. Both carry `session_id` and `lease_id`; Server verifies connection identity, session ownership, live device control permission, active desktop lease, and security state, and media input also enforces session match against the WebSocket connection. View-only window sessions reject input.

Server emits individual text WebSocket messages (one JSON object per message):

```jsonl
{"type": "stream.ready", "session_id": "rhs_..."}
{"type": "stream.notice", "code": "secure_input_active"}
{"type": "stream.stats", "fps": 14.8, "dropped": 0, "bytes": 123456}
{"type": "stream.end", "session_id": "rhs_..."}
{"type": "stream.error", "code": "screen_locked", "message": "..."}
```

### 12.5 Slow Clients

Each viewer has an independent bounded queue:

- Capped at 4 frames and 4 MiB total, whichever hits first. Queuing operates on whole frames; chunking happens only when writing to that viewer.
- When full in JPEG mode, drop older frames. In H.264 mode when full or missing reference frames, drop unsent predicted frames for that viewer and request an IDR per §12.3 so that viewer recovers cleanly from fresh config + IDR.
- If a viewer remains waiting for a decodable keyframe for 2 consecutive seconds, close that viewer's connection. Other viewers on the same target continue uninterrupted during joins or reconnects.
- Capture and encoding never block on any individual viewer.

---

## 13. ScreenCaptureKit Implementation

### 13.1 Snapshots

`remotehost.capture.start` with `mode=snapshot` returns a pending session first. Actual capture and delivery happen only after the remote connection completes §12.1 re-authentication and local sharing indicator + stop button are ready.

1. `SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)`.
2. Locate target display or window.
3. On macOS 14+, call `SCScreenshotManager.captureImage(contentFilter:configuration:)`.
4. On macOS 13, take the next complete frame from an identically configured active capture source or start a one-shot `SCStream` and release the subscription once captured.
5. Output JPEG (default quality `0.8`, max long edge `2048`).
6. Frames stay strictly in memory and WebSocket payloads. Snapshot sessions close after sending one frame, while live viewers' capture sources and encoders continue unaffected.

### 13.2 Live Streaming

```swift
let filter = SCContentFilter(display: display, excludingWindows: windows)
let config = SCStreamConfiguration()
config.width = width
config.height = height
config.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(fps))
config.queueDepth = 3
config.showsCursor = showCursor
config.capturesAudio = false
config.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarFullRange

let stream = SCStream(filter: filter, configuration: config, delegate: self)
try stream.addStreamOutput(self, type: .screen, sampleHandlerQueue: queue)
try await stream.startCapture()
```

When `SCStreamOutput` receives a `CMSampleBuffer`:

- Read image from `CVPixelBuffer`.
- Compress directly in JPEG mode.
- Feed into `VTCompressionSession` in H.264 mode.
- Keep capture and encode queues separate so encoding never stalls capture.

### 13.3 H.264 Parameters

Recommended settings:

- H.264 Baseline or Main profile for compatibility with older iPads.
- No B-frames.
- `kVTCompressionPropertyKey_RealTime = true`.
- `AllowFrameReordering = false`.
- 2-second keyframe interval.
- Zero frame reordering for low latency.
- Emit length-prefixed AVCC samples and place SPS/PPS in `stream.config.avcc` (`AVCDecoderConfigurationRecord`). Encoder honors §12.3 forced IDR requests. Clear cached frames and parameter sets whenever capture/encode resources are released.

### 13.4 Quality Presets

| Preset | Resolution | FPS | Bitrate / Format | Purpose |
| --- | --- | --- | --- | --- |
| `thumbnail` | 480px max edge | 2 fps | JPEG | Quick agent screen glance |
| `snapshot` | 2048px max edge | 1 frame | JPEG | Screenshots and diagnostics |
| `standard` | 1280x720 | 15 fps | 2.5 Mbps | iPad / Tailnet |
| `high` | up to 1920x1200 | 30 fps | 6 Mbps | LAN |

Server clamps presets by caller and network; clients cannot demand unbounded bitrates.

### 13.5 Shared Capture

Each viewer receives an independent `session_id`, owner, ticket, queue, and stop handle. Server decides separately whether capture sources and encoder outputs can be shared:

| Resource | Match Key | Release Timing |
| --- | --- | --- |
| Capture source `captureKey` | Same login desktop, target kind & ID, crop region, window filter rules and resolved exclusions, cursor policy, plus identical actual raw output size, pixel format, and sample FPS | Immediately stop `SCStream` and purge raw frames when the last subscriber using this source leaves |
| Encoder output `encodeKey` | Same capture source, codec, actual width/height, FPS, bitrate or JPEG quality, and preset | Immediately release encoder and caches when the last subscriber using this output leaves |
| Viewer session | Belongs to one caller and one `capture.start`; independently checks live permissions and session params | Snapshot closes upon delivering its single frame; live viewer unsubscribe on disconnect releases control lease and clears queue |

Normalize requests to effective configuration first before looking up reusable resources; create a separate resource or reject if an exact match is unavailable. When app/window exclusion rules change, pause the affected source, drop stale queued frames, apply the updated filter, and resume. If Terminal requests "JPEG excluding Kong" while iPad requests "H.264 including Kong," each pipeline produces frames matching its own filter. Under identical configs, closing A's session never interrupts B.

Initial connection waits at most 15 seconds holding metadata only; once the last viewer disconnects, capture, encoding, and caches stop immediately. Normal live disconnects retain viewer session metadata for 5 seconds so the same device can re-authenticate and redeem a fresh ticket. The grace window never extends session lifetime or retains pixels or control leases; after expiry, callers must invoke `capture.start` again. Revocation, screen lock, secure input, or local stop immediately terminates matching sessions and invalidates tickets.

---

## 14. Accessibility & Input

### 14.1 AX Tree

Uses:

```swift
AXUIElementCreateApplication(pid)
AXUIElementCopyAttributeValue(element, kAXWindowsAttribute, &value)
AXUIElementCopyAttributeValue(element, kAXChildrenAttribute, &value)
```

Attributes read:

```text
kAXRoleAttribute
kAXSubroleAttribute
kAXTitleAttribute
kAXValueAttribute
kAXDescriptionAttribute
kAXPositionAttribute
kAXSizeAttribute
kAXFocusedAttribute
kAXEnabledAttribute
```

Limits:

- Max depth: 12.
- Max nodes: 2000.
- Max text per node: 4096 chars.
- Secure fields, password inputs, and OS authorization dialogs return `••••`.
- Element IDs never expose raw pointers.
- Element IDs are scoped to the active session and control lease.

### 14.2 Actions

Allowlist only:

```text
press
show_menu
raise
confirm
cancel
increment
decrement
pick
```

Server accepts allowlisted actions only. Before executing, re-resolve the element's window and owning process, re-check security state, and verify the element still belongs to the active session and lease. If the target disappears, focus moves to a protected surface, or ownership cannot be verified, reject the action—never fall back to coordinate clicks.

### 14.3 Mouse & Keyboard

Uses `CGEvent`:

- `CGEventSource(stateID: .hidSystemState)`
- `CGEventPost(.cghidEventTap, event)`
- v1 permits control only on display sessions. Clients strip viewport scaling and letterboxing; Server maps normalized coordinates using the bound display's current global logical bounds (including origin offsets). Decoded pixel dimensions are never used directly as system event coordinates. If the display vanishes or config changes, stop input until the target is re-selected. Window sessions allow viewing and local viewport gestures only.
- Before posting each action, verify the hit-tested window and owning process, and for keyboard events also verify current focus (a click may change focus, so subsequent keystrokes re-check). Protect OS authorization prompts, local permission UI, and the local stop entry; reject events targeting outside the permitted display, covered by protected windows, or unverifiable.
- Keyboard uses a fixed key map.
- Unicode text input uses `CGEventKeyboardSetUnicodeString`.
- Chords pass modifier flags.

### 14.4 Controller Lease

One logged-in graphical desktop shares one keyboard, pointer, and focus. Multiple viewers may watch simultaneously, while at most one controller is permitted across all displays and remotehost-enabled server endpoints.

1. Caller requests `remotehost.control.acquire {session_id}` on its active display session. Server verifies device identity, live view & control permissions, TCC, graphical session, and local stop indicator; window sessions remain read-only.
2. `lease_id` is returned only after acquiring the system-wide mutex for that graphical login session. All endpoints share the same mutex key (e.g. a local file lock keyed by user and graphical login session ID so the kernel releases it on process exit); an in-process map alone cannot guarantee exclusivity. A second controller receives `control_lease_conflict`.
3. Both input paths and all AX requests carry `session_id` and `lease_id`. Every call re-checks permissions, session owner, login desktop, and active lease; read-only remote sessions are rejected. Trusted local UI can preempt or terminate active leases.
4. No remote action executes until the local indicator and stop entry are active. Leases terminate immediately upon 30s inactivity, viewer disconnect, permission revocation, explicit release, or local stop.
5. Stop accepting input, drop pending actions, release any keys/mouse buttons held by that lease on the server side, and then release the system mutex so the next controller's input is never accidentally released. Reconnecting owners must explicitly re-acquire control.

### 14.5 Security Boundaries

Permanently forbidden:

- Toggling permission switches inside System Settings.
- Controlling SecurityAgent, TCC prompts, or password inputs.
- Reading values from secure text fields.
- Capturing or injecting input while the screen is locked, secure input is active, or desktop security state cannot be verified.
- Allowing remote clients to trigger TCC prompts.
- Allowing remote clients to modify remotehost settings.

Screen-lock notifications trigger immediate stop. Check screen-lock and secure-input state before initial capture, before delivering the first frame, and before every input event, and monitor state changes continuously during active sessions so locks predating subscription are never missed. When locked or in secure input, halt capture and input for that desktop, close streams, flush pending pixels, invalidate tickets, and release leases. Notify clients of the reason when the connection is open so clients clear the frame immediately. Users must start a new session explicitly after unlock.

Remote sharing requires Server's visible local indicator and stop entry to remain healthy from before first capture/action onward. If either fails, terminate affected remote sessions immediately with the same cleanup while Terminals and Agents continue running. Screen lock, secure input, and indicator loss never qualify for the 5-second reconnect grace period.

---

## 15. Sessions, Config & Auditing

### 15.1 Session

```go
type remoteHostSession struct {
    ID           string
    Owner        RemoteHostSubject // Verified local UI, dedicated desktop device, or delegated tool session
    Target       CaptureTarget
    Mode         CaptureMode
    Codec        Codec
    Width        int
    Height       int
    FPS          int
    CreatedAt    time.Time
    LastActivity time.Time
    State        string // pending, connected, reconnecting, closed
    ExpiresAt    time.Time
    LeaseID      string
}
```

Limits:

- Max 4 sessions per principal; managed tools count toward their originating principal's quota.
- Max 16 sessions per server.
- Default live session max duration: 60 minutes.
- `pending` waits at most 15 seconds from `capture.start` for the first media connection without holding capture resources. Timeout closes the session and invalidates tickets.
- `connected` allows exactly one authenticated viewer connection. Separate viewers create separate sessions that may share underlying capture/encode per §13.5; stopping one decrements only its subscription.
- Normal live disconnects transition to `reconnecting`, immediately releasing any control lease, flushing that viewer's queue, and unsubscribing; when the last subscriber leaves, capture and encoding stop immediately. Metadata stays for 5 seconds so the same principal can request a new ticket and reconnect; after expiry, return `session_expired` and require a fresh `capture.start`. Fast reconnects must re-acquire any control lease explicitly.
- Snapshots end immediately after sending one frame. Explicit stop, view revocation, screen lock, secure input, indicator loss, or server shutdown transition straight to `closed` with zero reconnect grace.

### 15.2 Configuration

Storage:

```text
<StateDir>/remotehost.json
```

Permissions `0600`.

```json
{
  "allow_local_screen_view": true,
  "max_session_minutes": 60,
  "audit_retention_days": 14,
  "prompted_identities": {}
}
```

Local general settings and guide history store per `StateDir`. Per-device permissions store separately per endpoint in `<ServerDir>/paired-clients.json`. Extend `pairedCredential` with credential purpose (general vs desktop-exclusive), immutable `desktop_device_id`, the two capability flags, and an authorization version. Bindings are created when issuing desktop-exclusive credentials; general credentials, Mesh-only, or legacy records lacking fields default both capabilities to `false`. UI connection labels, device names, and Tailscale accounts are never used as matching keys. Public summary additions:

```go
type PairedClientSummary struct {
    ID                 string    `json:"id"`
    Label              string    `json:"label"`
    CreatedAt          time.Time `json:"created_at"`
    DesktopDeviceID    string    `json:"desktop_device_id,omitempty"`
    HostScreenView     bool      `json:"host_screen_view"`
    HostDesktopControl bool      `json:"host_desktop_control"`
}
```

`remotehost.device.set_permissions` and unpair entry points share the same authorization update & revocation path. Before returning success, Server persists the change, bumps the authorization version, invalidates unredeemed tickets, and executes §9.8 stream stop / lease release. Rotating, unbinding, or re-pairing desktop credentials never restores prior sessions. Permission updates and media registrations synchronize per principal across active streams on any route.

### 15.3 Auditing

Storage:

```text
<StateDir>/remotehost-audit.jsonl
```

Permissions `0600`, max 10 MiB per file, up to 3 rotated files, honoring configured day-based retention.

Record format:

```json
{
  "ts": "2026-11-19T19:00:00+08:00",
  "event": "capture.start",
  "principal_kind": "desktop_device",
  "desktop_device_id": "dd_...",
  "session_id": "rhs_...",
  "target": "display:1",
  "result": "ok"
}
```

Never logged:

- Pixel data.
- Screenshot paths.
- Typed input text.
- Clipboard contents.
- Passwords or secure field values.
- Desktop credentials, tool delegation credentials, tickets, or full stream URLs. Delegated operations log only non-secret device and tool-session identifiers preserved across routes.

---

## 16. Client & Local Stop Entry Point

### 16.1 Mac Settings Page

Under `Settings > Devices` -> "This Mac Service", list "Screen Recording" and "Accessibility". Each row shows the OS permission state and readiness reported by Kong Server. Opening the page runs passive checks only. Clicking Authorize or Open Settings on the Mac confirms via trusted local UI per §9.2 and §10 before Server invokes `permissionflow`. When a restart is required, show affected tasks, viewers, and controllers, waiting for idle or explicit local user confirmation.

Under "Paired Devices," show "Allow Screen Viewing" and "Allow Desktop Control" toggles only for devices with a registered desktop identity. General pairings or same-account discovered devices display "Requires separate desktop pairing for screen sharing." Device names are for display only; actions bind by `desktop_device_id`. Disabling view ends both viewing and control; disabling control alone releases the lease while keeping authorized viewing active. Refresh from live server state after every action.

### 16.2 Server Menu Bar & Stop Sharing

The icon belongs to `Kong Server.app` and stays hidden when idle. When a remote viewer subscribes, Server creates the status item in the local graphical session showing viewers, controller, and "Stop Sharing & Control Now." The local stop action must be operational before any media or control is permitted. Routine status queries never show the icon. Closing main `Kong.app` leaves this stop entry fully functional.

When the user clicks Stop, Server halts delivery and releases input first, then invalidates active sessions, tickets, and reconnect eligibility, and finally removes the status item. Clients treat this as an explicit user termination and do not auto-reconnect. Loss of the graphical session or stop entry triggers the same termination path. Per-device permission toggles persist for subsequent user-initiated sessions.

### 16.3 iPad, iPhone & Another Mac

When a remote client selects a Mac under "My Devices," it displays that Mac's OS permission state and this device's view/control permissions first. If OS permissions are missing, prompt "Enable permissions for Kong Server on this Mac." If device permissions are missing, prompt "Allow this device to view the screen on this Mac." Keep actions disabled whenever state is unknown. Window targets offer "View"; display targets offer "Request Control" once the viewing session is ready and control permission is granted.

---

## 17. iPad / iOS Pure Client

### 17.1 Connectivity

Reuses existing:

- `kong.control.v1`
- `kong.terminal.v1`
- LAN / Tailscale / P2P / relay endpoint selection
- Control-plane connection selection and pairing flows
- `ClientOptions.CustomDial` / `P2PDial`

Adds:

```go
func (c *Client) DialHostStream(ctx context.Context, sessionID, ticket string) (*HostStreamConn, error)
```

Dials `/api/host/stream` over the existing transport negotiating `kong.remotehost.v1`. Desktop device credentials store per host in the client's local non-synced store. Both control and media handshakes present the device credential; media handshake also presents the session's one-time ticket. Server resolves `desktop_device_id` from the verified credential, confirms the device remains authorized and owns the session, and redeems the ticket. New devices bind independently and require host-side authorization on first use.

iCloud Mesh and Tailscale account identities handle discovery and reachability. Multiple same-account devices bind individually; when switching from LAN to Tailnet, P2P, or Relay, the client still presents its own device credential in the `Authorization: Bearer …` header during media handshake. Device A can keep viewing across route switches; Device B holding only a shared connection credential cannot redeem A's tickets or receive frames.

### 17.2 iPad's Own Permissions

Requests only:

- `NSCameraUsageDescription`: QR pairing.
- `NSMicrophoneUsageDescription`: Voice messages.
- `NSPhotoLibraryUsageDescription`: Photo attachments.
- `NSLocalNetworkUsageDescription`: Connecting to Macs on LAN.
- `NSBonjourServices`: `_kong._tcp`.

iPad never requests:

- macOS Screen Recording.
- macOS Accessibility.
- macOS Input Monitoring.

### 17.3 Remote Display

Client decoding and rendering serve both **iPad / iPhone** and **another Mac running `Kong.app`** (connecting via `serverHub`):

- `snapshot` / low-FPS JPEG: decoded directly into pure-Go `*ui.Bitmap` and rendered with `ui.Image`, zero extra native view overhead.
- `live` H.264: decoded across macOS/iOS by `internal/remoteview` once `stream.config` and IDR arrive. Configure `VTDecompressionSession` with the BGRA, Metal-compatible, IOSurface-backed attributes specified by MyGo `NativeTexture.pixelBufferAttributes`, presenting via `tex.present(pixelBuffer)` when the actual output format matches; if the decoder outputs bi-planar NV12, convert to a compatible texture or use a native display layer supporting that format. Verify channels, orientation, and letterboxing using colored test frames.
- On disconnect, permission revocation, app backgrounding, or security-triggered termination, immediately blank and clear the last frame and release textures and decoder buffers. Resume display only after re-authenticating and receiving a new decodable frame.

### 17.4 Gesture Mapping

Defaults:

- Single-finger tap: left click.
- Long press: right click.
- Two-finger vertical drag: scroll wheel.
- Single-finger drag: click-and-drag.
- Hardware keyboard: sends key events.
- Modifier bar: Cmd / Option / Ctrl / Shift.

In view-only mode, gestures pan/zoom the local viewport only. Remote input tools appear only once a display session holds an active control lease, converting gesture coordinates after stripping zoom and letterboxing per the bound display. Window sessions are always read-only; disconnect, lease loss, or target switch exits control mode immediately.

### 17.5 Foreground / Background Lifecycle

- When iPad backgrounds, release control, close the desktop media connection, and blank the view so the iOS app switcher snapshot never leaks desktop contents. Remote host unsubscribes that viewer immediately and stops capture/encoding if it was the last viewer.
- On normal disconnect or foreground return, if the login desktop and device authorization remain valid, request a fresh ticket within the 5-second metadata grace window and re-run the §12.1 media handshake; if expired, run `capture.start` again. Initial session setup waits 15 seconds for handshake before closing. Reconnect re-fetches encoder config and requires explicit control re-acquisition.
- On revocation, screen lock, secure input, local stop, or indicator loss, purge the old session and tickets immediately, show the stop reason, and stay stopped until the user manually restarts after recovery. If a network drop prevents distinguishing expiry from explicit local stop, require user-initiated restart as well.

---

## 18. Build, Signing & Packaging

### 18.1 Builds Permitted to Serve Host Desktop

Release and daily builds ship the same pre-signed `Kong Server.app`. Build scripts set `CFBundleIdentifier=app.kong.server`, `CFBundleExecutable=kong`, `CFBundlePackageType=APPL`, `CFBundleDisplayName=Kong Server`, `CFBundleIconFile=AppIcon.icns`, `LSUIElement=true`, and `NSPrincipalClass=NSApplication`, plus `NSLocalNetworkUsageDescription` and `NSBonjourServices=["_kong._tcp"]`. Generated LaunchAgents must set `AssociatedBundleIdentifiers` to the enclosing host `.app`'s actual `CFBundleIdentifier` (`app.kong` for official releases, or the custom `--bundle-id` when passed—never hardcoded or set to `app.kong.server`), so macOS associates Local Network privacy prompts with the main app that installed the agent rather than re-prompting per helper binary; standalone archives without a host app must not fabricate a nonexistent bundle association. Inside the helper bundle:

```text
Kong Server.app/Contents/
  MacOS/kong
  Frameworks/libRemotehost.dylib
  Resources/libghostty-vt.dylib
  Resources/AppIcon.icns
  Info.plist
```

Build, install, and staging each verify the actual icon file, main executable, and architecture-matching dylibs. Failed release or daily checks keep the prior passing build. Enabling remote desktop also requires an active graphical login session and healthy local sharing indicator + stop entry (§16.2); valid code signing alone never bypasses those two runtime checks.

### 18.2 Native Library Loading

Resolve the immutable version directory from the **running verified helper** and load its `Contents/Frameworks/libRemotehost.dylib`. MyGo FFI checks `MYGO_NATIVE_REMOTEHOST` first; when launching a trusted helper, Kong sets it to the canonical absolute path inside that versioned bundle, overriding any inherited env vars. CLIs, slots, dev caches, and mutable symlinks may never be used to select production desktop libraries. Missing libraries or architecture mismatches fail candidate readiness checks immediately.

### 18.3 Host App Build Script

- `script/build-creation-bundle.sh` currently builds `./cmd/kong` separately and hashes only the first tier of its Go dependencies for `SERVER_DOMAIN_SHA`. Include remotehost's `swift/Package.swift`, `swift/Sources/**`, generated Go bindings, and module descriptors actually participating in the helper build in the deterministic hash while excluding `.build` artifacts. UI-only edits keep the server hash unchanged.
- Generate and verify modules in isolated Mac build dirs (`go tool mygo native check internal/remotehost` and `go tool mygo native build -target host -lang swift internal/remotehost` for local debugging per the repo-pinned MyGo; release builds use `go tool mygo native build -target darwin-arm64,darwin-amd64 -lang swift internal/remotehost` or reuse source-hashed universal release archives, verifying target architectures before bundle assembly). Never copy debug libraries, release archives themselves, or stray dylibs from prior directories into the helper.
- Keep the embedded path `Kong.app/Contents/Resources/KongServer/Kong Server.app`. `cmd/kong-host` may accept `KONG_HOST_BUNDLE_PATH` to locate factory resources for lookup only; candidates must still pass §18.6 verification.
- Sign embedded dylibs and helper executables first, then the helper bundle, then the outer host `.app`. Release, daily install, and staging verify the exact same signed bundle. `script/install-daily.py` continues coordinating switches with the running server via the built-in update flow.

### 18.4 Standalone Install & SSH

Preserve `bin/kong` and existing Linux archive layouts. Both desktop-capable Darwin archives must also include the complete, signed, architecture-matching `Kong Server.app` at archive root. Update `script/build-server-tarballs.sh` and `internal/kongd/sshtunnel/install.go` together so `~/.local/share/kong/bin/kong` remains the CLI entry while `server start` discovers the pre-signed bundle in the same release directory and activates it per §18.5. Remote installation never requires signing keys on the target Mac.

Failed unpack or updates preserve the last working installation. SSH install scripts must honor §19.2 busy checks and never override a refused `server stop`. When a remote host has only a bare CLI, legacy archive, or headless session, Terminal, Agent, and connectivity continue working with desktop status explaining why desktop sharing is unavailable. Remote installation itself never triggers OS permission prompts.

### 18.5 Staging & Creation Mode

`stagePrebuiltServerHelperBundle` verifies candidate signatures first, copies verbatim with `ditto` into the immutable version directory, and verifies the copy. `prebuiltServerHelperApp` currently recognizes only host `Contents/Helpers/kong`; extend it to recognize the supported §18.4 layout as well. Writing a version only makes it eligible for trial launch; activation is governed by §18.7.

UI-only Creation slots continue using the factory helper. Server-domain slots run their slot server for Terminal and Agent features, keeping desktop capabilities disabled with UI guidance to switch back to factory whenever the build fails §18.6. Never prompt for publisher certs or ad-hoc sign production helpers at runtime. Bare CLIs / slots retain existing startup and terminal library discovery. Test unsigned desktop code using isolated `StateDir` + fake backend, and run real TCC acceptance in VMs with trusted signed builds.

Protect `remotehost` and `remoteview` native sources and generated bindings in `IsForbiddenRepoPath` (`internal/creation/patchstack.go`) while keeping the offline toolchain working as-is. Register `internal/remotehost/`, `internal/remotehostsvc/`, and `internal/serverui/` in `MatchesServerDomain`. `internal/remoteview/` is client-only and must not trigger server restarts when edited alone.

### 18.6 Code Identity & Entitlements

Verification must cover signature validity, `app.kong.server` identifier, release-configured Developer ID Application team and designated requirement, Hardened Runtime, secure timestamp, and nested binaries. Passing `codesign --verify` alone or matching a team string is never enough to treat a bundle as a production desktop helper. Upgrade tests on trusted builds compare designated requirements between old and candidate builds while allowing cdhash changes across versions. Final readiness is confirmed by `permissionflow.Check` inside the running helper and post-grant functional checks.

### 18.7 Per-Endpoint Activation, Rollback & Version GC

- **Directory convention**: Immutable shared bundles live at `<StateDir>/KongServer/Versions/<tag>/Kong Server.app` (used only for verification, caching, and rollback—never executed directly). `Config.ServerDir()` isolates per endpoint; `<ServerDir>/Kong Server.app` must be a **real `.app` directory** (materialized via `ditto`/APFS clone and swapped atomically via same-volume `RENAME_SWAP`, never a symlink to `Versions/<tag>`), because macOS `execve`/`proc_pidpath` resolves symlinks to hashed `Versions/<tag>` paths and causes Local Network Privacy to re-prompt on every update. Trial launches, production `launchd` jobs, `MYGO_NATIVE_*` paths, and `GuideOptions.App` all point to `<ServerDir>/Kong Server.app`. Legacy symlink installs migrate in place to real directories during stop-switch or same-version startup.
- **Recording & verification**: Persist `active`, `previous`, and in-flight `pending` version refs atomically in `<ServerDir>/helper-activation.json`, and write the materialized tag outside the bundle at `<ServerDir>/.helper-bundle-tag` (never inside `.app`, preserving code-signature sealing). Serialize switches using the endpoint's start lock. Write candidate to the shared version dir and record `pending`. Once §19.2 switch eligibility is met, old instance stopped, and socket released, clone candidate and `RENAME_SWAP` it into `<ServerDir>/Kong Server.app` (keeping the old bundle as a sibling backup), run `lsregister -f <ServerDir>/Kong Server.app` to refresh the Mach-O UUID registration at the fixed path, and start a one-shot trial job (`KeepAlive=false`) directly from `<ServerDir>/Kong Server.app/Contents/MacOS/kong`. This causes a brief endpoint outage between old exit and production job readiness. Only startup probing is allowed during trial launch—no new user sessions may be accepted. Verify live process, endpoint, `StateDir`, instance ID, version tag/source hash, healthy control plane, and—for desktop bundles—loadable native library. A ready FIFO signal, an old process returning `Running`, or pre-existing TCC grants never suffice as trial proof.
- **Commit or rollback**: Once healthy, cleanly shut down the trial job, install the production job with configured `KeepAlive`, re-verify identity and readiness, then commit `active=candidate`, `previous=old`, clear `pending`, and delete the sibling backup. If any step fails, stop the trial/production candidate, `RENAME_SWAP` the sibling backup back into `<ServerDir>/Kong Server.app` (or re-materialize from `Versions/<previous>`), refresh LaunchServices at the fixed path, restore the prior job config, and verify old readiness, reporting both the original error and rollback result. On first install with no prior version, delete `<ServerDir>/Kong Server.app`, remove the failed job, and report not started. If the process exits mid-switch, startup inspects `pending` and the active job—completing commit if already healthy, otherwise restoring the last committed version. Never let a failing candidate crash-loop under `KeepAlive`.
- **Reference-counted GC**: Version publishing, ref updates, and GC share a short-lived version-dir lock within the same `StateDir` (never held while waiting for process startup). After a successful switch, GC collects `active/previous/pending` refs across all endpoints, live running processes, registered `launchd` jobs referencing immutable versions, and unmigrated legacy launch configs. Only remove versions with valid manifests and zero references; skip if any ref is unreadable or unrecognized. Retention limits count all active refs. Delete only Kong-owned files; deleting old bundles never modifies system TCC. Legacy job migration touches only verified endpoint-owned jobs—never batch-unregister by label prefix.

---

## 19. Migration Plan

### 19.1 Existing Installs & Migration Starting Point

Section 2 records the 2026-11-19 inspection where the helper already had Developer ID and icon while historical TCC still held the old ad-hoc entry. Whether re-authorization is needed depends on the logged-in user, current helper identity, and OS evaluation. Inspect each endpoint's running records, job, and executable bundle to establish `active` rather than inferring from the last-written global `Current`. Preserve unrecognized legacy versions until verified.

### 19.2 Switch & Restart Conditions

1. The updater downloads, verifies, and stages candidates while the old server keeps running. GUI, CLI, SSH installers, and server stop RPC share server-reported busy state covering at least active Agent turns, active screen subscriptions, and control leases alongside existing client/activity checks. While busy, display blocking items and defer auto-restart; explicit user confirmation to restart immediately tears down desktop streams and releases leases and keys first. Auto-restart re-checks busy state upon receiving the stop request to avoid races with newly created sessions.
2. Once idle or explicitly confirmed, run trial launch and commit per §18.7, reporting endpoint and final running version (plus rollback status on failure). During initial rollout of desktop support, older servers lacking new status fields are handled via feature negotiation; never treat a server advertising remotehost with unknown state as idle.
3. Opening Mac permissions UI queries passively first; only explicit user action in trusted local UI triggers OS requests or guides via Server. If OS indicates restart is required, follow the same busy check, restart, and re-verify. iPad displays Mac status and local-Mac instructions.
4. VM acceptance covers clean install, legacy ad-hoc-to-release migration, normal A→B upgrade under the same designated requirement, two endpoints on different versions, rollback after candidate launch failure, and deferred auto-restart when 0 Agent turns exist but iPad is actively viewing. Record running versions, passive permission states, and functional outcomes before/after upgrade; record actual OS prompt counts observed.

### 19.3 Legacy Permission Entries

The new product flow has zero dependency on legacy `app.kong` Screen Recording or Accessibility entries. Users may clean up old entries in System Settings if they wish. Install, upgrade, rollback, and GC never write to the TCC database, clear records, or restart `tccd` as a migration step.

---

## 20. Development Acceptance

Required outcomes after implementation. Group 1 verifies authorization logic using fake devices, controllable clocks, UI state, and fake capture backends. Real TCC dialogs, denial recovery, and first-launch checks run exclusively on isolated macOS VMs leased through `cua-pool`.

### 20.1 Identity, Revocation & Recovery

| Scenario | Steps | Pass Criteria |
| --- | --- | --- |
| Two iPads on same account | Both A and B connect to the same Mac via iCloud Mesh. Complete dedicated desktop pairing for each; grant view to A only. Switch A from LAN to same-account Tailnet while B also attempts to view | A keeps using its original `desktop_device_id` across route switches. B and Mesh-only credentials receive zero frames and zero window lists. A also cannot run AX or input |
| Media tickets | B connects with B's credential + A's ticket; A connects with valid credential + expired or already-redeemed ticket; ticket-only connect | All rejected with zero pixels emitted. Valid identity + matching session + fresh one-time ticket succeeds exactly once. Legacy terminal ticket behavior stays compatible |
| Device revocation | While A is viewing, create a pending session for A with an unredeemed ticket. Revoke A on Mac while A attempts redemption, reconnect, and frame reads | Before success returns, A's stream closes, queue clears, old tickets and control are invalidated, and cross-route reconnect fails. With B independently authorized, revoking A leaves B unaffected |
| Revoke control only | A holds both permissions and is holding down a modifier key; Mac disables control only | Key released, lease freed, AX elements and pending inputs invalidated; A continues viewing |
| Tools vs local UI | Invoke from managed local tool, remotely initiated Agent, writer-switched PTY, SSH forward, and plugin vs real user action in local Settings | Each caller gets only §10 permissions. Unverifiable provenance cannot access desktop; remote, scripts, or CLI cannot open OS prompts or change device toggles |
| Local indicator | Simulate indicator creation failure, pre-first-frame loss, mid-stream loss, and local Stop click | Zero capture/input counts on creation failure; on loss or Stop, delivery halts, queues/tickets/keys clear, while terminals keep working |
| Login desktop exclusivity | Acquire control concurrently on two displays / two endpoints of one login desktop, plus once on a window session | Exactly one display session succeeds; the second receives `control_lease_conflict`; window session returns `target_read_only`. RPC and media input both reject wrong session/lease/owner |
| Initial connect & disconnect | Disconnect during control and retry within 5s, after 5s, and after 15s initial pending timeout | Disconnect immediately releases control; last subscriber leaving stops native capture. Within grace, same principal reconnects with a fresh ticket; after expiry, requires `capture.start`. Screen lock, revocation, and local Stop terminate session with zero grace |

### 20.2 Media & Clients

- Run real control/media handshakes against a fake backend, verifying identical dedicated-credential enforcement across local mux, remote allowlist, Tailscale-owner fast path, and SSH forwarding. Native clients complete one authenticated handshake and first frame each over LAN, Tailnet, P2P, and Relay; iOS tests its supported routes.
- Start "JPEG excluding Kong" and "H.264 live stream including Kong" concurrently on the same display in both start orders. Verify window visibility, cursor, codec, and actual resolution per frame. Two viewers with identical configs share resources; ending snapshot or dropping one viewer leaves the other running.
- Verify 64 KiB chunk boundaries, out-of-bounds checks, and reassembly limits. Verify recovery from `stream.config` + IDR on lost reference frames, new subscribers on static desktops, decoder rebuilds, and network switches. Slow viewers never stall other devices, and capture/encode counts drop to zero once the last viewer disconnects.
- Inspect colored test frames on iPad for color channels, orientation, scaling, and letterboxing. Confirm view-only window touch affects local viewport only, while display control maps accurately under negative-origin multi-monitor setups and Retina scaling. Confirm backgrounding, revocation, or stop blanks both the screen and app switcher snapshot.
- Stream H.264 720p/15 fps continuously for 5 minutes; record device, negotiated format, sent/displayed frames, drops, memory, and reconnect recovery. Record simulator and physical-device decoder results separately.

### 20.3 Native Permissions & Upgrades

- Install isolated signed bundle in a clean VM. Cold launch and opening Settings stay silent. After local Authorize click, verify OS recognizes `app.kong.server`, guide works after denial, and real screenshots + AX actions succeed on a controlled test app. Determine restart necessity from reported readiness state.
- Close main `Kong.app` mid-share and stop sharing via Server's menu bar item. Verify pre-first-frame lock, mid-stream secure input, and local stop loss all halt remote capture and input. Verify click, scroll, key release, and protected-target rejection against a test app. Verify large AX trees containing CJK, quotes, and long values generate valid bindings and truncate cleanly as valid JSON within `MaxMessageBytes`. Never run TCC or first-prompt tests on physical host machines.
- Run dual-endpoint upgrades under an isolated `StateDir` per §18.7 and §19.2. Inject candidate startup failure, pre-commit interruption, and production job health-check failure; verify healthy rollback, continued service on the sibling endpoint, reference retention, and zero GC while recovery is incomplete.
- Test upgrades with "0 Agent turns, 1 iPad viewer" and "active control lease." Client, CLI, SSH, and server auto-update paths defer restart until the last blocker clears; verify race protection against new subscriptions arriving between idle check and stop.
- Verify host release bundle, standalone signed Mac release bundle, and UI-only Creation slot reusing factory helper. Verify unsigned or headless cases report desktop unavailable while core services still run. Record VM results for legacy ad-hoc migration and same-identity upgrades.

### 20.4 Project Checks

Pass explicit isolated `StateDir`s (e.g. `t.TempDir()`) and matching endpoints to every test server, scrubbing inherited server-discovery variables first:

```sh
env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR ./script/test.sh ./internal/kongd -run 'RemoteHost|Remotehost' -count=1
go tool mygo vet .
```

Subsequent groups test `internal/servercli`, `internal/termsvc`, `internal/agentsvc`, root UI, and upgrade paths as modified. Run `go tool mygo native check internal/remotehost` (and corresponding `remoteview` checks) when touching Swift native modules; run `go tool mygo i18n check .`, `go tool mygo generate .`, and focused `ui.Tester` tests when touching UI copy. After building iOS clients, verify only client modules are linked. GUI acceptance follows `cua-pool` procedures, releasing leases and cleaning up test processes and temporary state afterward.

---

## 21. Implementation Groups

| Group | Changes & Dependencies | Group Exit Criteria |
| --- | --- | --- |
| 1. Identity, Device Auth & Protocol | Add principals, permissions, and session state in `internal/kongd`; extend `pairing.go`, `tickets.go`, control/media auth, and error codes. Preserve trusted provenance in `termsvc`/`agentsvc`; expose shared `kong remotehost` in `servercli`. Fake backend models native ops, locks, indicator, and clock | All §20.1 cases pass—especially same-account A/B route switching & revocation and ensuring SSH/shared PTY cannot gain local management identity. Legacy pairings remain connect-only. Production advertises only backed features |
| 2. Mac Permissions & Local Stop Entry | Wire trusted local confirmation, hidden AppKit loop, and `permissionflow` across `internal/serverui`, `internal/kongd/lifecycle.go`, and `internal/servercli/cli.go`. Signature-verify helpers; wire menu-bar readiness/loss into session manager | VM passes silent cold launch, denial guide, and permission attribution; Stop remains available after main app quits; zero remote frames/input when headless or indicator fails |
| 3. JPEG Snapshots & Viewing | Implement enumeration, snapshots, and low-FPS JPEG in `internal/remotehost` and `internal/remotehostsvc`. Wire Group 1 ticket validation into media routes plus screen-lock/secure-input detection and queue flush; bundle & sign native dylib in test helper | Real VM frames visible; zero remote OS prompts when permission denied; two viewers revoke independently. 64 KiB chunks reassemble cleanly; native capture count drops to zero on last disconnect |
| 4. H.264 & iPad Decoding | Implement VideoToolbox encoding and keyframe requests in `internal/remotehost/swift`; wire macOS/iOS decoding in `internal/remoteview`. Share capture & encode per §13.5 | §20.2 mixed JPEG/H.264 with opposite exclusion filters passes in both start orders; static-screen joins and lost-reference recovery work; iPad renders accurate colors |
| 5. Input & Accessibility | Enforce display sessions and single-controller login-desktop lease across shared desktop manager and Swift AX/CGEvent entry points. RPC and media share identical auth, input-state, and protected-target checks | Only one controller across displays/endpoints; windows stay read-only; bad leases and protected targets rejected; disconnect/revocation leaves no stuck keys |
| 6. Mac & Mobile UI | Wire local authorization, per-device toggles, and remote desktop view into `devices_settings.go`, `devices_remote_ui.go`, and `server_hub.go`. Implement iPad touch gestures, foreground/background handling, Bonjour/Local Network plists, and all target locales | Granting view to A then revoking control leaves B's config/actions independent; clients distinguish missing OS grant, missing device grant, read-only window, and lease conflict |
| 7. Distribution & Migration | Update `staging.go`, `lifecycle.go`, updater/SSH install (`internal/kongd/sshtunnel/install.go`), build scripts, and Creation Mode rules per §18–19. Per-endpoint healthy release and rollback refs | §20.3 busy upgrades, dual-endpoint, failure recovery, active-version retention, and signing matrix pass before enabling official distribution |

## 22. Development & Review Order

1. Implement group by group. Group 1 verifies authorization, route-switching, and revocation logic in parallel before wiring native capture. Submit targeted checks per group.
2. Protocol types may be declared up front, while advertised `features`, settings toggles, and client entry points expose only implemented, testable capabilities. Before Group 3 delivers real pixels, signing, security-state checks, local stop entry, and revocation handling must already be in place.
3. Production packaging and migration validate in Group 7; signing, library-bundling, and hash changes needed by earlier groups to build real VM test bundles ship with the group that first needs them.

## 23. Compatibility & Failure Handling

| Condition Encountered | Server & Client Behavior |
| --- | --- |
| Legacy host, Linux, or base service without production desktop module | Return available features or `unsupported`, keeping Terminal and Agent working; client hides/disables unsupported entries per `features` |
| OS permission changed; Server needs restart to capture | Return `needs_restart=true` and `screen_capture_ready=false`; local UI follows §19.2 busy gating |
| iPad backgrounded past reconnect grace, or lost connection on network switch | Clear last frame and input state; re-verify device and session per §17.5. On explicit stop, revocation, or ambiguous termination, wait for user restart |
| AX element vanished, current window unresolvable, or focus moved to protected UI | Return target error or reject action; never fall back to coordinate clicks |
| Security state change or sharing indicator / stop entry lost | Halt delivery and input immediately, flush queues, release leases, show stop reason on Mac and remote; ordinary Terminals keep running |
| Update failed while previous version still active | Keep previous healthy version and its refs; roll back per endpoint; defer GC until recovery completes |

## 24. End-User-Visible Outcome

Mac users grant system permissions to `Kong Server` and choose which devices may view or control that Mac. Terminal and Codex share capabilities within authorized tool sessions. The Mac menu bar displays who is viewing or controlling and lets the user stop at any time. iPads can view a single window or take desktop control once a display control lease is granted. Additional same-account or external devices bind and authorize individually.

## 25. Minimal End-to-End Walkthrough

### 25.1 First-Time Authorization

Open Kong Settings on Mac (`remotehost.status` runs passively). User clicks Authorize; Server's local UI confirms explicitly, returns current status immediately, runs `permissionflow.Request` in the background, and passively re-checks afterward. If still denied after initial attempt, the same flow chains directly into `remotehost.guide` showing the draggable `Kong Server.app`; "Open System Settings" follows the same path when ungranted and opens the pane directly once granted. Canceling confirmation, dismissing the OS prompt, or closing the drag card ends the flow without auto-reopening. If `needs_restart` is true, restart per §19.2, re-check readiness, and capture a test frame; iPad shows corresponding status only.

### 25.2 iPad View & Control

```text
Mac user confirms Device A's desktop authorization locally; Device B's general same-account connection stays unchanged.
A opens a desktop control connection with its device-specific credential and queries remotehost.status.
A calls remotehost.capture.start for a display, receiving session_id and a 15s initial ticket.
A connects to /api/host/stream with device Authorization + ticket.
Server atomically verifies device, ticket, session, and live permissions, shows local stop entry, and streams frames.
If A only has view permission, A stops here and the media stream continues.
If Mac later grants A control, A calls remotehost.control.acquire {session_id} and receives lease_id.
A calls remotehost.input.send {session_id, lease_id, events}.
A calls remotehost.ax.tree {session_id, lease_id, pid} and uses returned element_ids.
A calls remotehost.ax.perform {session_id, lease_id, element_id, action: press}.
A calls remotehost.control.release {session_id, lease_id}, continuing to view or stopping its session.
```

### 25.3 Live Revocation

Mac user disables Device A's view permission. Server halts A's video and input, releases leases, invalidates pending tickets, and then confirms revocation. Even across route switches, A must be re-authorized locally before viewing again; Device B's independent authorization and session stay unaffected. Acceptance checks delivered frame counts, input events, and connection states directly.
