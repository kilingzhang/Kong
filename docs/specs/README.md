# Kong Architecture & Feature Specifications Index

## Document Lifecycle: Living Domain Specs vs. Dated Implementation Proposals

To prevent specifications from drifting away from code or bloating into unmaintainable rollout logs across multi-round AI iterations, Kong separates **undated living domain specs** from **dated implementation proposals**:

1. **Top-Level Living Documents (update in the same change whenever active product scope, visual tokens, or repository rules change)**:
   - [PRODUCT.md](../../PRODUCT.md): product positioning, core scenarios, and user-facing scope.
   - [DESIGN.md](../../DESIGN.md): active window geometry, type scale, color themes, icon tiers, and motion rules (checked against [internal/ui/kit/tokens.go](../../internal/ui/kit/tokens.go) by `doc_hygiene_test.go`).
   - [AGENTS.md](../../AGENTS.md): core runtime/resource invariants, scoped verification commands, and macOS install flow.
   - [docs/specs/README.md](README.md) *(this file)*: domain ownership map and active vs. superseded spec registry.
2. **Undated Living Domain Specs (`docs/specs/<domain>.md`, `Status: Active`, capped at `<= 160` lines)**:
   - Each core technical domain owns one concise undated spec describing **only enduring architecture**: module/file ownership, state and storage boundaries, and checkable invariants.
   - Never copy volatile function signatures, full struct field lists, numeric tuning constants, or Intention Group rollout checklists into `<domain>.md`—Go types and tests already express implementation details.
   - Update `<domain>.md` in place whenever a change alters a domain boundary or invariant.
3. **Dated Implementation Proposals (`docs/specs/YYYY-MM-DD-<slug>.md`)**:
   - Used during multi-step feature development (`Status: Draft` or `Status: In Progress`) to coordinate Intention Groups, migrations, and trade-offs.
   - Once shipped, merge any enduring boundary or invariant delta into the matching undated `docs/specs/<domain>.md` file, mark the dated proposal `Status: Superseded by <domain>.md`, and move it to the Superseded table below (`doc_hygiene_test.go` enforces undated active specs, the `160`-line cap, index registration, relative links, and Go `// Active spec:` back-pointers automatically).

---

## Active Baseline Specifications & Module Map

| Domain | Active Specification | Code Ownership | Core State & Boundary Invariants |
| :--- | :--- | :--- | :--- |
| **Mesh Networking, Single Client Kernel & SQLite Store** | [mesh-and-store.md](mesh-and-store.md) | [db.go](../../internal/kongdb/db.go), `internal/kongd`, `internal/irohp2p`, `internal/client/gateway`, [gateway_host.go](../../gateway_host.go) | Single `<StateDir>/kong.db` store; desktop and mobile share one `GatewayClient` model; 2-tier local/external admission. |
| **Multi-Engine Session Kernel & Deep Scheduling** | [scheduling-and-sessions.md](scheduling-and-sessions.md) | [scheduler_runtime.go](../../internal/agentsvc/scheduler_runtime.go), `internal/agentsvc/sched/*` | Schema v2 `Session` across Codex, Claude, and ACP; modular `Goal`, `Orchestrator`, and `Swarm` behind `SchedulerModule`. |
| **Git Worktree Engine & Workspace UI** | [worktrees.md](worktrees.md) | [manager.go](../../internal/agentsvc/worktree/manager.go), [controls.go](../../internal/ui/chat/worktree/controls.go) | Shared worktree engine with APFS `clonefile` cache, 5-stage async setup, dirty-tree protection, and event-driven sync. |
| **Session CPU & Memory Resource Protection** | [resource-protection.md](resource-protection.md) | [sampler.go](../../internal/resourcediag/sampler.go), `internal/agentsvc/resource_protection*.go` | Native `libproc`/Win32 sampling, observe/enforce budgets, and targeted pause/diagnostic recovery with 0 idle scans. |
| **Extension Bundle Runtime & Artideck Integration** | [extensions.md](extensions.md) | [ext_manager.go](../../internal/kongd/ext_manager.go), [ext_host.go](../../ext_host.go), `internal/ui/extensions/` | Signed process-level Extension Bundles under `<StateDir>/extensions/`, isolated Web Origins via `nodebridge`, 0 global pollution. |
| **Architecture Fitness & Agent Harness** | [architecture-harness.md](architecture-harness.md) | [layers.go](../../internal/archlint/layers.go), [linter.go](../../internal/archlint/linter.go), [gc_report.go](../../internal/archlint/gc_report.go), [doc_hygiene_test.go](../../doc_hygiene_test.go) | Y-shaped 5-layer isolation (`L0`–`L4`, `Server || Client` branch split), zero-tolerance caps, `AGENTS.md <= 120` lines, and `--gc-report`. |
| **Host TCC Permissions & Remote Shared Desktop** | [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) | [remotehost.go](../../internal/remotehost/remotehost.go), [winhost.go](../../internal/remotehost/winhost/winhost.go), `internal/remoteview`, `internal/ui/remotedesktop` | `Kong Server.app` owns macOS TCC and `Winhost.dll` serves Windows user-mode sessions; lock screen never drops paired streams; macOS OS prompts use `permissionflow`. |
| **Mobile & iPad Native Experience** | [mobile-experience.md](mobile-experience.md) | [mobilekeepalive.go](../../internal/mobilekeepalive/mobilekeepalive.go), `internal/liveactivity`, [platform_mobile.go](../../platform_mobile.go), [mobile_composer_morph.go](../../internal/ui/chat/mobile_composer_morph.go), `internal/ui/workspace/` | Shared phone-width navigation and controls on desktop and mobile, GPU glass surfaces, a compact composer, offline outbox, iOS voice input, and Live Activities. |
| **Creation Mode & Observability CLI (`kong inspect`)** | [creation-and-observability.md](creation-and-observability.md) | [layout.go](../../internal/workshopslot/layout.go), [store.go](../../internal/agentinspect/store.go), [creation_host.go](../../creation_host.go), `internal/ui/creation/` | `"Creative Workshop / 创意工坊"` naming; isolated canary verification; redacted read-only `kong inspect` JSON CLI. |

---

## Superseded / Historical Specifications

| File | Superseded By |
| :--- | :--- |
| [2026-11-15-self-edit-architecture.md](2026-11-15-self-edit-architecture.md) | [creation-and-observability.md](creation-and-observability.md) · [extensions.md](extensions.md) |
| [2026-11-17-agent-native-observability.md](2026-11-17-agent-native-observability.md) | [creation-and-observability.md](creation-and-observability.md) |
| [2026-11-17-antigravity-session-chat.md](2026-11-17-antigravity-session-chat.md) | [DESIGN.md](../../DESIGN.md) · [AGENTS.md](../../AGENTS.md) |
| [2026-11-17-creative-workshop-naming.md](2026-11-17-creative-workshop-naming.md) | [creation-and-observability.md](creation-and-observability.md) |
| [2026-11-17-creative-workshop-platform.md](2026-11-17-creative-workshop-platform.md) | [extensions.md](extensions.md) |
| [2026-11-17-multi-host-workbench-architecture.md](2026-11-17-multi-host-workbench-architecture.md) | [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-18-mobile-ipad-adaptive-ux.md](2026-11-18-mobile-ipad-adaptive-ux.md) | [mobile-experience.md](mobile-experience.md) |
| [2026-11-18-multi-network-pairing-and-icloud-mesh.md](2026-11-18-multi-network-pairing-and-icloud-mesh.md) | [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-19-host-permissions-and-shared-desktop.md](2026-11-19-host-permissions-and-shared-desktop.md) | [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) |
| [2026-11-19-multi-engine-deep-scheduling-architecture.md](2026-11-19-multi-engine-deep-scheduling-architecture.md) | [scheduling-and-sessions.md](scheduling-and-sessions.md) |
| [2026-11-19-p2p-direct-and-relay.md](2026-11-19-p2p-direct-and-relay.md) | [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-22-mobile-t3-parity-upgrade.md](2026-11-22-mobile-t3-parity-upgrade.md) | [mobile-experience.md](mobile-experience.md) |
| [2026-11-23-extension-bundle-and-ryugi-plugin.md](2026-11-23-extension-bundle-and-ryugi-plugin.md) | [extensions.md](extensions.md) |
| [2026-11-24-session-resource-limits.md](2026-11-24-session-resource-limits.md) | [resource-protection.md](resource-protection.md) |
| [2026-11-25-stateless-client-and-server-mesh.md](2026-11-25-stateless-client-and-server-mesh.md) | [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-25-unified-mesh-and-sqlite-architecture.md](2026-11-25-unified-mesh-and-sqlite-architecture.md) | [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-27-architecture-deep-audit.md](2026-11-27-architecture-deep-audit.md) | [architecture-harness.md](architecture-harness.md) · [mesh-and-store.md](mesh-and-store.md) |
| [2026-11-27-windows-macos-parity.md](2026-11-27-windows-macos-parity.md) | [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md) · [resource-protection.md](resource-protection.md) |
| [2026-11-28-decoupled-agent-sdk-architecture.md](2026-11-28-decoupled-agent-sdk-architecture.md) | [scheduling-and-sessions.md](scheduling-and-sessions.md) · [architecture-harness.md](architecture-harness.md) |
| [2026-11-29-architecture-cleanup-and-slimming-plan.md](2026-11-29-architecture-cleanup-and-slimming-plan.md) | [architecture-harness.md](architecture-harness.md) · [mesh-and-store.md](mesh-and-store.md) · [scheduling-and-sessions.md](scheduling-and-sessions.md) |
| [kong-remote-protocol.md](kong-remote-protocol.md) | [mesh-and-store.md](mesh-and-store.md) |
