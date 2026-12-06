package agentproto

import "testing"

func TestSessionDropProviderThreadByNativeID(t *testing.T) {
	newSession := func() *Session {
		sess := &Session{ID: "sess-fork", UserSelection: ExecutionProfile{Driver: DriverClaude, ProviderInstanceID: "claude:default"}}
		sess.BindProviderThread(DriverCodex, "", "", "codex-thread", 1)
		sess.BindProviderThread(DriverClaude, "claude:default", "", "claude-dangling", 2)
		return sess
	}

	t.Run("dropping the active binding activates the previous one", func(t *testing.T) {
		sess := newSession()
		if !sess.DropProviderThreadByNativeID("claude-dangling") {
			t.Fatal("expected the dangling binding to be dropped")
		}
		if sess.HasNativeThreadID("claude-dangling") || len(sess.ProviderThreads) != 1 {
			t.Fatalf("unexpected bindings after drop: %+v", sess.ProviderThreads)
		}
		if got := sess.ActiveNativeThreadID(); got != "codex-thread" {
			t.Fatalf("ActiveNativeThreadID() = %q, want codex-thread", got)
		}
	})

	t.Run("dropping an inactive binding keeps the active one", func(t *testing.T) {
		sess := newSession()
		if !sess.DropProviderThreadByNativeID("codex-thread") {
			t.Fatal("expected the codex binding to be dropped")
		}
		if got := sess.ActiveNativeThreadID(); got != "claude-dangling" {
			t.Fatalf("ActiveNativeThreadID() = %q, want claude-dangling", got)
		}
	})

	t.Run("unknown or empty IDs drop nothing", func(t *testing.T) {
		sess := newSession()
		if sess.DropProviderThreadByNativeID("missing") || sess.DropProviderThreadByNativeID("  ") {
			t.Fatalf("unexpected drop: %+v", sess.ProviderThreads)
		}
		if len(sess.ProviderThreads) != 2 {
			t.Fatalf("expected both bindings intact, got %+v", sess.ProviderThreads)
		}
	})

	t.Run("dropping the only binding leaves the session unbound", func(t *testing.T) {
		sess := &Session{ID: "sess-single"}
		sess.BindProviderThread(DriverClaude, "claude:default", "", "only-thread", 1)
		if !sess.DropProviderThreadByNativeID("only-thread") || sess.ActiveNativeThreadID() != "" || len(sess.ProviderThreads) != 0 {
			t.Fatalf("expected an unbound session, got active=%q bindings=%+v", sess.ActiveNativeThreadID(), sess.ProviderThreads)
		}
	})
}
