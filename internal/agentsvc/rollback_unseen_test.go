//go:build !ios && !android

package agentsvc

import (
	"context"
	"testing"

	"kong/internal/agentproto"
)

// Antigravity, then OpenCode, then Antigravity again. Undoing the third message also removes the
// handoff that told Antigravity about OpenCode's turn, which is still on screen.
func TestRollbackHandsOverKeptTurnsTheAgentHasNotSeen(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude})
	if err != nil {
		t.Fatal(err)
	}
	turn := func(id string, at int64) agentproto.HydrateTurn {
		return agentproto.HydrateTurn{TurnID: id, Status: "completed", StartedAtMs: at,
			Items: []agentproto.TurnItem{{ID: "u-" + id, Kind: "user", Text: id, StartedAtMs: at}}}
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:opencode", "oc-thr", 2000)
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "claude-thr", 1000)
		st.MessageCount = 3
	}); err != nil {
		t.Fatal(err)
	}
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sess.ID, PersistedSessionHistory{SessionID: sess.ID, ThreadID: "claude-thr",
		Turns: []agentproto.HydrateTurn{turn("one", 1000), turn("three", 3000)}})
	svc.saveLocalHistory(LocalHistoryNamespaceACP, sess.ID, PersistedSessionHistory{SessionID: sess.ID, ThreadID: "oc-thr",
		Turns: []agentproto.HydrateTurn{turn("two", 2000)}})
	svc.RegisterDriver(&keepThreadDriver{crossEngineSteerMockDriver{name: agentproto.DriverClaude}})

	res, err := svc.RollbackSession(context.Background(), sess.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Session.ActiveNativeThreadID() != "claude-thr" {
		t.Fatalf("the agent's own thread must survive, got %+v", res.Session.ProviderThreads)
	}
	ph := res.Session.PendingHandoff
	if ph == nil || ph.ToEngine != agentproto.EngineClaude || !ph.ReturningToExisting {
		t.Fatalf("pending handoff = %+v", ph)
	}
	cur, p, _ := svc.store.FindSession(sess.ID)
	turns, _ := svc.collectSessionTurnsForHandoff(context.Background(), cur, p, ph.ToEngine, ph.ReturningToExisting)
	if len(turns) != 1 || turns[0].TurnID != "two" {
		t.Fatalf("handed over %+v, want only turn two", turns)
	}
}

type keepThreadDriver struct{ crossEngineSteerMockDriver }

func (*keepThreadDriver) CutHistory(_ agentproto.Session, hist PersistedSessionHistory, keep int) (PersistedSessionHistory, bool) {
	hist.Turns = hist.Turns[:keep]
	return hist, true
}
