# macOS / Windows Dual-Platform Alignment Plan

- **Status**: Superseded by [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) · [resource-protection.md](resource-protection.md)
- **Scope**: Align Windows desktop functionality, system integration, remote desktop client/host capabilities, resource protection, and release packaging with macOS.
- **Related Living Specs**: [docs/specs/README.md](README.md) · [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) · [resource-protection.md](resource-protection.md) · [mesh-and-store.md](mesh-and-store.md)

---

## 1. Why

Current Windows desktop builds diverge from macOS in four areas:
1. Platform defaults and local integrations (shortcut key defaults, live system dark-mode tracking, chiptune notification sounds, system HTTP proxy discovery for Iroh P2P, remote Tailscale sign-in options, reset identity preservation, and Windows OpenSSH `TERM` guard).
2. Remote desktop viewer (`internal/remoteview`): Windows currently returns `errors.ErrUnsupported` and falls back to static JPEG snapshots without interactive control or live video/audio decoding.
3. Remote desktop host (`internal/remotehost` / `internal/remotehostsvc`): Windows currently returns `"Remote host requires macOS."` instead of sharing its screen, audio, and input.
4. Process resource monitoring (`internal/resourcediag`), video tool-card poster extraction, and NSIS installer packaging.

## 2. Phased Implementation & Intention Groups

### Phase 1 — Desktop Defaults, System Appearance, Notification Sounds, Proxy Discovery & Config Parity
- **Group 1 — Windows Defaults & Settings Parity**:
  - Platform-aware shortcut defaults (`F11` fullscreen, `Ctrl+Alt+S` screensaver, `Ctrl+Alt+I` insert path on non-macOS) avoiding `Ctrl+F` / `Ctrl+S` collisions.
  - Windows Registry theme detection and event-driven live watch (`system_appearance_windows.go`) without polling.
  - Pure-Go chiptune PCM synthesizer and `mygo/audio` (WASAPI) notification sound playback (`internal/notices`), unlocking Windows notification audio preferences.
  - Windows system HTTP(S) proxy discovery from Registry `Internet Settings` for adaptive Iroh P2P relay dialing (`internal/kongd/p2p_proxy_windows.go`).
  - Remote Tailscale `AuthKey`, `ControlURL`, and `AdvertiseTags` editing parity; preserving `prefs.Server` identity (`ClientLabel`, `RemoteControl`) on settings reset; Windows `cmd /c` SSH `TERM` guard.
  - **Invariant**: macOS behavior and user custom overrides remain unchanged; all new Windows helpers pass unit tests and `go vet` for `windows/amd64`.

### Phase 2 — Windows Remote Desktop Client Parity
- **Group 2 — Preparatory Refactor**: Extend `internal/remoteview` and `remote_desktop_canvas_hud.go` to support GPU YUV (`ui.Bitmap.UpdateYUV` with D3D11 NV12 shaders) alongside Apple `ui.NativeView` (`CVPixelBuffer`).
- **Group 3 — Windows Hardware Decode & Audio**: Implement Windows `remoteview` using Media Foundation `IMFTransform` H.264/HEVC decoding (DXVA hardware + software fallback), `go-aac` + `mygo/audio` WASAPI playback, and Win32 PNG clipboard read/write.
- **Group 4 — Windows Input, Pointer Lock & Cross-OS Keymap**: Complete pointer lock, relative trackpad/mouse deltas, wheel/touchpad scroll, cross-OS modifier mapping, IME text input, and drag-and-drop file transfer on Windows.
- **Invariant**: Windows clients receive live 60fps+ H.264/HEVC streams over WebSocket or Iroh QUIC RTP+FEC without falling back to static JPEG snapshots; macOS and iOS `ui.NativeView` rendering remains untouched.

### Phase 3 — Windows Remote Desktop Host Parity (User-Mode Standard Edition)
- **Group 5 — Capability-Driven Host Model**: Replace hardcoded `runtime.GOOS == "darwin"` remote-host assumptions in `gateway_mesh.go`, `remotehost_settings_ui.go`, and `internal/kongd/remotehost_*.go` with explicit host capability reporting and shared `MaxSessionMinutes` enforcement.
- **Group 6 — Windows Native Capture, Encoding & Input Injection**: Implement `internal/remotehost/rust/` (DXGI Desktop Duplication, Windows Graphics Capture for windows, Media Foundation H.264/HEVC encoding, WASAPI loopback AAC capture, Win32 `SendInput`, clipboard, cursor shape, display modes, window focus/enumeration, keep-awake, and workstation lock) plus `internal/serverui/ui_windows.go` active sharing indicator.
- **Invariant**: Zero capture encoders or timers run when `len(sessions) == 0 && len(leases) == 0`; releasing control or stopping sharing immediately releases all held keys and mouse buttons.

### Phase 4 — Resource Protection, Video Posters & Release Packaging
- **Group 7 — Native Win32 Resource Monitoring & Video Posters**: Implement Win32 process tree and CPU/memory sampling (`CreateToolhelp32Snapshot`, `GetProcessTimes`, `GetProcessMemoryInfo`, `GlobalMemoryStatusEx`) in `internal/resourcediag`, plus Media Foundation video frame poster extraction (`agent_video_poster_windows.go`).
- **Group 8 — Windows Installer & Release Pipeline**: Stabilize NSIS installer creation (`script/build-windows.sh`), update manifest generation, and end-to-end verification on a Windows test machine (`build-pc`).
- **Invariant**: Zero subprocess launches inside monitoring loops and zero idle polling.

## 3. Non-Goals

- Apple-exclusive features remain macOS/iOS-only: iCloud Auto-Mesh (`internal/applecloud`), Dock badge/position, Core Text font thickening, Option-as-Alt, Metal HUD, and macOS Liquid Glass tinting.
- Privileged Windows kernel/system extensions (signed IddCx virtual display driver and `LocalSystem` Windows Service for pre-login/UAC desktop unlock) and Windows Creation Mode self-rebuild are deferred to a follow-up phase.

## 4. Execution & Review Contract

- Implement one group at a time in clean commits inside an isolated worktree.
- Run targeted `go vet`, cross-OS `GOOS=windows GOARCH=amd64 go vet`, unit tests, `go run ./script/archlint`, and live verification on Windows test host `build-pc` at each phase.
- After all phases ship, merge enduring ownership and invariant updates into [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) and [resource-protection.md](resource-protection.md), then mark this proposal `Status: Superseded by ...` and register it under Superseded Specifications in [docs/specs/README.md](README.md).
