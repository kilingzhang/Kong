# Session CPU & Memory Resource Protection

- **Status**: Active
- **Domain**: Per-session process attribution, host pressure monitoring, and runaway-process recovery

## 1. Code Ownership

- **Native Sampler, Session Activity, FD Markers & Pressure Watcher**: [sampler.go](../../internal/resourcediag/sampler.go), [session_activity.go](../../internal/resourcediag/session_activity.go), [session_markers.go](../../internal/resourcediag/session_markers.go), [sampler_pressure_darwin.go](../../internal/resourcediag/sampler_pressure_darwin.go), [recorder.go](../../internal/resourcediag/recorder.go)
- **Session Enforcement, Universal Turn Stall Detection & Recovery**: `internal/agentsvc/resource_protection*.go`, [turn_stall_monitor.go](../../internal/agentsvc/turn_stall_monitor.go), [turn_stall_policy.go](../../internal/agentsvc/turn_stall_policy.go)
- **Timeline, Banners & Settings UI**: [resource_diagnosis_timeline.go](../../internal/ui/chat/resource_diagnosis_timeline.go), [timeline_steps_ui.go](../../internal/ui/chat/timeline_steps_ui.go), [resource_protection.go](../../internal/ui/settings/resource_protection.go)

## 2. Architecture & State Boundaries

1. **Evidence-Backed Session Attribution**:
   - Kong attributes CPU time and macOS `phys_footprint` memory only to processes with verified session ownership: direct Kong-spawned session children, agent-bound Kong terminals, and shared-daemon tool shells (`Codex` zsh, `Antigravity` hooks) holding an open file descriptor to the session's private `(dev, inode)` marker file.
   - Shared engine daemons (`codex app-server`, `agy` ACP), `kongd` itself, standalone user terminals, and unverified PIDs are excluded from per-session budgets; `(PID, start_time)` pairs guard against PID reuse.
2. **Event-Coalesced Host Sampling (`internal/resourcediag`)**:
   - One shared worker per execution host subscribes to macOS kernel memory-pressure notifications (`normal`, `warning`, `critical`) and wakes on active turn/tool lifecycle events, running bounded ~2s batch passes only while tracked session work is live.
   - Process-table reads use native `libproc` APIs (`sampler_darwin.go`), never `/bin/ps` subprocesses.
3. **Observe vs. Enforce Modes & Targeted Recovery**:
   - Budgets configure sustained CPU (`100%` = one logical core) and `phys_footprint` memory defaults per host with optional per-session overrides, plus optional single-process kernel hard limits on calibrated tool launchers.
   - In `enforce` mode, exceeding a budget (with re-sample confirmation, or immediate action under `critical` host memory pressure) pauses **only** the offending session's turn, background tools, and queue while sibling sessions continue uninterrupted.
   - Once usage drops, Kong resumes the same native session ID with a single read-only diagnostic turn; queued user prompts stay held until the diagnosis completes cleanly within budget or the user intervenes.

## 3. Universal Turn Stall Detection

1. **Engine-Agnostic Monitor & Activity Fusion**:
   - `turnStallMonitor` tracks every active turn across all drivers (`Antigravity`, `Codex`, `Claude`, `ACP`, `Pi`, `Fake`). Non-progress metadata updates (such as token usage) do not reset silence timers.
   - `Recorder.SessionActivity(sessionID)` summarizes PID-tree structure hash, memory stability, `SingleCoreSpinFor` (`85%–115%` top process CPU with `<=125%` tree total while tree and footprint stay unchanged), and `IdleHungFor` (`<1%` total CPU).
   - For Antigravity turns, the monitor also checks open foreground/background task log size/modtime and async child step progression (`MaxStepIdx`).
2. **Two-Stage Warning, Auto-Stop & User Snooze**:
   - High-confidence process stalls (`single_core_spin`, `idle_process`) warn at `5m` and auto-stop at `45m`.
   - Channel silence (`channel_silent`, no open tools) warns at `10m` and auto-stops at `45m`; general silent execution with open tools (`silent_output`) warns at `10m` and auto-stops at `60m`.
   - Clicking **Keep waiting (+30m)** calls `agent.turn.extend_stall` -> `Service.ExtendTurnStall`, snoozing warnings and shifting the deadline by 30 minutes for both active turns and detached Antigravity background tasks.

## 4. Hard Invariants & Non-Goals

- **Zero idle sampling**: After the last active tool/turn exits, periodic process-table timers and the turn stall loop stop completely, leaving only the passive OS memory-pressure subscription.
- **Idempotent recovery across restarts**: Pause state persists before diagnostic dispatch so daemon restarts never replay interrupted side-effecting commands.
