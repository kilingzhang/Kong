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
- **Sidechat in-place promotion**: sidechats (`闪念`) share the full session model; promoting a sidechat detaches it in place into a standalone top-level session on the same session ID (`Lineage.Kind = "root"`, `ForkedFromID = parentID`) without recreating the session or copying history.
- **Domain-owned files and naming**: organize files, types, functions, and tests by product or technical domain—never by milestone, batch, Intention Group number, or one-off bug symptom (forbid names such as `*_m2.go`, `*_batch1_*.go`, `group6_*`, `*_v2.go`, `*_fixes_test.go`). When moving code into `internal/`, update callers directly instead of leaving pass-through wrapper files.
- **Clean replacement on requirement pivots**: when changing or reversing an earlier requirement, protocol, storage layout, or UI flow, delete the superseded code branches, struct fields, RPCs, locale keys, migration shims, and tests asserting the retired behavior in the same change instead of stacking new flags around dead paths. Update the matching undated living domain spec (`docs/specs/<domain>.md`, `<= 160` lines: ownership, state boundaries, and invariants only), mark completed or superseded dated proposals (`docs/specs/YYYY-MM-DD-*.md`) `Status: Superseded by <domain>.md`, keep `docs/specs/README.md` and `// Active spec:` package comments in sync, and update the top-level living docs (`PRODUCT.md`, `DESIGN.md`, `AGENTS.md`) when affected—verified automatically by `doc_hygiene_test.go`.
- **Explicit state ownership and shared infrastructure**: represent mutually exclusive UI or lifecycle states (active popover/menu, connection state, mode) with typed enums or cohesive sub-structs rather than scattered booleans (do not accumulate >2 mutually exclusive flags on a struct). Reuse shared packages (`internal/resourcediag`, `internal/binmgr`, `internal/kongdb`, `internal/pathfmt`, `internal/transport/*`, `internal/client/*`) instead of duplicating copies. Y-shaped 5-layer isolation (`L0`–`L4` with `Server || Client` branch split keeping `KongServerDomainSHA256` isolated), domain naming, struct/file/function caps, runtime subprocess/TCC/driver guards, and zero-caller/test-only symbol checks are enforced with zero legacy exemptions by `go run ./script/archlint` across `./script/test.sh`, `./script/build-creation-bundle.sh`, and Creative Workshop Gate 1 (see [architecture-harness.md](docs/specs/architecture-harness.md)).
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

Publish macOS and iOS together for each Kong release. Releases default to the
beta channel: use `./script/publish-release.sh --publish --beta` with a
prerelease version such as `0.2.44-beta.1`. The script publishes the macOS
GitHub prerelease after verifying that the matching iOS build is available to
the channel's internal TestFlight group.

Beta iOS builds upload to the internal `Internal Testers` group. A promoted
stable iOS build uploads to the external `Stable` group, which requires Test
Information in App Store Connect and Apple's beta app review. If review is
still pending when the release would publish, the macOS release stays a draft;
rerun with `--resume-ios` after Apple approves the build.

Publish a stable release only when the user explicitly asks to promote a named
beta. Promotion must reuse that beta's commit, change only the version and iOS
build number metadata, rebuild, and re-verify. Never publish stable on your own
initiative; an official version always comes from a promoted beta. If new code
is needed, publish another beta first.

Use `--resume-ios` with the same version and build number to finish an
interrupted release when the iOS build is already uploaded and the macOS draft
is complete.

## Daily macOS Installation

When replacing `/Applications/Kong.app` locally after the applicable verification, build a signed creation-ready bundle and install it through Kong's built-in atomic updater (never bare `go tool mygo build`, never ad-hoc `-sign -`, and never manually killing the running server):

```sh
./script/build-creation-bundle.sh --sign "$KONG_SIGN_IDENTITY" --out build/darwin-arm64/Kong.app
/Applications/Kong.app/Contents/Helpers/kong update install --bundle build/darwin-arm64/Kong.app --json
```

`kong update install` swaps `/Applications/Kong.app` via a same-volume rename, asks the running client to relaunch, and restarts the background server only when `KongServerDomainSHA256` changed and sessions are idle.

## On-Demand Playbooks

Read only the matching reference before working in that area. The hard rules below stay in force even if a reference is not read.

- **i18n and user-facing copy**: read `.agents/skills/kong-playbooks/references/i18n.md`. Never hardcode user-facing strings. Update `locales/en.json` and every target catalog in the same change. Never hand-edit `locales/catalog_gen.go`; regenerate it with `go tool mygo generate .`.
- **Creation Mode**: read `.agents/skills/kong-playbooks/references/creation-mode.md`. The Creation Mode session, chat, patch stack, saved versions, build status, and apply/switch entries may use the daily store. Every process spawned to build, test, launch a canary, or perform acceptance must use its own `StateDir`, `KONG_PREFERENCES_PATH`, and `PathUserData`, and must clear `KONG_SERVER_SOCK`, `KONG_SERVER`, and `KONG_STATE_DIR`. Never attach to the daily server or write into the real store. Never hand-edit `active.json`, `boot_sentinel.json`, manifests, receipts, or cached binaries.
- **Native app testing**: read `.agents/skills/kong-playbooks/references/native-app-testing.md`. Run MyGo headless tests first, then `cua-pool` Stage 2 with isolated state when required. Build `/Applications/Kong.app` only via `./script/build-creation-bundle.sh --sign "$KONG_SIGN_IDENTITY" --out build/darwin-arm64/Kong.app`; never bare `go tool mygo build`. Quit the tested app and its daemon, remove temporary bundles and state, and verify with `ps` that no test process remains.
- **Permissions and TCC**: read `.agents/skills/kong-playbooks/references/permissions.md`. Use MyGo `permissionflow` for every OS/TCC permission check, request, and Settings recovery flow. Passive preflight first; request just-in-time off the main thread on explicit user action; use `permissionflow.Guide` for denied or System Settings changes. Never scatter ad-hoc `AXIsProcessTrusted`, `CGRequestScreenCaptureAccess`, `AVCaptureDevice`, or shell `open x-apple.systempreferences:...` calls.
- **Reference and competitor studies**: read `.agents/skills/kong-playbooks/references/reference-hygiene.md`. Distill conclusions into Markdown under `docs/archive/`. Delete raw recordings, frame trees, evidence dumps, temporary test bundles, and stale worktrees on every machine used. Verify no >100 MB media or cache remnants remain.
- **UI design, surfaces, materials, color, icons, sprites, motion**: read `DESIGN.md`.
- **Requirement pivots, dead-code/zombie-chain cleanup, and periodic module audits**: read `.agents/skills/kong-architecture-hygiene/SKILL.md`.
- **Stage 2 GUI acceptance and `mygo-automation`**: read the matching `*-verification` skill under `.agents/skills/`.
- **Provider protocol replay and live CLI recording**: read `.agents/skills/kong-playbooks/references/provider-replay.md`, [script/record-claude-replay/README.md](script/record-claude-replay/README.md), [script/record-codex-replay/README.md](script/record-codex-replay/README.md), and [script/record-acp-replay/README.md](script/record-acp-replay/README.md). Keep `go test` offline against `testdata/replay/` fixtures (`third_party/{claude,codex,acp}-sdk-go`); run `go run ./script/record-claude-replay`, `go run ./script/record-codex-replay`, or `go run ./script/record-acp-replay` manually only when capturing or refreshing real CLI transcripts.
