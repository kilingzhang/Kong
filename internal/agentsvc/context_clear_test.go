package agentsvc

import (
	"context"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// newClearContextService returns a Claude session whose one earlier turn
// talked about the old topic, with stand-in Claude and Antigravity engines.
func newClearContextService(t *testing.T) (*Service, agentproto.Session, *crossEngineSteerMockDriver, *crossEngineSteerMockDriver) {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	claudeDrv := &crossEngineSteerMockDriver{name: agentproto.DriverClaude, autoComplete: true}
	acpDrv := &crossEngineSteerMockDriver{name: agentproto.DriverACP, autoComplete: true}
	svc.RegisterDriver(claudeDrv)
	svc.RegisterDriver(acpDrv)
	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude, Model: "claude-opus-4-6"})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).UnixMilli()
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "claude-thr-old", old)
		st.MessageCount = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	saveClearContextHistory(svc, sess.ID, clearContextTurn("turn-old", old, "Plan the OLD TOPIC"))
	return svc, sess, claudeDrv, acpDrv
}

func clearContextTurn(id string, startMs int64, prompt string) agentproto.HydrateTurn {
	return agentproto.HydrateTurn{TurnID: id, Status: "completed", StartedAtMs: startMs, Items: []agentproto.TurnItem{
		{ID: id + "-u", Kind: "user", Text: prompt, StartedAtMs: startMs},
		{ID: id + "-a", Kind: "assistant", Text: "Noted.", StartedAtMs: startMs + 50},
	}}
}

func saveClearContextHistory(svc *Service, sessionID string, turns ...agentproto.HydrateTurn) {
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, sessionID, PersistedSessionHistory{SessionID: sessionID, Turns: turns})
}

// runClearContextTurn starts a turn and waits for it to settle.
func runClearContextTurn(t *testing.T, svc *Service, sessionID, prompt string) {
	t.Helper()
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sessionID, prompt, agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for svc.hasActiveOrStartingTurn(sessionID) {
		if time.Now().After(deadline) {
			t.Fatalf("turn %q did not settle", prompt)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// What is left of the turn still writes to the chat's history.
	svc.sched.schedWG.Wait()
}

func startedHandoffs(drv *crossEngineSteerMockDriver) []*agentproto.HandoffBundle {
	drv.mu.Lock()
	defer drv.mu.Unlock()
	return append([]*agentproto.HandoffBundle(nil), drv.startedHandoffs...)
}

// Clearing the context (a bot's New chat, or session_update clear_context)
// means the model never sees the earlier conversation again: the next turn
// opens fresh, and a later engine switch hands on only what came after the
// clear.
func TestClearedContextIsNeverHandedToAModelAgain(t *testing.T) {
	svc, sess, claudeDrv, acpDrv := newClearContextService(t)
	if _, err := svc.ClearSessionContext(context.Background(), sess.ID); err != nil {
		t.Fatal(err)
	}
	runClearContextTurn(t, svc, sess.ID, "Hello again")
	if hs := startedHandoffs(claudeDrv); len(hs) != 1 || hs[0] != nil {
		t.Fatalf("the first turn after the clear got handoffs %+v, want one turn with none", hs)
	}

	now := time.Now().UnixMilli()
	saveClearContextHistory(svc, sess.ID,
		clearContextTurn("turn-old", now-time.Hour.Milliseconds(), "Plan the OLD TOPIC"),
		clearContextTurn("turn-new", now, "Now the NEW TOPIC"))
	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{Engine: agentproto.EngineAntigravity, Model: "gemini-4-neon"}); err != nil {
		t.Fatal(err)
	}
	runClearContextTurn(t, svc, sess.ID, "Carry on")
	hs := startedHandoffs(acpDrv)
	if len(hs) != 1 || hs[0] == nil {
		t.Fatalf("the engine switch got handoffs %+v, want one", hs)
	}
	if !strings.Contains(hs[0].Instruction, "NEW TOPIC") || strings.Contains(hs[0].Instruction, "OLD TOPIC") {
		t.Fatalf("the engine switch handed on:\n%s\nwant the turn after the clear only", hs[0].Instruction)
	}
}

// Moving a bot to another folder opens a new provider thread there but keeps
// the conversation: the next turn is handed it.
func TestNewProviderThreadWithoutClearingKeepsTheConversation(t *testing.T) {
	svc, sess, claudeDrv, _ := newClearContextService(t)
	if _, err := svc.dropProviderThreads(sess.ID, false); err != nil {
		t.Fatal(err)
	}
	runClearContextTurn(t, svc, sess.ID, "Hello from the new folder")
	hs := startedHandoffs(claudeDrv)
	if len(hs) != 1 || hs[0] == nil || !strings.Contains(hs[0].Instruction, "OLD TOPIC") {
		t.Fatalf("handoffs %+v, want the conversation so far", hs)
	}
}
