package kit

import (
	"testing"

	"kong/internal/agentproto"
)

func TestResolveSessionCheckoutDisplay(t *testing.T) {
	t.Run("worktree prefers branch over hashed dir basename", func(t *testing.T) {
		got := ResolveSessionCheckoutDisplay(agentproto.Session{
			WorktreePath: "/Users/dev/.kong/worktrees/Kong/feat-voting-a1b2c3d4e5f60708",
			Branch:       "feat/voting",
		}, "main")
		if !got.IsWorktree || got.Label != "feat/voting" || got.WorktreePath == "" {
			t.Fatalf("unexpected worktree display: %+v", got)
		}
	})

	t.Run("detached worktree falls back to cross-platform basename", func(t *testing.T) {
		got := ResolveSessionCheckoutDisplay(agentproto.Session{
			WorktreePath: `D:\worktrees\game\wt-vote-1234\`,
		}, "main")
		if !got.IsWorktree || got.Label != "wt-vote-1234" {
			t.Fatalf("unexpected detached worktree display: %+v", got)
		}
	})

	t.Run("direct session uses session branch then project branch", func(t *testing.T) {
		gotSess := ResolveSessionCheckoutDisplay(agentproto.Session{Branch: "feat/local"}, "main")
		if gotSess.IsWorktree || gotSess.Label != "feat/local" {
			t.Fatalf("unexpected direct session branch display: %+v", gotSess)
		}
		gotProj := ResolveSessionCheckoutDisplay(agentproto.Session{}, "main")
		if gotProj.IsWorktree || gotProj.Label != "main" {
			t.Fatalf("unexpected project fallback display: %+v", gotProj)
		}
	})
}
