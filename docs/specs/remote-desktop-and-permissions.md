# Host TCC Permissions & Remote Shared Desktop

- **Status**: Active
- **Domain**: macOS TCC and Windows user-mode host ownership, low-latency desktop capture/streaming, client decoding, and remote input control

## 1. Code Ownership

- **Native Host Capture & Input**: [remotehost.go](../../internal/remotehost/remotehost.go) (macOS Swift), [winhost.go](../../internal/remotehost/winhost/winhost.go) (Windows Rust DXGI/WGC/Media Foundation/WASAPI/`SendInput`), `internal/remotehostsvc`, [ui.go](../../internal/serverui/ui.go) (`ui_darwin.go`, `ui_windows.go`)
- **Host Session, Peer Creds & Lease Manager**: `internal/kongd/remotehost_*.go`, [peercred_darwin.go](../../internal/kongd/peercred_darwin.go), [peercred_windows.go](../../internal/kongd/peercred_windows.go)
- **Apple Screen Sharing Client**: [session.go](../../internal/transport/appleshare/session.go) (RFB 003.889 + Adaptive Media `0x1c`/`0x3f2` SRTP HEVC/H.264/AAC-ELD), [appleshare_session.go](../../internal/ui/remotedesktop/appleshare_session.go), [appleshare_pumps.go](../../internal/ui/remotedesktop/appleshare_pumps.go)
- **Native Client Video/Audio View**: [remoteview.go](../../internal/remoteview/remoteview.go), [mfdec.go](../../internal/remoteview/mfdec/mfdec.go) (Windows DXVA/MFT decode + NV12 GPU upload)
- **Remote Desktop & Permission UI**: [controller.go](../../internal/ui/remotedesktop/controller.go), [app_mode.go](../../internal/ui/remotedesktop/app_mode.go), [remote_desktop_host.go](../../remote_desktop_host.go), [devices_host.go](../../devices_host.go), `internal/ui/devices/`
- **Screen Apps (macOS)**: [screen_apps.go](../../internal/ui/remotedesktop/screen_apps.go) (placement), [screen_app_host.go](../../screen_app_host.go) (main app side), [screen_app.go](../../screen_app.go) and [screen_app_remote.go](../../screen_app_remote.go) (the screen app), [screenapp](../../internal/client/screenapp/protocol.go) (the link between them)

## 2. Architecture & State Boundaries

1. **Capability-Driven Host Trust (`darwin` vs `windows`)**:
   - **macOS (`Kong Server.app`)**: `app.kong.server` is the sole bundle that checks and holds Screen Recording and Accessibility TCC permissions while display clients hold zero host capture TCC permissions. All OS/TCC permission preflights, user-triggered requests, and System Settings guides route through MyGo `permissionflow`.
   - **Windows (`windows_user`)**: User-mode capture runs directly via DXGI Desktop Duplication / GDI fallback, WASAPI loopback, and Win32 `SendInput`. Local AF_UNIX peers verify same-user `kong.exe` image/SID identity (`WSAIoctl` `SIO_AF_UNIX_GETPEERPID` + Winhost token check); `MaxSessionMinutes` and `AutoLockOnDisconnect` apply while macOS-only TCC and virtual-display controls stay hidden.
2. **Streaming, Virtual Displays & App Mode**:
   - Supports H.264, HEVC, and JPEG capture across physical displays, isolated windows/App Mode, and macOS on-demand virtual displays over WebSocket binary streams or Iroh QUIC RTP with GF(256) FEC recovery.
   - Windows viewers decode live H.264/HEVC streams into NV12 textures rendered through GPU YUV (`ui.Bitmap.UpdateYUV`), play AAC audio over WASAPI, sync PNG clipboard, and support pointer lock and cross-OS key/IME mapping.
   - Active screen-share viewers and held input control leases mark the host busy and show a native menu bar or Win32 tray indicator (`internal/serverui`).
   - Re-acquiring control from the same paired client device (`subj.key` or `pairedClientID`) supersedes that client's stale lease (`supersedeSameSubjectLeasesLocked`) rather than failing with `control_lease_conflict`, while keeping conflicts enforced across distinct devices; video viewers wait for a decoded frame (`hasVisualFrameReady`) before showing emerald `In control` chrome.
   - **Startup auto-selection (`RemoteDesktopModeAuto`)**: Default host mode connects via Kong Server with zero probe overhead when no Apple Screen Sharing sign-in is saved. With a saved sign-in it opens Apple Screen Sharing directly (no separate RFB probe) and falls back to Kong Server when Screen Sharing is off, unreachable, or rejects the sign-in (a rejected Keychain password is deleted).
   - **Apple Screen Sharing through the Mac's Kong**: For a host with Kong, the RFB session runs inside a stream on the device link to that Mac (`/api/appleshare/relay`, `appleshare.ServeRelay`, admitted callers that may manage the device). That Kong dials its own Screen Sharing from `127.0.0.1` to its LAN address and binds `127.0.0.1:5900/5901`, because macOS sends High Performance media to the TCP peer on those fixed UDP ports; media datagrams travel back in the same stream. High Performance therefore works for viewers whose network drops unsolicited UDP (userspace tailnet clients, NAT). Direct TCP to the derived address is used only for Macs without Kong or when their Kong cannot be reached (`ErrRelayUnavailable`). Screen Sharing still checks the Mac's own macOS sign-in.
   - **Standard-mode pacing**: macOS serves one `FramebufferUpdateRequest` at a time and pushes nothing by itself without High Performance, so the client sends the next request before decoding the current update. When a new virtual display arrives as an all-black picture, the client resends `SetDisplayConfiguration` (up to 3 times, 2.5 s apart, only after a black update arrived); a full update request does not recover it.
3. **One app per computer (macOS)**:
   - A computer opens as an app of its own, with its own window, Dock icon and Cmd+Tab entry; any number stay connected. It is in one place at a time: its app, or the side panel. Moving it back to the main window is remembered for that computer (`RemoteDesktop.PanelHosts`), popping it out forgets that, and each move reconnects.
   - A screen app is the same executable run with `--screen-app`, so signature, permissions and keychain are shared. The main app sends it settings, computers and where its link to each computer stands over the screen app's stdin/stdout; the screen app quits when that closes. Like the main app, it reaches the computer through this Mac's server as a node client, so the pair still has one link. Pairing tokens, host and viewer options, snapshots and diagnostics go back to the main app to be saved or shown there.
   - Each screen app has its own data directory, for its window position. Its Dock name comes from a private LaunchServices call; where that fails it stays "Kong" under a distinct icon.
4. **Uninterrupted Lock-Screen & Wake Access**:
   - Host lock state and macOS Secure Event Input report passively in `RemoteHostStatus` (`screen_locked`, `secure_input`); locking the macOS screen never terminates an active paired stream.

## 3. Hard Invariants & Non-Goals

- **Formal Developer ID signing required on macOS**: Every macOS host/client build and isolated E2E test bundle uses a real `Developer ID Application` identity (`TeamIdentifier` intact) for TCC attribution and `NSGlassEffectView`; Windows native DLLs (`Winhost.dll`, `Mfdec.dll`) link only Windows inbox DLLs.
- **Zero capture or timer work at rest**: When `len(sessions) == 0 && len(leases) == 0`, capture encoders, virtual displays, and state broadcasts stay completely idle; releasing control or stopping sharing immediately releases all held keys and mouse buttons.
