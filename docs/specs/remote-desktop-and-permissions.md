# Host TCC Permissions & Remote Shared Desktop

- **Status**: Active
- **Domain**: macOS TCC and Windows user-mode host ownership, low-latency desktop capture/streaming, client decoding, and remote input control

## 1. Code Ownership

- **Native Host Capture & Input**: [remotehost.go](../../internal/remotehost/remotehost.go) (macOS Swift), [winhost.go](../../internal/remotehost/winhost/winhost.go) (Windows Rust DXGI/WGC/Media Foundation/WASAPI/`SendInput`), `internal/remotehostsvc`, [ui.go](../../internal/serverui/ui.go) (`ui_darwin.go`, `ui_windows.go`)
- **Host Session, Peer Creds & Lease Manager**: `internal/kongd/remotehost_*.go`, [peercred_darwin.go](../../internal/kongd/peercred_darwin.go), [peercred_windows.go](../../internal/kongd/peercred_windows.go)
- **Apple Screen Sharing Client**: [session.go](../../internal/transport/appleshare/session.go) (RFB 003.889 + Adaptive Media `0x1c`/`0x3f2` SRTP HEVC/H.264/AAC-ELD), [appleshare_session.go](../../internal/ui/remotedesktop/appleshare_session.go), [appleshare_pumps.go](../../internal/ui/remotedesktop/appleshare_pumps.go)
- **Native Client Video/Audio View**: [remoteview.go](../../internal/remoteview/remoteview.go), [mfdec.go](../../internal/remoteview/mfdec/mfdec.go) (Windows DXVA/MFT decode + NV12 GPU upload)
- **Remote Desktop & Permission UI**: [controller.go](../../internal/ui/remotedesktop/controller.go), [app_mode.go](../../internal/ui/remotedesktop/app_mode.go), [remote_desktop_host.go](../../remote_desktop_host.go), [devices_host.go](../../devices_host.go), `internal/ui/devices/`

## 2. Architecture & State Boundaries

1. **Capability-Driven Host Trust (`darwin` vs `windows`)**:
   - **macOS (`Kong Server.app`)**: `app.kong.server` is the sole bundle that checks and holds Screen Recording and Accessibility TCC permissions while display clients hold zero host capture TCC permissions. All OS/TCC permission preflights, user-triggered requests, and System Settings guides route through MyGo `permissionflow`.
   - **Windows (`windows_user`)**: User-mode capture runs directly via DXGI Desktop Duplication / GDI fallback, WASAPI loopback, and Win32 `SendInput`. Local AF_UNIX peers verify same-user `kong.exe` image/SID identity (`WSAIoctl` `SIO_AF_UNIX_GETPEERPID` + Winhost token check); `MaxSessionMinutes` and `AutoLockOnDisconnect` apply while macOS-only TCC and virtual-display controls stay hidden.
2. **Streaming, Virtual Displays & App Mode**:
   - Supports H.264, HEVC, and JPEG capture across physical displays, isolated windows/App Mode, and macOS on-demand virtual displays over WebSocket binary streams or Iroh QUIC RTP with GF(256) FEC recovery.
   - Windows viewers decode live H.264/HEVC streams into NV12 textures rendered through GPU YUV (`ui.Bitmap.UpdateYUV`), play AAC audio over WASAPI, sync PNG clipboard, and support pointer lock and cross-OS key/IME mapping.
   - Active screen-share viewers and held input control leases mark the host busy and show a native menu bar or Win32 tray indicator (`internal/serverui`).
   - Re-acquiring control from the same paired client device (`subj.key` or `pairedClientID`) supersedes that client's stale lease (`supersedeSameSubjectLeasesLocked`) rather than failing with `control_lease_conflict`, while keeping conflicts enforced across distinct devices; video viewers wait for a decoded frame (`hasVisualFrameReady`) before showing emerald `In control` chrome.
   - **Startup auto-selection (`RemoteDesktopModeAuto`)**: Default host mode connects directly via Kong Server with zero probe overhead when no Apple Screen Sharing credentials are saved, probes RFB `003.889` (`450ms` timeout) when saved credentials exist, and automatically falls back to Kong Server on an unreachable port or rejected credentials.
3. **Uninterrupted Lock-Screen & Wake Access**:
   - Host lock state and macOS Secure Event Input report passively in `RemoteHostStatus` (`screen_locked`, `secure_input`); locking the macOS screen never terminates an active paired stream.

## 3. Hard Invariants & Non-Goals

- **Formal Developer ID signing required on macOS**: Every macOS host/client build and isolated E2E test bundle uses a real `Developer ID Application` identity (`TeamIdentifier` intact) for TCC attribution and `NSGlassEffectView`; Windows native DLLs (`Winhost.dll`, `Mfdec.dll`) link only Windows inbox DLLs.
- **Zero capture or timer work at rest**: When `len(sessions) == 0 && len(leases) == 0`, capture encoders, virtual displays, and state broadcasts stay completely idle; releasing control or stopping sharing immediately releases all held keys and mouse buttons.
