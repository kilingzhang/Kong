# Git Worktree Engine & Workspace Lifecycle

- **Status**: Active
- **Domain**: Isolated Git worktree creation, fast checkout, mid-session handoff, and cleanup

## 1. Code Ownership

- **Worktree engine, leases, fast checkout cache**: [manager.go](../../internal/agentsvc/worktree/manager.go), [checkout_cache.go](../../internal/agentsvc/worktree/checkout_cache.go), [manager_reclaim.go](../../internal/agentsvc/worktree/manager_reclaim.go), [settings.go](../../internal/agentsvc/worktree/settings.go)
- **Session launch, setup, sync, cleanup, MCP handoff**: `internal/agentsvc/worktree_*.go` ([worktree_launch.go](../../internal/agentsvc/worktree_launch.go), [worktree_setup_controls.go](../../internal/agentsvc/worktree_setup_controls.go), [worktree_cleanup.go](../../internal/agentsvc/worktree_cleanup.go), [worktree_mcp.go](../../internal/agentsvc/worktree_mcp.go))
- **Setup stages (wire types)**: [worktree_setup_types.go](../../internal/agentproto/worktree_setup_types.go)
- **Composer, setup card, orphan removal, settings UI**: `internal/ui/chat/worktree`, [worktrees.go](../../internal/ui/settings/worktrees.go)

## 2. Architecture & State Boundaries

1. **One worktree engine per server**:
   - Interactive sessions, room members' own copies (origin `room`, [hive.md](hive.md) 4.5), and scheduled tasks all create worktrees through `internal/agentsvc/worktree`, owned by `kongd`. Creation Mode keeps its own build workspace (see [creation-and-observability.md](creation-and-observability.md)).
   - Setup scripts and cleanup rules live in Kong's global and per-project worktree settings in `<StateDir>/kong.db`. The setup script is the project script marked `RunOnWorktreeCreate`.
   - Kong reads `scripts` from a repository's `t3.json` and `package.json` only to list them as project scripts in the UI (bounded file size, no subprocess). It never runs them on its own.
2. **Fast checkout with a safe fallback**:
   - On macOS APFS, a copy-on-write checkout cache (`unix.Clonefile` plus an index stat refresh) makes clean checkouts near instant. It keeps at most 3 entries per repository and evicts repositories unused for 30 days.
   - Other volumes, older Git, or ineligible repository state fall back to `git worktree add`.
3. **Interruptible five-stage setup**:
   - New worktree sessions report `fetch -> checkout -> submodules -> setup-script -> agent` (`WorktreeSetupStageOrder`).
   - Until the first turn is dispatched, **Cancel** rolls back the created worktree and branch, deletes the still-empty session, and returns the prompt so the composer can restore it (`CancelWorktreeSetupResult`). **Work locally** starts the turn in the main checkout instead. Dispatch is claimed atomically, so neither action can delete a worktree the first turn already uses or dispatch that turn twice.
4. **Mid-session handoff**:
   - Moving a running conversation into a worktree, from the branch picker or the MCP tools `worktree_status` / `worktree_handoff`, keeps one continuous Kong session on every engine (`TransitionCreateWithHandoff`). `worktree_handoff` is hidden once a session is already inside a worktree.

## 3. Hard Invariants & Non-Goals

- **One busy rule**: a checkout is busy while any session using it has a running turn, a running background task, or a pending background wakeup (`Session.HasActiveWork`). Switching a session's checkout, checking out a branch, and removing a worktree all use this rule. A busy session protects the checkout it actually runs in (worktree lease, explicit worktree path, or project root), not the checkouts of its parent or children.
- **Owned removal**: removing a worktree goes to the server that owns the session (`worktree.remove` on that server), never unconditionally to the local server. Every removal re-checks active work first. `force` only allows discarding untracked or ignored files; it never interrupts active work.
- **Never silently discard user edits**: automatic cleanup (archive, delete, merged PR, orphan recovery) checks the dirty-tree rule first and keeps a dirty worktree unless the user explicitly forces deletion. Commits and pushes stay available while a checkout is busy; only operations that switch or rewrite the checkout wait.
- **Path and lease change together**: rebinding a session to another checkout updates its worktree path and lease in one patch, so the next turn cannot drift back to the old lease.
- **Reclaim never touches live paths**: reclaiming stale leases skips any path a live lease still uses, and a blank task-folder root lists and removes nothing.
- **No background Git polling**: branch and change status refresh after Kong's own Git actions, at turn boundaries, and when a view asks for them (cached per repository). Branch names sync by reading `.git/HEAD` directly, without spawning `git`.
- **Non-goals**: no non-Git version control (`jj`, `hg`, `svn`), and no automatic execution of scripts declared in repository files.
