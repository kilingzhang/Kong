# Session CPU & Memory Resource Protection

- **Status**: Active
- **Domain**: Per-session process attribution, host pressure monitoring, runaway-process recovery, and turn stall detection on macOS and Windows

## 1. Code Ownership

- **Sampler, attribution, markers, pressure, limits**: `internal/resourcediag` ([recorder.go](../../internal/resourcediag/recorder.go), [sampler.go](../../internal/resourcediag/sampler.go), [protection.go](../../internal/resourcediag/protection.go), [session_markers.go](../../internal/resourcediag/session_markers.go), [session_activity.go](../../internal/resourcediag/session_activity.go), [tool_launch.go](../../internal/resourcediag/tool_launch.go), `proctable_*.go`, `sampler_*.go`)
- **Session enforcement and recovery**: [resource_protection.go](../../internal/agentsvc/resource_protection.go), [resource_protection_types.go](../../internal/agentproto/resource_protection_types.go), [internal/kongd/resource_protection.go](../../internal/kongd/resource_protection.go)
- **Turn stall detection**: [turn_stall_monitor.go](../../internal/agentsvc/turn_stall_monitor.go), [turn_stall_policy.go](../../internal/agentsvc/turn_stall_policy.go), Antigravity probes in [stall_probe.go](../../internal/agentsvc/antigravity/stall_probe.go)
- **UI**: [resource_protection.go](../../internal/ui/settings/resource_protection.go) (settings), timeline and banner rendering in `internal/ui/chat`, Kong's own usage in [tray_resources.go](../../internal/ui/shell/tray_resources.go)

## 2. Architecture & State Boundaries

1. **Evidence-backed attribution**:
   - CPU time and memory (`phys_footprint` on macOS, private bytes via `K32GetProcessMemoryInfo` on Windows) count against a session only for processes it verifiably owns: children Kong spawned for that session, agent-bound Kong terminals, and, on macOS, tool processes of shared engines (Codex, Antigravity) that hold an open descriptor to the session's private marker file.
   - Shared engine daemons, `kongd` itself, user terminals, and unverified PIDs never count. A `(PID, start time)` pair guards against PID reuse.
2. **One event-driven sampler per server**:
   - A single `Recorder` worker owns all sampling. It wakes on turn and tool events (batched over 250 ms) and on OS memory pressure (a kernel dispatch source on macOS, a memory resource notification plus `GlobalMemoryStatusEx` on Windows).
   - Cadence: every 2 s while a budget-protected session has live work or the host is under pressure; every 15 s while turns run or settle (1 minute after the last one ends); otherwise no periodic sampling at all.
   - Process tables come from native APIs (`libproc`/`sysctl` on macOS, `/proc` on Linux, Toolhelp and `NtQueryInformationProcess` on Windows), never from `ps` or PowerShell.
3. **Modes, budgets, and targeted recovery**:
   - Each host has a mode (`off`, `observe`, `enforce`) with sustained CPU (`100%` = one logical core, over a window) and memory budgets, plus optional per-session overrides.
   - On macOS, compatible tools can also get hard per-process limits (address space, CPU seconds) installed by Kong's `resource-exec` launcher before exec.
   - In `enforce` mode, exceeding a budget affects only that session: its turn moves through `interrupting -> rechecking -> diagnosing`, its verified owned processes are terminated, and its queued prompts are held inside the protection record. Other sessions keep running.
   - Once usage drops, Kong resumes the same provider thread with one read-only diagnostic turn. Held prompts are released (`released`) only when that turn completes, its answer approves recovery, and a fresh sample confirms usage is back within budget. Otherwise the session stays `paused` for the user to review.

## 3. Turn Stall Detection

- `turnStallMonitor` tracks every active turn on every engine. Token-usage or other metadata updates do not count as progress.
- `SessionActivity` adds process evidence: a single-core spin (top process `85-115%` CPU, tree total at most `125%`, tree and memory unchanged) or an idle hang (under `1%` total CPU). For Antigravity it also checks task log growth and child step progress (`MaxStepIdx`).
- Thresholds (warn, then auto-stop): process evidence (`single_core_spin`, `idle_process`) 5 min, then 45 min; channel silence with no open tools (`channel_silent`) 10 min, then 45 min; silent execution with open tools (`silent_output`) 10 min, then 60 min; detached background commands 10 min, then 45 min.
- A planned sleep is not a stall: while an agent's `sleep` item runs (Codex Persistent's `clock.sleep`), the clock pauses until its stated end plus one minute, capped at 12 h. The clock also pauses while the turn waits on the user.
- **Keep waiting** (`agent.turn.extend_stall`, `Service.ExtendTurnStall`) snoozes the warning and moves the deadline, 30 min by default (1 min to 4 h), for active turns and detached background tasks alike.

## 4. Hard Invariants & Non-Goals

- **Zero idle work**: when no turn or protected job is live, the process sampler and the stall loop (15 s ticks) both stop. Only the passive OS memory-pressure subscription remains.
- **Only the offending session pays**: enforcement never interrupts sibling sessions, the shared engine process, or `kongd`.
- **Recovery is restart-safe**: the protection record (phase, held queue, diagnostic turn ID) is saved with the session, so a server restart resumes the incident instead of replaying interrupted commands.
- **Kong's own usage is separate**: the menu bar panel samples only the local Kong app and Kong Server processes, only while the panel is visible. It starts nothing and sends no sampling requests.
- **Non-goals**: no attribution by process name guessing, and no per-session budgets for shared daemons.
