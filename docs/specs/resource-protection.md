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
- **A Bot never times out**: its chat, its helpers, and their subagents and background commands get the warning and no stop, on every engine (`Session.NeverTimesOut`, `Service.NeverTimesOut`). Nobody sits beside a Bot to start it again. The warning in its chat has **Stop** for work that really hangs.
- A planned sleep is not a stall: while an agent's `sleep` item runs (Codex Persistent's `clock.sleep`), the clock pauses until its stated end plus one minute, capped at 12 h. The clock also pauses while the turn waits on the user.
- **Keep waiting** (`agent.turn.extend_stall`, `Service.ExtendTurnStall`) snoozes the warning and moves the deadline, 30 min by default (1 min to 24 h), for active turns and detached background tasks alike. The arrow on the button offers other waits and one of the user's own, and the button then repeats the last choice (`keepWaitingMinutes`). A wait never ends in a stop: the warning comes back first and stands for a third of the auto-stop time (15 to 20 min) before Kong stops anything. This also moves the 45 min limit on a detached task's whole run and Antigravity's silent-prompt timeout.

## 4. Hard Invariants & Non-Goals

- **Zero idle work**: when no turn or protected job is live, the process sampler and the stall loop (15 s ticks) both stop. Only the passive OS memory-pressure subscription remains.
- **Quota checks rest too**: a background check of the providers' quotas starts their own programs. It runs at the interval of `usage.limits_refresh_minutes` while agents work on the computer, and every 25 minutes otherwise ([usage_limits_refresh.go](../../internal/kongd/usage_limits_refresh.go)). A screen that shows quotas asks for itself.
- **Running work costs little too**: what grows while agents work is how often something is passed on, so each has a pace of its own, and nothing that moves builds the window for each step.
  - The first text of a reply's step goes out at once and what follows about 10 times a second ([batcher.go](../../internal/agentsvc/batcher.go)); the client shows the letters one after another in between ([DESIGN.md](../../DESIGN.md), streaming text).
  - A terminal sends each viewer its first output at once and then up to 30 pictures a second while a program prints, one per refresh of a fast display for a second after a key, the mouse, or a new size, and one a second when nobody can see it there. The app says so with `OpInView`: the terminal is behind another tab, or the window is closed, minimized, covered, or in the background ([session_mirror_env.go](../../internal/termsvc/session_mirror_env.go)). A server that does not know the message sends as before.
  - The app logs what it draws when that changes, not each time it draws ([diagnostics.go](../../internal/ui/chat/diagnostics.go)).
- **Only the offending session pays**: enforcement never interrupts sibling sessions, the shared engine process, or `kongd`.
- **Recovery is restart-safe**: the protection record (phase, held queue, diagnostic turn ID) is saved with the session, so a server restart resumes the incident instead of replaying interrupted commands.
- **Nothing outside Kong holds it for good**: every program is started through [childproc](../../internal/childproc/childproc.go), which returns within 2 seconds of the end of the program or of its time limit. A program can leave another one behind that keeps its output open (Git a file watcher, a shell profile an agent), and Go would wait for that one, past any limit. `archlint` refuses `exec.CommandContext` elsewhere. A download ends when nothing arrives for a minute, however long all of it takes ([binmgr.go](../../internal/binmgr/binmgr.go)).
- **A file search looks near the top first**: `fs.search` asks Git for the files of a project and reads the folders level by level at the same time, for 3 seconds at most, so a big folder early in the alphabet does not hide the ones after it ([fs_search.go](../../internal/kongd/fs_search.go)).
- **The server warns before its open files run out**: without any left it can start no program and open no folder. Every 10 seconds, on the tick that also drops expired clients, it counts what it has open ([open_files.go](../../internal/kongd/open_files.go)). From 80% of what the system allows until it is below 70% again, its node card says `open_files_low`: the Devices page and every chat that lives on that computer or has its files there say so. It also holds 32 files back ([fdlimit](../../internal/fdlimit/spare_unix.go)) that only a command from another device may use, so a full computer can still be looked into. Windows sets no limit that a process reaches.
- **Kong runs at normal priority**: on Windows a process takes over the priority of the one that starts it, and what a scheduled task starts gets less processor time, slow disk access and memory that is taken away first. The app and the server therefore lift themselves to what a program started by a person has ([priority_windows.go](../../internal/daemonctl/priority_windows.go)); on macOS launchd runs the server as an interactive job.
- **The server gives memory back**: chats in memory are bounded by their stored size (48 MiB), not by their number alone, and an unsaved one always stays. When the system reports that it runs short of memory, the server drops the chats and shared-folder pages it can read again and returns free memory, at most every 5 minutes ([server_memory.go](../../internal/resourcediag/server_memory.go)). Every sample in `server.jsonl` says what the server's memory is made of. `kong server memory` (`server.memory`) shows it live, and `kong server memory profile` also writes `resource-diagnostics/heap.pprof`, which names functions and sizes and no content. None of this runs on a timer.
- **Kong's own usage is separate**: the menu bar panel samples only the local Kong app and Kong Server processes, only while the panel is visible. It starts nothing and sends no sampling requests.
- **Non-goals**: no attribution by process name guessing, and no per-session budgets for shared daemons.
