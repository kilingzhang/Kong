# Kong Development Guidelines

The `.agents/skills` playbooks referenced below are optional local agent
tooling and are not included in a fresh checkout. When one is absent, apply the
hard rules here and in the repository docs; do not block ordinary build or test
work.

## Core Invariants

- **Ultra-low resource footprint**: Kong stays resident and hosts many long-lived coding sessions. Background monitors, governance probes, timers, and UI refresh loops must be event-driven and converge incrementally. When targets are idle or windows are hidden, drop to 0 subprocess spawns, 0 no-op IPC pushes, and 0 background redraws.
- **No serial subprocesses in loops**: never invoke `ps`, `git`, or other external commands serially inside loops. Batch into one sample pass, cache lifecycle-invariant process/repo metadata, and evict on exit.
- **Dirty-check before broadcast or redraw**: compare state before emitting IPC events or invalidating UI; do not broadcast or redraw when no visible value or state changed.
- **Streaming auto-follow scroll (`TrackScroll`)**: never write `ScrollState.Y` unconditionally every frame or while `scroll.Scrolling()` is active; that cancels mouse-wheel glides and trackpad momentum. Auto-follow must pin only when `Y >= MaxY` within tolerance and not actively scrolling. Every new or modified auto-following `TrackScroll` container needs `ui.Tester` regression tests and Stage 2 checks across mouse wheel, small-step trackpad swipes, and scrollbar drag, covering both unpinning away from bottom and scrolling back to bottom.
- **Chronological thinking and tool interleaving**: every timeline surface (main chat, session detail, previews, galleries) renders reasoning (`thought`) and tool steps in exact chronological execution order. Never hoist or merge multiple thinking segments into one block above tool calls. Render single-call tool steps directly as a tool card without an extra group summary header, and preserve per-step collapse state independently.
- **Concurrent sessions**: multiple agent sessions may edit this repository concurrently without `git worktree` isolation. Re-read target files and confirm paths immediately before editing. If a file is unexpectedly missing or externally modified, search by symbol or identifier instead of recreating the old path. Check `ps` before builds or installing `/Applications/Kong.app`.

## Required Verification

Verification is scoped to the change. Run the smallest check that would fail if the change were wrong, and reuse a passing result while the code, configuration, and conditions are unchanged.

- **Go change**: `go tool mygo vet .` plus the affected packages, for example `./script/test.sh ./internal/kongd`. Root-package changes use `./script/test.sh .`.
- **UI change**: run only the affected `ui.Tester` test (`-run '<FocusedTestRegex>'`, never `go test ./...`); generate `KONG_RENDER_DIR` PNG snapshots only when visual layout, styling, icons, or theme rendering changed. Run Stage 2 `cua-pool` (diff-only, never re-running already-verified flows) only when the change touches native/WindowServer/scroll-physics/animation/WebView/PTY behavior not covered by headless tests. Skip Stage 2 for small UI tweaks already covered by Stage 1.
- **Localization or user-facing copy change**: `go tool mygo i18n check .` and `go tool mygo generate .` in addition to the above.
- **Release**: `./script/publish-release.sh --publish` runs the full suite before building a paired release. For manual release steps or tagging, run `./script/test.sh` first. Release is the only point where the full suite is mandatory.

- **Scrub leaked agent environment variables when needed**: agent shells may export `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, or `CLAUDE_CODE_MODEL_CATALOG`. When running model discovery, provider probing, or live E2E/RPC tests, run under `env -u ANTHROPIC_AUTH_TOKEN -u ANTHROPIC_BASE_URL -u CLAUDE_CODE_MODEL_CATALOG` if inherited values pollute runtime selection; never misdiagnose an agent env leak as a code regression.
- **Isolate Kong server discovery in every test run**: Kong-spawned agent and terminal processes inherit `KONG_SERVER_SOCK`, `KONG_SERVER`, and `KONG_STATE_DIR` pointing at the running daily instance. Clear these variables, pass an explicit isolated `StateDir`, and never create projects, sessions, or Codex threads in the user's real store.
- **Keep real Claude Code out of tests**: Use Codex for live provider tests. Use temporary fake executables or injected responses for Claude-specific tests, including version, capability, and usage probes. Plugin tests that need a server must call `startIsolatedTestKongd` before constructing the UI so both use the restricted executable path. Keep the isolation effective under direct `go test` and `script/test.sh`. If a test starts a host provider unexpectedly, stop and fix the fixture before retrying.

Do not run the full suite on every change or repeat it for reassurance.

## Publishing a Release

Publish macOS and iOS together for each Kong release. Use
`./script/publish-release.sh --publish` for stable or
`./script/publish-release.sh --publish --beta` for a test release. The script
publishes the macOS GitHub draft after verifying that the matching iOS build
is available to the configured internal TestFlight group. Use `--resume-ios`
with the same version and build number to finish an interrupted release when
the iOS build is already uploaded and the macOS draft is complete.

## Daily macOS Installation

When the user asks to replace the daily Kong app, run `./script/install-daily.py`
from the repository after the applicable verification. Add `--test '<regex>'`
to run focused Go tests before replacing the app. The installer builds and signs
an isolated copy of the current source, checks the signing team, replaces
`/Applications/Kong.app`, and verifies that the relaunched process loads its core.
If startup fails, it restores the previous bundle. Use Kong's built-in update
flow for the background server.

## On-Demand Playbooks

Read only the matching reference before working in that area. The hard rules below stay in force even if a reference is not read.

- **i18n and user-facing copy**: read `.agents/skills/kong-playbooks/references/i18n.md`. Never hardcode user-facing strings. Update `locales/en.json` and every target catalog in the same change. Never hand-edit `locales/catalog_gen.go`; regenerate it with `go tool mygo generate .`.
- **Creation Mode**: read `.agents/skills/kong-playbooks/references/creation-mode.md`. The Creation Mode session, chat, patch stack, saved versions, build status, and apply/switch entries may use the daily store. Every process spawned to build, test, launch a canary, or perform acceptance must use its own `StateDir`, `KONG_PREFERENCES_PATH`, and `PathUserData`, and must clear `KONG_SERVER_SOCK`, `KONG_SERVER`, and `KONG_STATE_DIR`. Never attach to the daily server or write into the real store. Never hand-edit `active.json`, `boot_sentinel.json`, manifests, receipts, or cached binaries.
- **Native app testing**: read `.agents/skills/kong-playbooks/references/native-app-testing.md`. Run MyGo headless tests first, then `cua-pool` Stage 2 with isolated state. Build `/Applications/Kong.app` only via `./script/build-creation-bundle.sh --sign "$KONG_SIGN_IDENTITY" --out build/darwin-arm64/Kong.app`; never bare `go tool mygo build`. Quit the tested app and its daemon, remove temporary bundles and state, and verify with `ps` that no test process remains.
- **Permissions and TCC**: read `.agents/skills/kong-playbooks/references/permissions.md`. Use MyGo `permissionflow` for every OS/TCC permission check, request, and Settings recovery flow. Passive preflight first; request just-in-time off the main thread on explicit user action; use `permissionflow.Guide` for denied or System Settings changes. Never scatter ad-hoc `AXIsProcessTrusted`, `CGRequestScreenCaptureAccess`, `AVCaptureDevice`, or shell `open x-apple.systempreferences:...` calls.
- **Reference and competitor studies**: read `.agents/skills/kong-playbooks/references/reference-hygiene.md`. Distill conclusions into Markdown under `docs/archive/`. Delete raw recordings, frame trees, evidence dumps, temporary test bundles, and stale worktrees on every machine used. Verify no >100 MB media or cache remnants remain.
- **UI design, surfaces, materials, color, icons, sprites, motion**: read `DESIGN.md`.
- **Dispatcher sessions, sidechats, leave mode, notice cards**: read `.agents/skills/kong-dispatch-model/SKILL.md`.
- **Stage 2 GUI acceptance and `mygo-automation`**: read the matching `*-verification` skill under `.agents/skills/`.
