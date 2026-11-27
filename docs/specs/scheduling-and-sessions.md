# Multi-Engine Session Kernel, Sidechats & Deep Scheduling

- **Status**: Active
- **Domain**: Conversational session model, provider drivers, sidechats, and autonomous schedulers

## 1. Code Ownership

- **Session Kernel & Store**: `internal/agentsvc` (`service.go`, `store.go`, `types.go`, `driver.go`)
- **Provider Drivers**: `internal/agentsvc/codex`, `internal/agentsvc/claude`, `internal/agentsvc/acp`, `internal/agentsvc/pi`, `internal/agentsvc/remote`, and Antigravity runtime (`internal/agentsvc/antigravity_*.go`)
- **Built-in Schedulers & Control MCP**: [scheduler_runtime.go](../../internal/agentsvc/scheduler_runtime.go), `internal/agentsvc/sched/goal`, `internal/agentsvc/sched/orchestrator`, `internal/agentsvc/sched/swarm`, `internal/agentsvc/ctrlmcp`, [scheduled_tasks.go](../../internal/agentsvc/scheduled_tasks.go)
- **Timeline & Composer UI**: [agent_ui.go](../../agent_ui.go), [agent_tool_cards.go](../../agent_tool_cards.go), [agent_sidechat.go](../../agent_sidechat.go), [swarm_board_ui.go](../../swarm_board_ui.go)

## 2. Architecture & State Boundaries

1. **Schema v2 Multi-Engine Session Model**:
   - A Kong `Session` decouples Kong's persistent timeline and metadata from underlying vendor thread IDs via `UserSelection` (`ExecutionProfile`), `RuntimeMode` (4-mode `auto` verified per directory via `provider.runtime_mode_limits`), `LastErrorActionURL` (account verification links), and `ProviderThreads` (`ActiveThreadRef`).
   - Switching engines or migrating working directories (`TransitionCreateWithHandoff`) binds a new provider thread onto the same Kong `Session` with a deterministic portable handoff bundle rather than splitting the user's timeline.
   - Steering across engines (`SteerTurnDetailed` / `SteerQueuedTurn`) interrupts the active provider turn while holding `running` status, waits for turn persistence and settlement without letting queued items or post-turn hooks steal the slot, and immediately switches to the target engine via `TransitionCreateWithHandoff`.
2. **Unified Sidechat Lifecycle (`闪念` & `支线`)**:
   - Fleeting (`闪念`) and branch (`支线`) sidechats use one `sidechat` session model with full tool, approval, media, and composer capabilities.
   - Promoting `闪念` to `支线` mutates retention state in place on the same session ID without recreating the session or copying messages.
3. **Modular In-Process Schedulers (`SchedulerModule`)**:
   - `Goal` (turn/token/time-bounded autonomous completion), `Orchestrator` (two-phase planner/executor relay), and `Swarm` (multi-worker message-board coordination with optional worktree isolation) plug into turn hooks (`BeforeTurnStart`, `OnApprovalRequest`, `OnStepObserved`, `OnTurnSettled`) in deterministic priority order.
   - Recurring cron and authenticated webhook triggers run through `scheduled_tasks.go` without idle polling loops.

## 3. Hard Invariants & Non-Goals

- **Unified provider driver contract (no direct bypasses)**: Every engine—including Codex, Antigravity, Claude, Pi, ACP, and Remote—executes turns, steering, interrupts, history hydration, persisted turn loading, session forking, skills listing, compaction, handoff sampling, status, binary management, auth, and external session import exclusively through `ProviderDriver` / `ProviderSession` and narrow optional capability interfaces (`internal/agentsvc/driver_capabilities.go`). Direct bypasses around `ProviderDriver` into `Service` (such as `UsesSharedServiceProcess` / `UsesSharedAntigravityRuntime`) are forbidden and blocked statically by `archlint`.
- **Unified local session history & import-time materialization**: Non-Codex engines (Antigravity, Claude, generic ACP / Pi) share one `persistedSessionHistory` store (`internal/agentsvc/local_history_store.go`, keyed by `(namespace, sessionID)` in `engine_session_state`) and read turns through `HistoryProvider.LoadPersistedTurns`. External CLI imports materialize turns into Kong SQLite at import time; active turns never scrape external native transcript files, eliminating mid-turn duplicate-turn heuristics.
- **Unified external provider RPC & events**: `kongd` exposes engine lifecycle, status, auth, binaries, models, skills, instances, and external session import solely via unified `provider.*` RPC methods (`internal/kongd/provider_methods.go`) and `provider_status_changed` / `provider_binary_changed` broadcast events across desktop and iOS clients; engine-prefixed RPCs (`codex.status`, `codex.binary.*`, `claude.*`, `antigravity.*`, `cli.runtime.*`) are forbidden.
- **Chronological timeline interleaving**: Reasoning (`thought`) and tool calls render in exact execution order on every surface; never hoist or merge separate thinking segments above tool steps, and never wrap a single tool call in a synthetic group header.
- **Idempotent stop-guards**: Scheduler wakeups (`Goal` continuation, `Swarm` unread `@mention` wakeup) watermark against event sequence numbers so a settled turn cannot re-trigger duplicate prompts.
- **Provider isolation in tests**: Automated tests never spawn live Claude Code processes; Claude paths use fake executables or injected transport responses.
