# Creation Mode & Read-Only Inspection

- **Status**: Active
- **Domain**: Self-editing Creation Mode (shown to users as **Creative Workshop**), gated slot promotion, and the read-only `kong inspect` CLI

## 1. Code Ownership

- **Creation repo, patch stack, gates, toolchain**: `internal/creation` ([patchstack.go](../../internal/creation/patchstack.go), [gates.go](../../internal/creation/gates.go), [gates_stages.go](../../internal/creation/gates_stages.go), [versions.go](../../internal/creation/versions.go), [toolchain.go](../../internal/creation/toolchain.go))
- **Slots, canary, promotion**: `internal/workshopslot` ([layout.go](../../internal/workshopslot/layout.go), [promote.go](../../internal/workshopslot/promote.go), [versions.go](../../internal/workshopslot/versions.go))
- **Signed host loader**: `cmd/kong-host` (Objective-C loader in `cmd/kong-host/src`)
- **Server RPCs and policy**: [creation_methods.go](../../internal/kongd/creation_methods.go), [creation_policy.go](../../internal/kongd/creation_policy.go), [creation_policy.go](../../internal/agentsvc/creation_policy.go)
- **Creative Workshop UI**: `internal/ui/creation`, [creation_host.go](../../creation_host.go)
- **Inspection CLI**: `internal/agentinspect` ([inspect.go](../../internal/agentinspect/inspect.go), [store.go](../../internal/agentinspect/store.go), [logs.go](../../internal/agentinspect/logs.go))

## 2. Architecture & State Boundaries

1. **Signed host plus swappable core**:
   - The signed `Kong.app` host (`cmd/kong-host`) loads `libKongCore.dylib` from the active slot under `<StateDir>/creation/`. Before loading, it checks the slot manifest's HMAC (key in the Login Keychain), file digests, the dylib CDHash, directory permissions, and the boot sentinel.
   - Any failed check, or two failed boots in a row, falls back to the bundled `factory` core.
2. **Off by default, Mac only**:
   - Creation Mode is enabled per Mac in the node config (`CreationModeEnabled`). Enabling it shows the workspace controls; it does not start a session or download anything.
   - Only Creation Mode sessions receive creation instructions, and only while the mode is on. When it is off, the server refuses creation RPCs, creation sessions refuse new work (`ErrCreationModeDisabled`), and the UI hides the creation project and its chats. Existing chats, workshop items, and the active build are kept.
3. **Patch stack over a private repo copy**:
   - Changes live as `FeaturePatch` entries stacked with diff3 on a recorded baseline. `<StateDir>/creation/repo` is materialized deterministically from baseline, active base version, and enabled patches. Saved versions and build status live in the daily Kong store with the Creation Mode chat.
   - Host, gate, signing, and packaging files are forbidden paths a patch may never modify (`IsForbiddenRepoPath`).
4. **Gated build and promotion**:
   - Gates run in order: `gate0_boundary` (changed files and forbidden paths), `gate1_static`, `gate1_tests`, `gate2_build`, `gate2_server`, then Gate 3: sign `builds/pending/manifest.json` and boot a canary (`Kong --slot=pending --canary`) that must report the pending slot, the expected build ID, and an open main window.
   - Only a passing canary promotes `pending` atomically into an A/B slot.

## 3. Read-Only Inspection (`kong inspect`)

- `kong inspect status | config | store | logs | remotehost [--state-dir DIR]` prints redacted JSON: config metadata (`internal/configmeta`), project and session rows from `<StateDir>/kong.db` (never message bodies, row-capped with `--limit`, default 50), size-rotated client, server, and build logs, and a remote host doctor report (live from the server when reachable, otherwise from saved settings).

## 4. Hard Invariants & Non-Goals

- **Gate processes never touch the live install**: Gate 1 and 2 commands run with an environment built from scratch (own Go caches, `GOPROXY=off`, vendored modules, no `KONG_*` variables). The canary runs with a temporary user-data directory and preferences file and drops every `KONG_*` server, state, and slot variable.
- **Never bypass slot integrity**: never hand-edit `active.json`, `boot_sentinel.json`, manifests, or cached binaries. Never replace `/Applications/Kong.app` with an ad hoc signed or bare `go tool mygo build` binary; use `./script/build-creation-bundle.sh` and `kong update install`.
- **Inspection stays read-only and bounded**: no arbitrary SQL, no unbounded log scans, home paths and secrets redacted.
