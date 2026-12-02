# Mobile & iPad Native Experience

- **Status**: Active
- **Domain**: iOS, iPadOS, and phone-width adaptive shell, GPU Liquid Glass, 3-tab home dock, split-to-mobile continuity, flow-preserving remote control, Cupertino sheet underlay, offline outbox, background keep-alive, voice, and Live Activities

## 1. Code Ownership

- **Mobile Shell Contracts & Cupertino Sheets**: [mobile_shell.go](../../internal/ui/kit/mobile_shell.go), [sheets.go](../../internal/ui/kit/sheets.go), [icons_mobile.go](../../internal/ui/kit/icons_mobile.go)
- **Phone Home Dock, Thread Chrome & Split Continuity**: [controller.go](../../internal/ui/workspace/controller.go), [mobile_host.go](../../mobile_host.go), `internal/ui/workspace/`
- **Flow-Preserving Remote Control**: [app_mode.go](../../internal/ui/remotedesktop/app_mode.go), `internal/ui/remotedesktop/`
- **Phone Appearance Swatch Grid**: [mobile_appearance_cards.go](../../internal/ui/settings/mobile_appearance_cards.go), [general_appearance.go](../../internal/ui/settings/general_appearance.go)
- **Morphing Composer, Outbox & Diff Review**: [mobile_composer_morph.go](../../internal/ui/chat/mobile_composer_morph.go), [outbox](../../internal/ui/chat/outbox/controller.go), [review_comments.go](../../internal/ui/chat/gitpanel/review_comments.go)
- **Background Keep-Alive, Voice & Live Activities**: [mobilekeepalive.go](../../internal/mobilekeepalive/mobilekeepalive.go), [keepalive.go](../../internal/client/mobile/keepalive.go), `internal/liveactivity`, [liveactivity_push.go](../../internal/kongd/liveactivity_push.go), [live_activity.go](../../internal/client/mobile/live_activity.go), `internal/mobilevoice`, [recorder_ios.go](../../internal/client/voice/recorder_ios.go)

## 2. Architecture & State Boundaries

1. **iOS 26 3-Tab Liquid Glass Bottom Dock & Floating Task Orb**:
   - Phone roots present three top-level tabs inside a floating Liquid Glass dock (`PhoneRootTab` in [mobile_shell.go](../../internal/ui/kit/mobile_shell.go)): `动态` (Pulse: cross-device pending confirmations and live running turns), `会话` (Sessions: `All / Running / Confirm / Settled` filter pills, search, and momentum-gated horizontal swipe actions), and `设备` (Nodes: local and paired mesh hosts with App Mode / Full Desktop launch and QR pairing), paired with a detached `+` Floating Task Orb for launching cross-device sessions with project, host, worktree, and engine selection.
   - Roots default to `会话` when pending confirmations equal zero and auto-seed onto `动态` when approvals await user action (`PhoneShellState` in [controller.go](../../internal/ui/workspace/controller.go)).
2. **Thread Navigation Bar & Unified 4-Segment Workspace Sheet**:
   - Active phone threads replace separate floating chrome with a single top navigation bar carrying back navigation, host/branch status, split-overview access, and a `工作区` (`Workspace`) pill.
   - Tapping the workspace pill opens `PhoneModalWorkspace`, a unified bottom sheet switching across four segments (`PhoneWorkspaceSheetTab`): `变更` (Diff review with inline comments), `终端` (Terminal), `文件` (Files), and `闪念` (Sidechat with in-place promotion to a standalone top-level session).
3. **PC Split-to-Mobile Continuity**:
   - When the active desktop `WorkspaceLayout` holds multiple panes, phone view surfaces a synced split-pane rail above chat, a proportional 2D split topology overview sheet (`PhoneModalSplitOverview`) to focus any desktop pane directly, and a draggable top/bottom companion split (`MobileVerticalSplitKind`) pinning Terminal, Diff, or live Remote Desktop above chat.
4. **Flow-Preserving Remote Control**:
   - Remote desktop sessions keep an in-thread draggable floating PiP monitor (`MobileResidentRDInfo`), display an agent-replied floating return pill (`ActiveSessionReplyNotice` in [mobile_host.go](../../mobile_host.go)) to shrink back to PiP and return to chat, and attach live window/screen snapshots to the active chat composer in one tap (`SendSnapshotToActiveSession`).
5. **Cupertino `0.945` Sheet Scale-Back Underlay & 2×2 Theme Swatch Grid**:
   - Bottom sheets (`PhonePopoverOrSheet` in [sheets.go](../../internal/ui/kit/sheets.go)) publish normalized open progress (`SetPhoneModalUnderlayProgress`) keyed per sheet onto the window root while shown and clear it immediately on close or dismiss; underlying phone views read `MaxPhoneModalUnderlayProgress` and apply `ApplyCupertinoUnderlayTransform` (`0.945` scale, `-6pt` vertical lift, `18pt` corner radius, skipped when motion is `Off` or Reduce Motion is active).
   - At phone width (`PhoneLayout` or `UsableW < 600pt`), Appearance Settings keeps the `Auto / Light / Dark` selector compact and presents a 2×2 `Signature Themes` live swatch grid (`starlight-mist`, `obsidian-dusk`, `warm-clay` / `warm-clay-light`, `deep-signal` with sorted light/dark fallback) before a collapsible `All Themes` horizontal strip.
6. **GPU Liquid Glass, Offline Outbox, Keep-Alive, Voice & Live Activities**:
   - On iOS/iPadOS (`Vibrancy() == false`), chrome and floating clusters render through MyGo `plugins/glass` while following [DESIGN.md](../../DESIGN.md) theme palettes and `Off` / Reduce Motion rules. Resizing preserves the active conversation and draft without changing the selected server or store.
   - The mobile composer rests as a compact `44pt` reading capsule and expands on focus ([mobile_composer_morph.go](../../internal/ui/chat/mobile_composer_morph.go)). Offline or mid-handoff prompts enter [outbox](../../internal/ui/chat/outbox/controller.go) for optimistic display, edit/cancel, and idempotent drain on `GatewayClient` reconnect (`reconnect_token`).
   - `internal/mobilekeepalive` acquires OS background assertions and mix-with-others silent audio only while `ActiveConnections > 0`, and iOS Live Activities mirror active turn progress and pending confirmations with `kong://` deep-link return.

## 3. Hard Invariants & Non-Goals

- **Paired macOS + iOS release discipline**: Every Kong release ships macOS and iOS TestFlight builds together via `./script/publish-release.sh --publish`.
- **No mobile-only business state fork**: Mobile shares the same `GatewayClient`, session reducer, `WorkspaceLayout`, and node settings surface as desktop.
- **No scattered modal bools or stale underlay progress**: Root underlay progress clears whenever `!st.shown`, on desktop resize, or on dismiss, and motion-disabled contexts never scale underlying surfaces.
