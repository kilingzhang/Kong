# Creation Mode & Agent-Native Observability

- **Status**: Active
- **Domain**: Self-editing Creation Mode (`Creative Workshop`), gated canary slot promotion, and read-only `kong inspect` diagnostics

## 1. Code Ownership

- **Creation Workspace, Patch Stack & Gates**: [layout.go](../../internal/workshopslot/layout.go), [patchstack.go](../../internal/creation/patchstack.go), [gates.go](../../internal/creation/gates.go), [promote.go](../../internal/workshopslot/promote.go), [versions.go](../../internal/creation/versions.go)
- **Server Creation RPCs & Host Loader**: [creation_methods.go](../../internal/kongd/creation_methods.go), `cmd/kong-host`
- **Creative Workshop UI**: [internal/ui/creation](../../internal/ui/creation), [controller.go](../../internal/ui/creation/controller.go), [header_ui.go](../../internal/ui/creation/header_ui.go), [creation_host.go](../../creation_host.go)
- **Read-Only Inspection CLI (`kong inspect`)**: [store.go](../../internal/agentinspect/store.go), `internal/agentinspect`

## 2. Architecture & State Boundaries

1. **Split Host + Hot-Swappable Core (`libKongCore.dylib`)**:
   - Signed `Kong.app` (`cmd/kong-host`) verifies Login Keychain HMAC manifests, CDHashes, directory permissions, and boot sentinels before loading `libKongCore.dylib` from the active Creation Mode slot (`<StateDir>/creation/`), falling back automatically to the bundled `factory` core on crash loops or verification failure.
   - User-facing surfaces use the unified name **Creative Workshop / 创意工坊** (retired `"Atelier / 我的世界"` and `"self-dev"`).
2. **Session Sharing vs. Strict Execution Isolation**:
   - Creation Mode is off unless the user enables it on this Mac in Settings > System & Creation. Enabling it reveals the workspace controls; it does not start a session or download anything.
   - Only a Creation Mode session on an enabled node receives creation instructions. Regular sessions never receive them. Turning the mode off preserves existing chats, workshop items, and the active build but hides the creation project, its chats, and its archived entries from the sidebar, pinned shelf, search, and pickers, and stops new creation work.
   - The Creation Mode chat session, diff3 `FeaturePatch` stack, saved versions, and build status live in the daily Kong store.
   - Every process spawned for Gate 0–3 (`gate0_boundary`, `gate1_static`, `gate1_tests`, `gate2_build`, `gate2_server`, and Gate 3 canary) runs with its own isolated `StateDir`, `KONG_PREFERENCES_PATH`, and `PathUserData`, with `KONG_SERVER_SOCK`, `KONG_SERVER`, and `KONG_STATE_DIR` scrubbed so test/canary runs never touch the live daily daemon or store.
3. **Bounded Read-Only Observability (`kong inspect`)**:
   - `kong inspect status|config|store|logs --state-dir <StateDir>` provides redacted, row-capped JSON diagnostics over `config-meta.json` (`internal/configmeta`), Schema v2 `<StateDir>/kong.db` project/session metadata (never message bodies), and size-rotated client/server/build logs.

## 3. Hard Invariants & Non-Goals

- **Never bypass slot integrity**: Never hand-edit `active.json`, `boot_sentinel.json`, manifests, or cached binaries, and never replace `/Applications/Kong.app` with an ad-hoc signed or bare `go tool mygo build` binary (always use `./script/build-creation-bundle.sh` + `kong update install`).
- **No arbitrary SQL or unbounded log scans**: `kong inspect` remains strictly read-only, home-path/secret redacted, and bounded in memory.
