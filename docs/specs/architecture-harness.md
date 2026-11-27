# Architecture Fitness & Agent Harness

- **Status**: Active
- **Domain**: Y-shaped 5-layer package boundaries, zero-tolerance AST structural invariants, agent-readable remediation diagnostics, bounded navigation maps, and entropy garbage collection (aligned with OpenAI's *Harness Engineering* practice by Ryan Lopopolo).

## 1. Code Ownership

- **Static Fitness Engine & Layer Matrix**: [layers.go](../../internal/archlint/layers.go), [linter.go](../../internal/archlint/linter.go), [checks_decls.go](../../internal/archlint/checks_decls.go), [remediation.go](../../internal/archlint/remediation.go), [prune.go](../../internal/archlint/prune.go)
- **Extracted Transport & Path Foundation (`L0`)**: `internal/transport/{p2p,relay,sshagent,sshaskpass,sshconfig,sshtunnel}`, [pathfmt.go](../../internal/pathfmt/pathfmt.go)
- **Extracted Client SDK & State (`L3-Client`)**: [client.go](../../internal/client/gateway/client.go), [fs.go](../../internal/client/previewfs/fs.go), [page.go](../../internal/client/viewerhtml/page.go), `internal/clientcache`
- **Entropy & GC Radar (`--gc-report`)**: [gc_report.go](../../internal/archlint/gc_report.go), [main.go](../../script/archlint/main.go)
- **Doc & Spec Hygiene**: [doc_hygiene_test.go](../../doc_hygiene_test.go), [AGENTS.md](../../AGENTS.md)
- **Sensor Execution Loops**: [test.sh](../../script/test.sh), [build-creation-bundle.sh](../../script/build-creation-bundle.sh), [publish-release.sh](../../script/publish-release.sh), [gates_stages.go](../../internal/creation/gates_stages.go)

## 2. Architecture & State Boundaries

1. **Y-Shaped 5-Layer Package Architecture (`ARCH-LAYER`)**:
   - **Zero unclassified packages**: every Go package under the repository must be classified in [layers.go](../../internal/archlint/layers.go).
   - **`L0 Foundation`**: zero-internal-dep leaves (`internal/kongproto`, `locales`), shared OS/DB primitives (`kongdb`, `resourcediag`, `binmgr`, `irohp2p`, `applecloud`, `pathfmt`, `internal/transport/*`, native bridges), and `uiOnly` UI rendering primitives (`workbench`, `previewfmt`, `cosmos`, `pixelart`, `labelmotion`, `imageeditor`, `remoteview`, `windowchrome`, `testpreview`) importable only by root `package main` (plus `pixelart->cosmos`). Lateral `L0 -> L0` imports are forbidden outside explicit foundation pairs (`citation->promptref`, `pixelart->cosmos`, `sshtunnel->sshagent/sshaskpass`, `creation->archlint`).
   - **`L1 Domain Core`**: `agentsvc`, `termsvc`, `devicesvc`, `usagesvc`, `remotehost`. May import `L0` plus only `agentsvc -> usagesvc`; lateral cross-domain imports and `mygo/ui` are forbidden.
   - **`L2 Pluggable Drivers`**: `agentsvc/{acp,claude,codex,pi,ctrlmcp,remote}`, `agentsvc/sched/{goal,orchestrator,swarm}`, `agentsvc/worktree`. May import `L0` and `agentsvc` (`L1`) only; sibling driver imports and `mygo/ui` are 100% forbidden.
   - **`L3-Server Daemon & Host Adapters`**: `kongd`, `agentinspect`, `remotehostsvc`, `extbridge`, `nodebridge`, `serverui`. Connects `L0..L2` into RPC/Mesh servers; forbidden from importing `L3-Client` or `mygo/ui`.
   - **`L3-Client SDK & State`**: `internal/client/{gateway,previewfs,viewerhtml}` and `internal/clientcache`. Headless client transport/cache layer; forbidden from importing `mygo/ui`, `internal/kongdb`, `L2` drivers, or `L3-Server` adapters.
   - **`L4 Entrypoints (UI & CLI)`**: CLI (`cmd/*`, `internal/servercli`, `script/*`) may import up to `L3-Server` and is isolated from `L3-Client` (so client edits never change `KongServerDomainSHA256` or restart `kongd`); UI (root `package main`) is forbidden from importing `internal/kongdb`, `L2` drivers (`internal/agentsvc/*`), or server host adapters (`agentinspect`, `remotehostsvc`, `serverui`).
2. **Explicit Cross-Cutting Providers**:
   - Process sampling uses `internal/resourcediag` (`ARCH-SUBPROC`); TCC prompts/recovery use MyGo `permissionflow` (`ARCH-TCC`); engines route exclusively through `ProviderDriver` / `ProviderSession` and `provider.*` (`ARCH-DRIVER-BYPASS`).
3. **Zero-Tolerance Taste Invariants & Agent Remediation**:
   - `1000` lines/file, `180` lines/func (`ARCH-SIZE`), `7` positional params (`ARCH-PARAMS`), `45` fields / `6` bools / `2` sync locks (`ARCH-STATE`), zero global mutable maps (`ARCH-GLOBAL-MAP`), domain naming (`ARCH-NAMING`), zero wrappers (`ARCH-WRAPPER`), zero dead/test-only/orphan symbols (`ARCH-DEAD`, `ARCH-TEST-ONLY`, `ARCH-ORPHAN-PKG`) with 3-part `file:line:col` diagnostics.
4. **Concise Map (`AGENTS.md`), Living Specs & Periodic GC**:
   - `AGENTS.md <= 120` lines navigation map; `docs/specs/<domain>.md <= 160` lines; `archlint` runs in `./script/test.sh`, `./script/build-creation-bundle.sh`, `./script/publish-release.sh`, and Gate 1; GC sweeps run `--gc-report` and `--prune-dead --skip-dirty`.

## 3. Hard Invariants & Non-Goals

- **No legacy baseline file**: `.arch-baseline.json` must never exist (`repo_test.go` enforces its absence).
- **No inline bypass comments on structural invariants**: `//archlint:allow` is rejected (`ARCH-DIRECTIVE`) for `ARCH-LAYER`, `ARCH-NAMING`, `ARCH-SIZE`, `ARCH-PARAMS`, `ARCH-WRAPPER`, `ARCH-ORPHAN-PKG`, and `ARCH-DRIVER-BYPASS`.
