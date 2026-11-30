# Mobile & iPad Native Experience

- **Status**: Active
- **Domain**: iOS and iPadOS adaptive layout, GPU glass materials, offline outbox, background keep-alive, voice, and Live Activities

## 1. Code Ownership

- **Background Keep-Alive & Audio Session**: [mobilekeepalive.go](../../internal/mobilekeepalive/mobilekeepalive.go), [keepalive.go](../../internal/client/mobile/keepalive.go)
- **Live Activities & Push Updates**: `internal/liveactivity`, [liveactivity_push.go](../../internal/kongd/liveactivity_push.go), [live_activity.go](../../internal/client/mobile/live_activity.go)
- **Native Voice Input**: `internal/mobilevoice`, [recorder_ios.go](../../internal/client/voice/recorder_ios.go)
- **Mobile Layout, Outbox & Diff Review**: `mobile_*.go`, [outbox](../../internal/ui/chat/outbox/controller.go), [review_comments.go](../../internal/ui/chat/gitpanel/review_comments.go)

## 2. Architecture & State Boundaries

1. **GPU Liquid Glass & Touch-First Ergonomics**:
   - On iOS/iPadOS (`Vibrancy() == false`), chrome and floating clusters render through MyGo's GPU `plugins/glass` (`Glass`, `Group`, `ScrollEdge`, `Blur`) while following [DESIGN.md](../../DESIGN.md) theme palettes and `Off` / Reduce Motion rules.
   - Phone-width workspaces on every platform use the same full-page session list, thread navigation, touch-sized controls and bottom sheets. A mouse click or drag operates those controls; right-click opens the same sheet as a long press. Resizing keeps the current conversation and draft. Intermediate widths can use a sidebar drawer.
   - Window controls, permissions, software keyboards and device services still belong to the host OS. Changing window width never changes which server or store the app uses.
   - The mobile composer rests as a compact `44pt` reading capsule and morphs into the full multi-row input bay on focus; session rows support momentum-gated horizontal swipe actions (archive/settle/delete).
2. **Durable Offline Outbox & Fast Reconnect**:
   - Prompts submitted while offline or mid-handoff enter a client outbox with optimistic timeline display, edit/cancel support, and idempotent drain upon `GatewayClient` reconnect (`reconnect_token` fast resume).
   - Mobile Git diff views (`git_changes_pane.go`, [review_comments.go](../../internal/ui/chat/gitpanel/review_comments.go)) support line/range inline review comments sent directly back to the active session.
3. **Scoped Keep-Alive, Voice & Live Activities**:
   - `internal/mobilekeepalive` activates OS background assertions and mix-with-others silent audio **only** while `ActiveConnections > 0`, releasing audio immediately when disconnected or disabled.
   - iOS Live Activities surface active turn progress and pending approval prompts on the Lock Screen / Dynamic Island with `kong://` deep-link return.

## 3. Hard Invariants & Non-Goals

- **Paired macOS + iOS release discipline**: Every Kong release ships macOS and iOS TestFlight builds together via `./script/publish-release.sh --publish`.
- **No mobile-only business state fork**: Mobile shares the same `GatewayClient`, session reducer, and node settings surface as desktop.
