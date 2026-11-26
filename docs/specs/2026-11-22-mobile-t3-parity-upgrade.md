# L3 Engineering & Interaction Specification: Kong Mobile Experience Upgrade (T3 Parity + iOS Native Polish)

- **Status**: Superseded by [mobile-experience.md](mobile-experience.md) (historical implementation record)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-22
- **Related documents**: [AGENTS.md](../../AGENTS.md) · [DESIGN.md](../../DESIGN.md) · [2026-11-18-mobile-ipad-adaptive-ux.md](2026-11-18-mobile-ipad-adaptive-ux.md)

---

## 1. Why (Motivation & Problem)

Kong's mobile (iOS / iPadOS) client already holds strong structural differentiators—persistent background keep-alive (`internal/mobilekeepalive`), multi-engine P2P / iCloud Mesh direct networking, embedded Remote Desktop, broad file preview types, and deterministic 60fps `ui.Tester` coverage. However, a deep source comparison against T3 Code Mobile (`apps/mobile`) exposes concrete experience gaps across four areas:

1. **Surface Material & Visual Depth**: On mobile (`Vibrancy() == false`), Kong falls back to flat opaque surfaces rather than using MyGo's GPU `plugins/glass` (`Glass`, `Group`, `ScrollEdge`, `Blur`) already linked into the repo.
2. **Mobile-First Ergonomics & Motion**:
   - The mobile composer remains a permanently multi-row docked block instead of morphing smoothly from a compact reading pill into an expanded input bay, and floating status / jump-to-latest controls do not merge as a single liquid glass cluster.
   - Session list rows lack iOS Mail-style swipe actions (archive/settle/delete + smooth collapse) with vertical scroll-momentum gating.
   - Streaming replies lack subtle throttled haptic texture, and expanding/collapsing historical thought/tool cards in long chats can shift reading position.
3. **Offline Reliability & Mobile Code Review**:
   - Sending while offline or mid-reconnect lacks a durable client-side outbox with optimistic display, pending edit/cancel, and idempotent drain on `onMobileConnectionWake`.
   - `git_changes_pane.go` lets users inspect diffs but lacks line/range inline review annotations that feed back into the active agent session.
4. **iOS Native Reach & Input**:
   - Voice input is stubbed out on iOS (`agent_voice_other.go` returns `agentVoiceSupported() == false`) despite `agent_multimodal_audio.go` and `NSMicrophoneUsageDescription` already being wired.
   - Kong lacks iOS Live Activities (Dynamic Island / Lock Screen real-time run & approval visibility with `kong://` deep-link return).

### Confirmed Product Decisions
- **G7 (iOS Voice)**: Support both **on-device speech-to-text dictation into the composer draft** (Apple `SFSpeechRecognizer`, zero external API key required) AND **recording voice note WAV attachments** (reusing `agent_multimodal_audio.go` and `AVAudioSession` coexistence with `Mobilekeepalive`).
- **G8 (iOS Live Activities)**: v1 updates ActivityKit locally in real time via Kong's existing persistent iOS background keep-alive runtime (zero external push server required), while exposing a clean push-token registration hook for future APNs push-to-update.

---

## 2. Intention Groups (`G1`–`G8`)

### Wave 1 — Pure Go/MyGo Material, Ergonomics, Gestures & Motion

1. **`G1 [Material Layer: Enable MyGo Liquid Glass & ScrollEdge on Mobile Chrome]`**
   - **Scope**: Adopt `github.com/egoist/mygo/plugins/glass` (`glass.Glass`, `glass.ScrollEdge`, `glass.Blur`) for mobile floating chrome (header scroll-edge transition, bottom sheet crowns, floating pills/FABs/overlays) when `material == Glass` and `!ReduceTransparency`. Verify iOS Metal shader compilation path in `mygo-kong`.
   - **Invariant**: With `ReduceTransparency` enabled or `Classic` material selected, all mobile chrome renders identical opaque surfaces + `drawSheetCrystalRim` with zero gray seams, zero idle redraws, and zero macOS desktop regressions.

2. **`G2 [Composer & Floating Control: Compact-to-Expanded Morph + Merged Glass Status Capsule]`**
   - **Scope**: On phone viewports (`DockedComposer && IsCompactOrShort()`), render the resting empty/single-line composer as a sleek compact glass capsule (`44pt` row) that smoothly morphs (`220ms`) into the full multi-row composer + control strip on focus, multi-line input, or attachments. Unify the floating working status (running/stop/queue/subagents/pending ops) and "Jump to latest" button above the composer via `glass.NewGroup` so they visually merge/separate cleanly.
   - **Invariant**: Strict `TrackScroll` compliance (never write `ScrollState.Y` during user scroll or momentum); citation pill and primary Send action remain non-overlapping above IME (`safeBottom >= 120pt`); `Animation Style: Off` and `ReduceMotion` settle in 1 frame with 0 idle timers.

3. **`G3 [Session List Gestures: Swipe Actions with Scroll-Momentum Gate & Row Collapse]`**
   - **Scope**: Add left-swipe actions (Settle/Archive, Delete) to phone Session List rows (`renderAgentSessionRow` in `agent_ui.go`) with haptic threshold confirmation, full-swipe commit, animated slide-out + sibling collapse, and a vertical scroll-momentum gate preventing accidental horizontal activation while flinging the list.
   - **Invariant**: At most one row open at a time; fast vertical/diagonal thumb scrolling never triggers row swipe; 36pt left-edge swipe-back navigation has zero conflict; desktop hover preview and quick actions remain unchanged.

4. **`G4 [Reading & Tactile Polish: Streaming Haptic Texture + Disclosure Scroll Anchor]`**
   - **Scope**:
     - Add throttled (`320ms`) `mygo.Haptics.Selection()` ticks on newly arrived streaming assistant text deltas in the actively visible mobile session, controlled by a new preference (`Preferences.Interface.StreamHaptics`, default `true` on touch, persisted backward-compatibly). Silent when opening an already-streaming thread until new deltas arrive.
     - Preserve the clicked row's viewport anchor Y when expanding/collapsing historical thought/tool disclosure cards in `agent_ui.go`, without interrupting active bottom auto-follow during live streaming.
   - **Invariant**: Zero haptics when window hidden, session inactive, or setting off; zero scroll jumps when toggling historical disclosures; zero interference with `TrackScroll` momentum.

### Wave 2 — Offline Reliability & Mobile Code Review

5. **`G5 [Offline Reliability: Durable Client-Side Outbox with Optimistic Send]`**
   - **Scope**: Introduce a disk-persisted client outbox keyed by `sessionID` (prompt text, attachments/local copies, idempotency token, timestamps) rendered optimistically at the tail of the chat timeline with pending status, edit, and cancel controls. Drain automatically in order on connection recovery and `onMobileConnectionWake` (`mobile_keepalive.go`).
   - **Invariant**: Outbox entries survive app restart; every entry carries a stable client idempotency ID so reconnect retries never duplicate turns; online sends incur zero added latency.

6. **`G6 [Mobile Code Review: Inline Diff Line/Range Annotations]`**
   - **Scope**: Allow tapping a diff line (or selecting a line range) in `git_changes_pane.go` to attach inline review comments stored per workspace/session, displaying a compact review comment tray with one-tap "Send review to Agent" formatting structured file/line/hunk context directly into the active thread composer.
   - **Invariant**: Wide diff horizontal panning and text selection remain unblocked on touch screens; desktop and mobile share the same review comment data model and formatting.

### Wave 3 — iOS Native Capabilities & System Extensions

7. **`G7 [iOS Native Voice: Audio Recording + On-Device Speech Dictation]`**
   - **Scope**: Replace the iOS stub in `agent_voice_other.go` with a dedicated native Swift module (`internal/mobilevoice`, following `mygo-native-modules`) providing:
     - 16kHz PCM16 mono WAV recording + smoothed RMS metering (`agentVoiceRecorder` interface), coordinating `AVAudioSession` (`.playAndRecord`, `.mixWithOthers`) safely with `Mobilekeepalive.swift`.
     - Optional on-device `SFSpeechRecognizer` dictation mode streaming live partial/final transcript directly into the composer draft.
     - Permission checks/requests/Settings guidance strictly via `permissionflow`.
   - **Invariant**: Starting/stopping recording never breaks background keep-alive or Remote Desktop audio; denied Microphone/Speech permissions route cleanly through `permissionflow.Guide`; desktop macOS `agent_voice_darwin.go` remains untouched.

8. **`G8 [iOS Live Activities: Dynamic Island & Lock Screen Real-Time Agent Status]`**
   - **Scope**: Add a native Swift `ActivityKit` controller module (`internal/liveactivity`) plus a WidgetKit Live Activity `.appex` extension wired into `mygo.json` (`ios.extensions`, `NSSupportsLiveActivities: true`) and `ci_scripts/build_ios_app.sh`. Publish dirty-checked aggregated status snapshots (active count, highest-priority attention state: approval/input > failed > running > done, elapsed timer, `kong://` deep link to target session). Expose a push-token callback hook for future APNs push-to-update.
   - **Invariant**: Automatically ends the Live Activity when no active or attention-needing sessions remain (0 stale lock-screen state, 0 idle battery cost); tapping any Dynamic Island / Lock Screen entry routes directly to the target session via existing `kong://` URL scheme handling; graceful no-op on macOS and iOS builds without the extension entitlement.

---

## 3. Impact & Shared Contracts

- **Shared Go files**: `preferences.go` (backward-compatible default fields), `locales/en.json` & `locales/zh-Hans.json` (+ regenerated `locales/catalog_gen.go`), `agent_ui.go`, `agent_client.go`, `agent_composer_smart.go`, `agent_multimodal_audio.go`, `responsive.go`, `gestures_mobile.go`, `git_changes_pane.go`, `mobile_keepalive.go`, `settings.go`.
- **Native / Build files**: `mygo.json`, `internal/mobilevoice/` (new), `internal/liveactivity/` (new), iOS WidgetKit extension source & `ci_scripts/build_ios_app.sh` (G8), plus minimal iOS Metal shader check in `/Users/dev/mygo-kong/plugins/glass` if required by G1.
- **Concurrent Sessions Boundary**: Do not modify unrelated `internal/kongd/*` daemon internals. All new client-side persistence (G5 outbox, G6 review drafts) lives cleanly in client state directories (explicitly isolated in tests via `StateDir`).
- **Rollout & Rollback Order**: Execute strictly `G1 → G2 → G3 → G4 → G5 → G6 → G7 → G8`. Each group must pass its scoped `ui.Tester` / unit verification (`go tool mygo vet .`, `./script/test.sh ...`, and `go tool mygo i18n check .` + `go tool mygo generate .` whenever copy changes) before proceeding. Each group is independently revertible.

---

## 4. Non-Goals & Diff Hygiene

- **Out of scope**: Android-specific UI parity, GitHub/Linear external PR & Issue Tracker API clients, iOS Share Extension & Home Screen Widgets (Home Screen Widgets can later reuse the G8 `.appex` target), desktop macOS layout redesign.
- **Diff Hygiene**: Never mix unrelated refactors or formatting churn into behavior groups; never hand-edit `locales/catalog_gen.go`; keep every new string plain-language and present in both `en.json` and `zh-Hans.json`.

---

## 5. Execution & Review Contract

1. Implement Intention Groups in order (`G1` through `G8`), verifying every group's Invariant and running scoped tests before moving to the next group.
2. Keep each group self-contained and report modified files, verified invariants, and test outputs per group.
3. If implementation uncovers a required change outside Non-Goals or touching an unannounced shared contract (e.g., `mygo-kong` or Xcode signing profiles), surface it explicitly before expanding scope.
