# Mobile & iPad Native Experience

- **Status**: Active
- **Domain**: iOS, iPadOS, and phone-width adaptive shell, GPU Liquid Glass, 3-tab home dock, full-screen thread workspace, flow-preserving remote control, Cupertino sheet underlay, offline outbox, background keep-alive, voice, and Live Activities

## 1. Code Ownership

- **Mobile Shell Contracts & Cupertino Sheets**: [mobile_shell.go](../../internal/ui/kit/mobile_shell.go), [sheets.go](../../internal/ui/kit/sheets.go), [icons_mobile.go](../../internal/ui/kit/icons_mobile.go)
- **Phone Home Dock, Thread Chrome & Full-Screen Workspace**: [controller.go](../../internal/ui/workspace/controller.go), [phone_workspace_page_ui.go](../../internal/ui/workspace/phone_workspace_page_ui.go), [mobile_host.go](../../mobile_host.go), `internal/ui/workspace/`
- **Flow-Preserving Remote Control**: [app_mode.go](../../internal/ui/remotedesktop/app_mode.go), `internal/ui/remotedesktop/`
- **Phone Appearance Swatch Grid**: [mobile_appearance_cards.go](../../internal/ui/settings/mobile_appearance_cards.go), [general_appearance.go](../../internal/ui/settings/general_appearance.go)
- **Morphing Composer, Outbox & Diff Review**: [mobile_composer_morph.go](../../internal/ui/chat/mobile_composer_morph.go), [outbox](../../internal/ui/chat/outbox/controller.go), [review_comments.go](../../internal/ui/chat/gitpanel/review_comments.go)
- **Background Keep-Alive, Voice & Live Activities**: [mobilekeepalive.go](../../internal/mobilekeepalive/mobilekeepalive.go), [keepalive.go](../../internal/client/mobile/keepalive.go), `internal/liveactivity`, [liveactivity_push.go](../../internal/kongd/liveactivity_push.go), [live_activity.go](../../internal/client/mobile/live_activity.go), `internal/mobilevoice`, [recorder_ios.go](../../internal/client/voice/recorder_ios.go)

## 2. Architecture & State Boundaries

1. **iOS 26 3-Tab Liquid Glass Bottom Dock & Floating Task Orb**:
   - Phone roots present three top-level tabs inside a floating Liquid Glass dock (`PhoneRootTab` in [mobile_shell.go](../../internal/ui/kit/mobile_shell.go)): `动态` (Pulse: cross-device pending confirmations and live running turns), `会话` (Sessions: `All / Running / Confirm / Settled` filter pills, search, and momentum-gated horizontal swipe actions), and `设备` (Nodes: local and paired mesh hosts with App Mode / Full Desktop launch and QR pairing), paired with a detached `+` Floating Task Orb as the single home-level entrypoint for launching cross-device sessions with project, host, worktree, and engine selection.
   - Both `动态` (Pulse) and `会话` (Sessions) headers expose theme toggle and Settings controls so top-bar utilities remain consistent without duplicating New Chat buttons. Roots default to `会话` when pending confirmations equal zero and auto-seed onto `动态` when approvals await user action (`PhoneShellState` in [controller.go](../../internal/ui/workspace/controller.go)).
2. **Thread Navigation Bar & Full-Screen Workspace Page**:
   - Active phone threads replace separate floating chrome with a single top navigation bar carrying back navigation, a clickable title pill opening `ThreadDetails` (`phone_thread_nav_ui.go`), host/branch status, mobile-scoped overflow actions (`ThreadDetails`, New side chat, Pin/Unpin, Rename, Regenerate title, Force refresh, Copy session ID, Archive, Quick Switcher), and a `工作区` (`Workspace`) pill showing the actual open workspace tab count (`Workspace` at 0 open tabs, `Workspace · N` when N tabs are open).
   - Bound phone threads omit duplicate folder/branch pills from the bottom composer metadata strip ([composer_meta_ui.go](../../internal/ui/chat/composer_meta_ui.go)), while `New Session` resolves remote Mac host labels (`HideLocalDevice`) via [device_placement.go](../../internal/ui/kit/device_placement.go) and hides `SideOrb` on empty 0-message threads and empty side chats.
   - Tapping the workspace pill pushes a standalone full-screen Workspace page backed directly by the chat's owned `BlockKindRightPanel` ([phone_workspace_page_ui.go](../../internal/ui/workspace/phone_workspace_page_ui.go), [right_panel_body_ui.go](../../internal/ui/workspace/right_panel_body_ui.go)), clearing Home Indicator safe areas (`ThreadBotPad = vp.HWBottom`), binding Browser tabs to the session's `ServerID`/`AnchorBlockID`, and hosting the mobile embedded Remote Desktop stage ([mobile_embedded_stage.go](../../internal/ui/remotedesktop/mobile_embedded_stage.go)).
   - The Workspace Launcher and `+` Add Surface sheet display contextual Diff/PR count badges, open indicators/counts for all surface kinds, and a `Reopen Closed Tab` action; the scrollable tab strip draws horizontal edge fade gradients and keeps `Open a surface` interactive via `DragHeaderHeight`.
   - `New Task` collapses its project picker behind a compact toggle card so host/worktree/engine options stay reachable above the fold ([phone_new_task_sheet_ui.go](../../internal/ui/workspace/phone_new_task_sheet_ui.go)).
3. **Flow-Preserving Remote Control**:
   - Remote desktop sessions keep an in-thread draggable floating PiP monitor (`MobileResidentRDInfo`), display an agent-replied floating return pill (`ActiveSessionReplyNotice` in [mobile_host.go](../../mobile_host.go)) to shrink back to PiP and return to chat, and attach live window/screen snapshots to the active chat composer in one tap (`SendSnapshotToActiveSession`).
4. **ProMotion 60–120Hz Pacing, Cached Underlays, Drag Guards & Model Picker Virtualization**:
   - `CADisableMinimumFrameDurationOnPhone` is enabled in `App/Info.plist` and `mygo.json`; pulse/matrix spinners and the effort slider use `After` timers or frame callbacks without lowering window refresh caps (`AnimationFrameRate`).
   - Bottom sheets (`PhonePopoverOrSheet` in [sheets.go](../../internal/ui/kit/sheets.go)) render solid opaque backgrounds and publish modal progress across two render passes (`BeginPhoneModalUnderlayFrame` / `SetPhoneOverlayUnderlayProgress`) so underlying phone and overlay surfaces keep `.Cache()` active while settled (`ApplyCupertinoUnderlayTransform`, skipped when motion is `Off` or Reduce Motion is active).
   - Scrollable bottom sheets set `DragHeaderHeight` ([adaptive_dialog_opts.go](../../internal/ui/kit/adaptive_dialog_opts.go)) so vertical drags inside child lists scroll naturally instead of dragging the sheet; Model Picker (`model_picker_sheet_ui.go`) memoizes filtered candidates and virtualizes rows with `RenderVirtualChunks`.
   - At phone width (`PhoneLayout` or `UsableW < 600pt`), Appearance Settings keeps the `Auto / Light / Dark` selector compact and presents a 2×2 `Signature Themes` live swatch grid (`starlight-mist`, `obsidian-dusk`, `warm-clay` / `warm-clay-light`, `deep-signal` with sorted light/dark fallback) before a collapsible `All Themes` horizontal strip.
5. **GPU Liquid Glass, Offline Outbox, Keep-Alive, Voice & Live Activities**:
   - On iOS/iPadOS (`Vibrancy() == false`), chrome and floating clusters render through MyGo `plugins/glass` while following [DESIGN.md](../../DESIGN.md) theme palettes and `Off` / Reduce Motion rules. Resizing preserves the active conversation and draft without changing the selected server or store.
   - The mobile composer rests as a compact `44pt` reading capsule and expands on focus ([mobile_composer_morph.go](../../internal/ui/chat/mobile_composer_morph.go)). Offline or mid-handoff prompts enter [outbox](../../internal/ui/chat/outbox/controller.go) for optimistic display, edit/cancel, and idempotent drain on `GatewayClient` reconnect (`reconnect_token`).
   - `internal/mobilekeepalive` acquires OS background assertions and mix-with-others silent audio only while `ActiveConnections > 0`, and iOS Live Activities mirror active turn progress and pending confirmations with `kong://` deep-link return.

## 3. Hard Invariants & Non-Goals

- **Paired macOS + iOS release discipline**: Every Kong release ships macOS and iOS TestFlight builds together via `./script/publish-release.sh --publish`.
- **No mobile-only business state fork**: Mobile shares the same `GatewayClient`, session reducer, `WorkspaceLayout`, and node settings surface as desktop.
- **No scattered modal bools or stale underlay progress**: Root underlay progress clears whenever `!st.shown`, on desktop resize, or on dismiss, and motion-disabled contexts never scale underlying surfaces.
