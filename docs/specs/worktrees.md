# Git Worktree Engine & Workspace Lifecycle

- **Status**: Active
- **Domain**: Isolated Git worktree creation, caching, mid-session handoff, and cleanup

## 1. Code Ownership

- **Worktree Engine & APFS Cache**: [manager.go](../../internal/agentsvc/worktree/manager.go)
- **Session Launch, Sync & MCP Handoff**: `internal/agentsvc/worktree_*.go`
- **Composer, Setup Card & Settings UI**: [controls.go](../../internal/ui/chat/worktree/controls.go), [worktrees.go](../../internal/ui/settings/worktrees.go)

## 2. Architecture & State Boundaries

1. **Single Shared Worktree Engine**:
   - Interactive chat sessions, `Swarm` workers, scheduled tasks, and Creation Mode share `internal/agentsvc/worktree`.
   - All project setup scripts and cleanup rules live in Kong project/global settings; Kong does not read third-party repo-root config files (`t3.json`, `.kong.json`).
2. **Fast Creation With Safe Fallback**:
   - On macOS APFS, clean-tree copy-on-write caches (`unix.Clonefile` + index stat refresh, bounded per repository) provide near-instant checkout; non-APFS volumes or ineligible states fall back transparently to parallel `git worktree add`.
3. **Interruptible Five-Stage Setup Pipeline**:
   - New worktree sessions stream progress across `Fetch -> Checkout -> Submodules -> Setup Script -> Start Agent`.
   - Users can **Cancel** at any stage (rolling back the created directory and restoring the composer draft) or choose **Work locally** to run immediately in the main checkout.
4. **Mid-Session Workspace Handoff**:
   - Switching an existing session into a worktree—via the branch picker or the built-in MCP tools (`kong_worktree_status`, `kong_worktree_handoff`, injected only for local Git sessions not yet inside a worktree)—uses `TransitionCreateWithHandoff` so all engines preserve one continuous Kong session.

## 3. Hard Invariants & Non-Goals

- **Busy sessions**: Switching a session's worktree, guarding a checkout, or removing a worktree uses the same rule as the sidebar: a running turn, a running background task, or a pending background wakeup. The protected directory is the checkout that work actually uses—worktree lease, explicit worktree path, or project root—and a running provider keeps protecting the directory it is executing in until a handoff takes effect. A busy session protects its own checkout, not other checkouts used by its parent or children.
- **Owned worktree removal**: Archiving or deleting the last known occupant sends worktree removal to the server that owns the session, never unconditionally to the local server. Automatic cleanup resolves nested project roots to their real checkout and skips a worktree that still has occupants; every removal re-checks active work, and `force` is permission to discard configured untracked or ignored files, not permission to interrupt active work.
- **Workspace-change coherence**: Rebinding a session to a different checkout updates its worktree path and lease together, so the next turn cannot drift back to the previous lease; unsaved user edits are still checked before any destructive change.
- **Never silently discard uncommitted user edits**: Automatic archive/PR cleanup, orphan recovery, and cancellation rollback check dirty-tree status first and refuse unforced deletion when uncommitted changes exist. Ordinary commits and pushes remain available while a checkout is busy; only operations that switch or refresh the checkout wait.
- **Event-driven branch and PR sync**: Branch and PR status refresh only on explicit Git actions, turn boundaries, window focus, or lightweight active-session `.git/worktrees/<name>/HEAD` file watches (suspended when hidden or idle; 0 background `git` polling loops).
- **Non-Goals**: No non-Git VCS abstraction layer (`jj`, `hg`, `svn`).
