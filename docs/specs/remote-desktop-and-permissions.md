# Host TCC Permissions & Remote Shared Desktop

- **Status**: Active
- **Domain**: macOS TCC permission ownership, low-latency desktop capture/streaming, and remote input control

## 1. Code Ownership

- **Native Capture, Input & TCC Bridge**: [remotehost.go](../../internal/remotehost/remotehost.go), `internal/remotehostsvc`, `internal/serverui`
- **Host Session, Transport & Lease Manager**: `internal/kongd/remotehost_*.go`
- **Native Client Video/Audio View**: [remoteview.go](../../internal/remoteview/remoteview.go)
- **Remote Desktop & Permission UI**: [controller.go](../../internal/ui/remotedesktop/controller.go), [app_mode.go](../../internal/ui/remotedesktop/app_mode.go), [remote_desktop_host.go](../../remote_desktop_host.go), [devices_host.go](../../devices_host.go), `internal/ui/devices/`

## 2. Architecture & State Boundaries

1. **Single Host TCC Owner (`Kong Server.app`)**:
   - `Kong Server.app` (`app.kong.server`) is the sole bundle that checks and holds host Screen Recording and Accessibility permissions; thin display clients (`Kong.app` on local/remote Macs, iPad, iPhone) hold zero host capture TCC permissions.
   - All OS/TCC permission preflights, explicit user-triggered requests, and System Settings recovery guides route through MyGo `permissionflow` (never ad-hoc `AXIsProcessTrusted` scatter or raw `open x-apple.systempreferences:...` shell commands).
2. **Streaming, Virtual Displays & App Mode**:
   - Supports H.264, HEVC, and JPEG capture across physical displays, isolated windows/App Mode, and on-demand virtual displays, transported over WebSocket binary streams or Iroh QUIC RTP with GF(256) FEC recovery.
   - Active screen-share viewers and held input control leases mark the host server busy so background updates never interrupt a live session without confirmation, and surface a visible host indicator via `internal/serverui`.
3. **Uninterrupted Lock-Screen & Wake Access**:
   - Host screen lock and macOS Secure Event Input are reported passively in `RemoteHostStatus` (`screen_locked`, `secure_input`) so authorized paired clients can wake and unlock the Mac remotely (including macOS RFB/Screen Sharing unlock integration); locking the screen never terminates an active paired stream.

## 3. Hard Invariants & Non-Goals

- **Formal Developer ID signing required**: Every host/client build and isolated E2E test bundle must be signed with a real `Developer ID Application` identity (`TeamIdentifier` intact) so macOS TCC attribution and `NSGlassEffectView` vibrancy work reliably; never use ad-hoc `-sign -`.
- **Zero capture or timer work at rest**: When `len(sessions) == 0 && len(leases) == 0`, capture encoders, virtual displays, and state broadcasts stay completely idle.
