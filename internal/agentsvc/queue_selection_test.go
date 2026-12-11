package agentsvc

import (
	"context"
	"testing"

	"kong/internal/agentproto"
)

func TestQueuedTurnFollowsLatestSessionSelection(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, _, err := svc.AddProject("proj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       proj.ID,
		Engine:          agentproto.EngineCodex,
		Model:           "gpt-a",
		ReasoningEffort: "medium",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	ctx := context.Background()
	if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
		SessionID: sess.ID, Prompt: "queued", Engine: agentproto.EngineCodex, Model: "gpt-a", ReasoningEffort: "medium", RuntimeMode: agentproto.RuntimeModeFullAccess,
	}); err != nil {
		t.Fatalf("EnqueueTurn: %v", err)
	}
	if _, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{
		SessionID: sess.ID, Prompt: "scheduled", Engine: agentproto.EngineCodex, Model: "gpt-a", RuntimeMode: agentproto.RuntimeModeFullAccess, ScheduledTaskID: "task-1",
	}); err != nil {
		t.Fatalf("EnqueueTurn scheduled: %v", err)
	}
	if queued := svc.QueuedTurns(sess.ID); len(queued) != 2 {
		t.Fatalf("expected 2 queued turns, got %d", len(queued))
	}
	if _, err := svc.enqueueSchedulerWakeTurnDetailed(sess.ID, "wake", agentproto.TurnOptions{
		RuntimeMode: agentproto.RuntimeModeFullAccess, IsSchedulerTurn: true,
	}); err != nil {
		t.Fatalf("enqueueSchedulerWakeTurnDetailed: %v", err)
	}

	if _, _, err := svc.SetSessionSelectionFull(sess.ID, agentproto.SessionSelectionUpdate{
		Engine: agentproto.EngineClaude, Model: "claude-b", Effort: "high",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	}); err != nil {
		t.Fatalf("SetSessionSelectionFull: %v", err)
	}
	queued := svc.QueuedTurns(sess.ID)
	if len(queued) != 2 {
		t.Fatalf("expected 2 queued turns after selection change, got %d", len(queued))
	}
	if queued[0].Engine != agentproto.EngineClaude || queued[0].Model != "claude-b" || queued[0].ReasoningEffort != "high" {
		t.Fatalf("expected queued user turn to follow latest selection, got %+v", queued[0])
	}
	if queued[0].RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected queued user turn to follow latest runtime mode, got %+v", queued[0])
	}
	if queued[1].Engine != agentproto.EngineCodex || queued[1].Model != "gpt-a" || queued[1].RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("expected scheduled queued turn to keep its own profile, got %+v", queued[1])
	}
	wakes := svc.queue.pendingSysEvents[sess.ID]
	if len(wakes) != 1 || wakes[0].Opts.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected queued scheduler wake to follow latest runtime mode, got %+v", wakes)
	}

	updated, _, ok := svc.FindSession(sess.ID)
	if !ok || updated.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("expected session runtime mode persisted, got %+v", updated.RuntimeMode)
	}
}
