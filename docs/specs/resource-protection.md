# Session CPU & Memory Resource Protection

- **Status**: Active
- **Domain**: Per-session process attribution, host pressure monitoring, and runaway-process recovery across macOS and Windows

## 1. Code Ownership

- **Native Sampler, FD Markers & Pressure Watchers**: [sampler.go](../../internal/resourcediag/sampler.go), [proctable_darwin.go](../../internal/resourcediag/proctable_darwin.go), [proctable_windows.go](../../internal/resourcediag/proctable_windows.go), [sampler_darwin.go](../../internal/resourcediag/sampler_darwin.go), [sampler_windows.go](../../internal/resourcediag/sampler_windows.go), [session_markers.go](../../internal/resourcediag/session_markers.go), [sampler_pressure_darwin.go](../../internal/resourcediag/sampler_pressure_darwin.go), [recorder.go](../../internal/resourcediag/recorder.go)
- **Session Enforcement & Diagnostic Turn Recovery**: `internal/agentsvc/resource_protection*.go`, [resource_signal_darwin.go](../../internal/kongd/resource_signal_darwin.go), [resource_signal_windows.go](../../internal/kongd/resource_signal_windows.go)
- **Timeline & Settings UI**: [agent_resource_diagnosis_timeline.go](../../agent_resource_diagnosis_timeline.go), [resource_protection_settings.go](../../resource_protection_settings.go), [settings.go](../../settings.go)

## 2. Architecture & State Boundaries

1. **Evidence-Backed Session Attribution**:
   - Kong attributes CPU time and memory (`phys_footprint` on macOS, private working/commit bytes via `K32GetProcessMemoryInfo` on Windows) only to processes with verified session ownership: direct Kong-spawned session children, agent-bound Kong terminals, and (on macOS) shared-daemon tool shells holding an open descriptor to the session's private marker file.
   - Shared engine daemons (`codex app-server`, `agy` ACP), `kongd` itself, standalone user terminals, and unverified PIDs are excluded from per-session budgets; `(PID, start_time)` pairs guard against PID reuse.
2. **Event-Coalesced Host Sampling (`internal/resourcediag`)**:
   - One shared worker per execution host subscribes to native memory-pressure events (macOS kernel dispatch source or Windows `LowMemoryResourceNotification` wait handle + `GlobalMemoryStatusEx`) and wakes on active turn/tool events, running bounded ~2s batch passes only while tracked session work is live.
   - Process-table reads use native APIs (`sysctl`/`libproc` on macOS, `/proc` on Linux, `CreateToolhelp32Snapshot` + `NtQueryInformationProcess` on Windows), never `ps` or PowerShell subprocesses.
3. **Observe vs. Enforce Modes & Targeted Recovery**:
   - Budgets configure sustained CPU (`100%` = one logical core) and memory defaults per host with optional per-session overrides, plus optional single-process limits on calibrated macOS launchers.
   - In `enforce` mode, exceeding a budget pauses **only** the offending session's turn, background tools, and queue, terminating verified owned processes (`SIGTERM`/`SIGKILL` on macOS, `TerminateProcess` on Windows) while sibling sessions continue uninterrupted.
   - Once usage drops, Kong resumes the same native session ID with a single read-only diagnostic turn; queued user prompts stay held until the diagnosis completes cleanly within budget or the user intervenes.

## 3. Hard Invariants & Non-Goals

- **Zero idle sampling and zero monitoring subprocesses**: After the last active tool/turn exits, periodic process-table timers stop completely, leaving only the blocking OS memory-pressure notification wait.
- **Idempotent recovery across restarts**: Pause state persists before diagnostic dispatch so daemon restarts never replay interrupted side-effecting commands.
