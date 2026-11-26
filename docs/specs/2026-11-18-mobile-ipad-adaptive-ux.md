# L3 Engineering and Interaction Specification: Kong Mobile and iPad Adaptive Interface Rebuild

- **Status**: Superseded by [mobile-experience.md](mobile-experience.md) (opaque mobile surfaces and multi-row docked composer replaced by Liquid Glass and morphing compact capsule)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-18
- **Related documents**: [AGENTS.md](../../AGENTS.md) · [DESIGN.md](../../DESIGN.md)

---

## 1. Why (Root Causes and Constraints)

Kong's current mobile and iPad adaptation reuses the desktop tiled split-view and fixed pixel overlay model. That causes five structural failures on phones, iPad split view, and external keyboard setups:

1. **Single width breakpoint plus pointer jitter**: [responsive.go](../../responsive.go) checks horizontal width only and ignores viewport height, so a landscape phone at `844×390` is treated as a non-phone interface. The `760–860pt` range flips back and forth as `PointerCoarse` and `PointerFine` change, so an `820pt` iPad in portrait with a Magic Keyboard repeatedly opens and hides the sidebar and clears the chat height cache.
2. **Mixed coordinate systems for the software keyboard and safe area**: on MyGo mobile, `SafeArea().Bottom` includes both the hardware bottom bar and the software keyboard. `DialogBase`, `PopoverBase`, and `ToastViewportBase` and the composer bay using `Absolute().Bottom(0)` do not distinguish the hardware bar from the keyboard, so forms are covered, the `chat-scroll` height is subtracted twice, notifications sit under the Dynamic Island, and the "quote selection" button covers the send key.
3. **Gray-band gaps on platforms without vibrancy**: `Vibrancy() == false` on mobile, so the default Glass style falls back to the desktop unit-test colors `#36383c` and `#b4b6be`, keeps a transparent sidebar, and leaves gray seams at the status bar and bottom bar.
4. **Desktop onboarding and desktop splits leak into mobile**: first launch still reserves `92pt` for traffic lights and probes the local `Codex CLI`. The screensaver exits only with Esc. Below `<960pt`, opening a file preview or terminal forces a narrow `200pt` strip. `Selectable` chat and diff views mount `ContextMenu`, which steals touch long-press selection.
5. **No cross-platform testability**: critical branches depend directly on the compile-time constant `platformDesktop`, so macOS headless tests and VM verification cannot cover mobile and touch behavior.

### Core Constraints

- **Zero idle resource cost**: every transition and spring must stop calling `AnimationFrame()` when it settles. The resting state keeps 0 timers and 0 background redraws. With `Animation Style: Off` or Reduce Motion, changes land immediately or use a microsecond fade.
- **Follow the `TrackScroll` rules**: when the software keyboard moves, the composer only adjusts its bottom anchor. Never force-write `ScrollState.Y` while the user is scrolling or momentum is active.
- **Keep timeline order and localization in sync**: reasoning and tool steps remain interleaved in execution order. Every new string is added to both `locales/en.json` and `locales/zh-Hans.json` and passes `go tool mygo generate .`, `go tool mygo i18n check .`, and the plain-language scan.
- **Do not modify `internal/kongd/*` owned by concurrent sessions**: this change is limited to the UI and interaction layers.

---

## 2. Viewport Matrix and Core Design

### 2.1 Two-Axis Classes and IME Separation (`ViewportProfile`)

Compute an independent viewport profile every frame from `c.Size()` and `c.SafeArea()`:

- **`hwBottom`**: only record the hardware bottom safe area when `safeBottom < 120pt` (MyGo `keyboardAtLeast`). When `safeBottom >= 120pt`, set `KeyboardOpen = true` and `IMEHeight = safeBottom - hwBottom`.
- **`UsableW` / `UsableH`**: net size after removing `safeLeft`/`safeRight` and `safeTop`/`hwBottom`. The software keyboard does not change these, so opening the keyboard never changes the screen class.
- **`WidthClass`**: `Compact (< 600pt)`, `Medium (600–960pt)`, `Expanded (>= 960pt)`. In true desktop mouse mode, keep the `760pt` sidebar docking threshold for narrow desktop windows.
- **`HeightClass`**: `Short (< 480pt)`, `Regular (>= 480pt)`.

### 2.2 Spatial Navigation and Secondary Panels

- **`Compact` / `Short`**: a single-pane page stack with edge-tracking swipe from the left edge. A secondary panel swipes right to return to the main session, and the main session root swipes right to reveal the left drawer. A multi-detent draggable sheet closes from the bottom. The header provides a lightweight panel-switch pill that changes panels in one tap.
- **`Medium` (iPad portrait and `1/2` split view)**: an overlay left drawer (`300pt`), a full-width main conversation canvas, and a right slide-in inspector (`min(480pt, 62% usableW)`). Tapping the dimmed area or the back button returns to the conversation, and a one-tap full-screen expansion is available.
- **`Expanded` (iPad landscape and desktop)**: a persistent draggable divider (`.Draggable` tracks the pointer directly) with golden-ratio tiled panes.

### 2.3 Thumb-Zone Composer and Unified Overlay Rules

- **Bottom-anchored vertical Flex composer**: on mobile and viewports below `<960pt`, the composer is a sibling below the chat stream rather than an `Absolute` overlay, so it naturally sits on top of the software keyboard. It includes a `[+]` quick menu with `@`, `$`, and `/` entries, a single-row horizontally scrollable control pill bar, a context ring, and a `[⌄ Hide keyboard]` button.
- **Model and reasoning effort sheet on one screen**: on phones, the four-stop reasoning slider and the searchable model list merge into one draggable `AdaptiveSheet`. The desktop popover gains a `< Back` button at the top left of the model list.
- **Unified `AdaptiveDialog` and alert safe areas**: every dialog, quick-command panel, and pill notification respects `SafeArea` and the remaining keyboard height. Forms scroll and buttons stay above the keyboard. Touch long-press text selection is preserved, while message and diff actions move to explicit action buttons or action sheets.
- **Mobile first pairing, screensaver, and settings**: onboarding removes the `92pt` offset, lays step 2 out as a 2×2 grid on narrow screens, and adds a scan, paste-link, or manual remote-host wizard at step 3 (rendering the global pairing dialog during onboarding). The screensaver gains a touch exit button at the top right and swipe-up exit. Phone settings become a full-screen single-header push stack that filters out desktop-only options. The mobile terminal focuses on tap, defaults to 80 columns with bidirectional scrolling, and shows a shortcut key bar above the keyboard.

---

## 3. Intention Groups (G1–G6)

1. **`G1 [Viewport and material foundations]`**: `ViewportProfile`, `hwBottom`/`IMEHeight` separation, a testable `isDesktopPlatform()` abstraction, solid canvas on platforms without vibrancy, and merged top and bottom safe areas.
2. **`G2 [Adaptive overlays and spatial navigation]`**: unified `AdaptiveSheet` and `AdaptiveDialog` wrappers, notification and pill safe-area avoidance, separated touch and trackpad gestures, the `<960pt` single stack, and the iPad right slide-in inspector.
3. **`G3 [Core chat and thumb composer]`**: vertical Flex bottom-anchored composer, `[+]` entry and single-row control bar, same-screen model and reasoning sheet, selection-quote avoidance and keyboard input protection, and long-press selection conflict removal.
4. **`G4 [First-pair onboarding and screensaver unlock]`**: remote pairing at onboarding step 3 on mobile, dialogs rendered during onboarding, vertical cards for empty hosts, touch exit and safe-area adaptation for the screensaver.
5. **`G5 [Inspector and mobile settings]`**: truncated file-preview header titles with an overflow gesture menu, one-sided directory-tree indentation fix, image lightbox zoom pull-down, and full-screen single-header stack settings with desktop-item filtering on phones.
6. **`G6 [Mobile terminal and voice]`**: 80-column bidirectional terminal, tap-to-focus and shortcut extension bar, and microphone show/hide control on unsupported platforms.
