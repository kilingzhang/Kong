# Architecture Fitness & Agent Harness

- **Status**: Active
- **Domain**: Zero-tolerance AST structural invariants, agent-readable remediation diagnostics, bounded navigation maps, and entropy garbage collection (aligned with OpenAI's *Harness Engineering* practice by Ryan Lopopolo).

## 1. Code Ownership

- **Static Fitness Engine**: [linter.go](../../internal/archlint/linter.go), [checks_decls.go](../../internal/archlint/checks_decls.go), [remediation.go](../../internal/archlint/remediation.go), [prune.go](../../internal/archlint/prune.go)
- **Entropy & GC Radar (`--gc-report`)**: [gc_report.go](../../internal/archlint/gc_report.go), [main.go](../../script/archlint/main.go)
- **Doc & Spec Hygiene**: [doc_hygiene_test.go](../../doc_hygiene_test.go), [AGENTS.md](../../AGENTS.md)
- **Sensor Execution Loops**: [test.sh](../../script/test.sh), [build-creation-bundle.sh](../../script/build-creation-bundle.sh), [publish-release.sh](../../script/publish-release.sh), [gates_stages.go](../../internal/creation/gates_stages.go)

## 2. Architecture & State Boundaries

1. **Unidirectional 6-Tier Package DAG (`ARCH-LAYER`)**:
   - Dependencies flow strictly upward (`dstTier <= srcTier`): `Tier-0` (`internal/kongproto` and zero-internal-dep leaf utilities) -> `Tier-1` (`internal/kongdb`, `internal/resourcediag`, `internal/binmgr`, `internal/creation`, `internal/irohp2p`, etc.) -> `Tier-2` (`internal/agentsvc`, `internal/devicesvc`, `internal/termsvc`, `internal/usagesvc`, `internal/remotehost`, `internal/workbench`) -> `Tier-3` (`internal/kongd`) -> `Tier-4` (`cmd/*`, `internal/servercli`, `internal/agentinspect`, bridges) -> `Tier-5` (root `main` UI).
   - `internal/kongproto` stays completely dependency-free within `kong/*`.
2. **Explicit Cross-Cutting Providers**:
   - Process/resource sampling uses `internal/resourcediag` (`ARCH-SUBPROC` blocks `exec.Command("ps", ...)`).
   - OS/TCC prompts and System Settings recovery go through MyGo `permissionflow` (`ARCH-TCC`).
   - Agent engines route exclusively through `ProviderDriver` / `ProviderSession` and unified `provider.*` RPCs/events (`ARCH-DRIVER-BYPASS`).
3. **Zero-Tolerance Taste Invariants & Agent Remediation**:
   - Production `.go` files are capped at `1000` lines and functions at `180` lines (`ARCH-SIZE`), positional parameters at `7` (`ARCH-PARAMS`), structs at `45` fields / `6` bools / `2` sync locks (`ARCH-STATE`), plus zero package-level mutable maps (`ARCH-GLOBAL-MAP`), zero batch/patch filenames or symbols (`ARCH-NAMING`), zero pass-through wrappers (`ARCH-WRAPPER`), zero dead/test-only symbols (`ARCH-DEAD`, `ARCH-TEST-ONLY`), and zero unimported `internal/*` packages (`ARCH-ORPHAN-PKG`).
   - Every failure prints `file:line:col: [CODE]` plus concrete `规则:` and `修复指令:` guidance directly into agent and CI output.
4. **Concise Map (`AGENTS.md`) & Living Domain Specs**:
   - `AGENTS.md` is capped at `<= 120` lines as a repository navigation map (`doc_hygiene_test.go`), while each domain keeps one undated `docs/specs/<domain>.md` (`<= 160` lines) with `// Active spec:` back-pointers in code.
5. **Every-Loop Enforcement & Periodic Garbage Collection**:
   - `archlint` runs automatically in `./script/test.sh`, `./script/build-creation-bundle.sh`, `./script/publish-release.sh`, and Creative Workshop `Gate 1`.
   - Scheduled or periodic GC passes run `go run ./script/archlint --gc-report` (surfacing concurrent dirty files, unreferenced `kongd` RPCs, near-cap `>= 85%` files/functions/structs, and un-merged dated specs) and `--prune-dead --skip-dirty`.

## 3. Hard Invariants & Non-Goals

- **No legacy baseline file**: `.arch-baseline.json` must never exist in the repository (`repo_test.go` enforces its absence); fix violations in place rather than restoring exemptions.
- **No inline bypass comments on structural invariants**: `//archlint:allow` is rejected (`ARCH-DIRECTIVE`) for `ARCH-LAYER`, `ARCH-NAMING`, `ARCH-SIZE`, `ARCH-PARAMS`, `ARCH-WRAPPER`, `ARCH-ORPHAN-PKG`, and `ARCH-DRIVER-BYPASS`. Only narrow lifecycle/boundary rules (`ARCH-GLOBAL-MAP`, `ARCH-STATE` wire schemas, `ARCH-TCC`, `ARCH-SUBPROC`, `ARCH-DEAD`, `ARCH-TEST-ONLY`) accept `//archlint:allow` or `//archlint:keep` with an explicit concrete reason.
