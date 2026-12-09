# Multi-Engine Sessions, Side Chats & Scheduling

- **Status**: Active
- **Domain**: Kong's session model, provider drivers, side chats, built-in schedulers, scheduled tasks, and the shared MCP and CLI capability layer

## 1. Code Ownership

- **Session kernel and store**: `internal/agentsvc` ([service.go](../../internal/agentsvc/service.go), [driver.go](../../internal/agentsvc/driver.go), [driver_capabilities.go](../../internal/agentsvc/driver_capabilities.go), [local_history_store.go](../../internal/agentsvc/local_history_store.go)); wire types in `internal/agentproto`.
- **Provider drivers**: `internal/agentsvc/codex` (on `codex-sdk-go`), `internal/agentsvc/claude` (on `third_party/claude-sdk-go`), `internal/agentsvc/acp` (generic ACP on `third_party/acp-sdk-go`, with profiles for Cursor, Kimi, Grok, and OpenCode), `internal/agentsvc/antigravity` (dedicated Antigravity driver over ACP), `internal/agentsvc/pi`, `internal/agentsvc/remote` (sessions that run on another paired computer over its control connection), and `internal/agentsvc/fake` (tests). [adapter_compliance_test.go](../../internal/agentsvc/adapter_compliance_test.go) checks every driver against `ProviderDriver`.
- **Schedulers and capabilities**: [scheduler_runtime.go](../../internal/agentsvc/scheduler_runtime.go), `internal/agentsvc/sched/{goal,orchestrator,swarm}`, `internal/agentsvc/ctrlmcp`, [scheduled_tasks.go](../../internal/agentsvc/scheduled_tasks.go), [scheduled_tasks_timer.go](../../internal/agentsvc/scheduled_tasks_timer.go), [capability_methods.go](../../internal/kongd/capability_methods.go), [task_device.go](../../internal/kongd/task_device.go), [capabilities_cli.go](../../internal/servercli/capabilities_cli.go), [mcp_serve.go](../../internal/servercli/mcp_serve.go)
- **Side chats**: [sidechat.go](../../internal/agentsvc/sidechat.go), `internal/ui/chat/companion`
- **Timeline and session UI**: `internal/ui/chat` ([trace_timeline_groups.go](../../internal/ui/chat/trace_timeline_groups.go), [session_settle.go](../../internal/ui/chat/session_settle.go)), `internal/ui/chat/sidebar`, `internal/ui/orchestrator`

## 2. Architecture & State Boundaries

1. **One Kong session across engines**:
   - A Kong `Session` keeps the timeline and metadata separate from vendor thread IDs: `UserSelection` (execution profile), `RuntimeMode`, and `ProviderThreads` with an active thread reference.
   - Switching engines or moving to another working directory binds a new provider thread to the same session with a portable handoff (`TransitionCreateWithHandoff`), instead of splitting the user's timeline.
   - Steering across engines interrupts the active turn while keeping the session `running`, waits for the turn to persist and settle, then switches. Engine switches, context resets, and provider reopens wait while the source provider still has background tasks or a pending wakeup.
   - A turn the provider never accepts fails after one minute and records the error, so queued messages are not stuck. After a restart, a message the provider never accepted asks the user to resend it instead of auto-continuing.
2. **Side chats and in-place promotion**:
   - A side chat is a full session (tools, approvals, media, composer) shown in its parent's right panel while attached (`Lineage.Kind = "sidechat_fleeting"`).
   - Promoting it (`PromoteSideChat`) turns it into a top-level session on the same ID (`Lineage.Kind = "root"`, `ParentSessionID = ""`, `ForkedFromID = parent`), keeping its history. Nothing is recreated or copied.
3. **Built-in schedulers (`SchedulerModule`)**:
   - `Goal` (autonomous completion bounded by turns, tokens, or time), `Orchestrator` (planner and executor relay), and `Swarm` (workers coordinating on a message board, with optional worktree isolation) plug into turn hooks (`BeforeTurnStart`, `OnApprovalRequest`, `OnStepObserved`, `OnTurnSettled`) in a fixed priority order.
4. **Scheduled tasks**:
   - Schedules are `fixed_time`, `once`, `interval` (at least 60 s), or `webhook` (authenticated, under `/api/hooks`). Each run either starts a new thread or continues a bound session.
   - One timer is armed for the next due task, in steps of at most 1 minute so wall-clock time is caught up after system sleep. There is no polling loop.
5. **Device placement**:
   - New tasks run on this device by default, and an explicitly chosen device stays chosen. An automatic placement request filters connected devices by every requested attribute and label, then checks memory, workspace access, and disk space. Among those that qualify it picks the fewest running turns, then this device, then the lowest stable peer ID. If none qualify the task reports a placement failure. A bound session keeps its device.
6. **One capability layer for MCP and CLI**:
   - `ctrlmcp.Gateway` declares every tool once (`name`, `domain`, `action`, `risk`, `cli_exposed`, `input_schema`). Session MCP tools are named `<domain>_<action>` with `snake_case` parameters; the CLI exposes the same set as `kong <domain> <action>` and stdio `kong mcp`, both through `capability.list` / `capability.invoke` on `kongd`.
   - Families: `session_*`, `schedule_*`, `worktree_*`, `device_*`, `remote_exec`, and the scheduler-only `plan_*`, `goal_complete`, and `swarm_*`. Root sessions get the cross-session tools; side chats, swarm members, and sessions with thread reading get read-only `session_list`, `session_read`, and `session_search`. Scheduler tools exist only while their mode is active, and cross-session writes stay limited to root sessions.
   - Risk tiers are `read`, `write`, and `confirm`. `confirm` (`session_delete`, `schedule_delete`, and `session_update` when it raises `runtime_mode`) needs the user's approval: a pending request in MCP, a prompt or `--yes` in the CLI.
7. **Automated turns and system events**:
   - Turns Kong starts on its own (wakeups, cross-session messages and handoffs, worktree handoffs, scheduler relays, new-thread scheduled runs) carry a `<kong_system_event>` envelope and render as notification rows, never as user bubbles. They skip translation.
   - While the target is busy they wait in `PendingSystemEvents`, separate from the user's `QueuedTurns`, and drain together as one wakeup turn.
   - `session_start` with `wake_when_done` keeps the watcher in `Lineage.WakeParentSessionID` until the parent's wakeup turn dispatches, including across server restarts (`ReconcilePendingSessionWakes`).
8. **Session families**:
   - Root sessions linked by `SpawnedBySessionID`, `ForkedFromID`, or `WakeParentSessionID` group under their top visible ancestor in the sidebar. Manual grouping is stored as ID overrides (`SidebarSessionGroups`) without changing lineage. Settling a parent settles its grouped active children together, with an undo toast.

## 3. Session Services and Idle Reclamation

Session services are long-running processes owned by one session but detached from the provider process tree. Agents create them with the `service_start` capability and manage them with `service_list`, `service_stop`, and `service_logs`; the UI reads `agent.services.list` and uses `agent.services.stop` / `agent.services.logs`. Each service keeps its own PID, port, command, state, and log file.

- **Reclamation boundary**: provider idle reclamation may stop only the provider process tree. Detached session services survive it with their processes, ports, and logs intact.
- **Warm pin**: an unmanaged TCP listener anywhere inside the provider process tree or its process group, including a direct child that also serves as an MCP endpoint and a backgrounded dev server reparented to launchd/init, sets `PinnedByService`; the provider stays warm for that session even when no turn is running. The probe covers privileged ports and is tri-state: a found listener pins the provider, a completed scan with no listener is safe to reclaim, and an unavailable process table or listener scan is treated like a live service so a failed probe never kills work. Codex and Antigravity re-check pins every 30 seconds and clear them once the listener exits, so a stopped service does not block later retention or updates. A live Claude Code `/loop` cron job also keeps the process warm so scheduled work can fire. Managed running services are counted in `ActiveServiceCount`.
- **Runtime replacement**: idle, extension-change, auth-change, binary-update, and forced provider restarts defer when a service pin is present. Antigravity recycles defer per shared client, and Codex projects the shared app-server pin onto its active sessions. Explicit app shutdown still terminates provider child processes; use `service_start` for processes that must survive Kong.
- **Restart adoption**: a Kong Server restart re-adopts detached services from their persisted records instead of terminating or orphaning them. Records whose owning session no longer exists are stopped and removed during startup reconciliation.
- **Archive and removal**: explicit session archive, upstream-thread archive, and project removal stop that session's managed services before the provider session closes. Automatic archive still refuses sessions with live services.
- **Update safety**: a pending server update counts sessions with a service pin or background tasks as busy, so it prompts the user instead of restarting silently. Detached services survive the restart and do not block it.
- **Visibility**: the thread-details card lists managed services for the session with state, port, command tail, stop control, and an expandable log tail.

## 4. Hard Invariants & Non-Goals

- **One driver contract**: every engine runs turns, setup, steering, interrupts, history, forking, skills, compaction, handoff, status, binaries, auth, and external session import only through `ProviderDriver` / `ProviderSession` and narrow optional interfaces. UI asks `ProviderCapabilities`, never engine names. Vendor SDK imports outside their driver package are blocked by `archlint` in production and test code.
- **One local history store**: non-Codex engines share one persisted history store (`engine_session_state`, keyed by namespace and session) and read turns through `HistoryProvider.LoadPersistedTurns`. External CLI sessions are materialized into Kong's store at import time; active turns never scrape native transcript files.
- **Unified provider RPCs**: engine lifecycle, status, auth, binaries, models, skills, and imports go through `provider.*` methods and the `provider_status_changed` / `provider_binary_changed` events. Engine-prefixed RPCs are not allowed.
- **One busy rule**: a session is busy while it has a running turn, a background task, or a pending wakeup (`Session.HasActiveWork`). Retention, worktree guards, scheduler liveness, and provider replacement read this same state; retention also waits while the session or a family member has live session services.
- **Service survival**: provider idle reclamation reclaims only the provider process tree; detached session services survive it, and an unmanaged listener pins the provider warm.
- **Engine-scoped failure**: when a shared provider process exits, only that engine's sessions lose their turn; other engines keep running.
- **One settlement path**: every engine settles completed and background-drained turns through the shared kernel (`ScheduleTurnSettled`, `DrainNextQueuedTurn`), so queued follow-ups and parent wakeups behave the same everywhere. Startup reconciles pending session wakes and swarms.
- **No duplicate scheduler prompts**: Goal continuation and Swarm `@mention` wakeups use event-sequence watermarks, so a settled turn cannot trigger the same prompt twice.
- **Retention waits for the family**: automatic archiving of a settled session waits while any hidden descendant or grouped child still has active work, a live session service, a queued prompt, or an open input request. Explicit archive, project removal, upstream archive, and delete stay recursive, and all stop the affected sessions' services first.
- **Timeline order**: items keep execution order. Between pieces of assistant prose, contiguous thoughts and tool steps fold into one collapsible work block (`BuildAgentTimelineGroups`); a span without tools shows as a thinking block.
- **Providers stay out of tests**: automated tests never start live Claude Code, Codex, or ACP processes. They use fake executables, injected transport responses, or offline NDJSON replays under `third_party/*-sdk-go/**/testdata/replay/`, recorded by hand with `script/record-{claude,codex,acp}-replay`.
