//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"kong/internal/agentproto"
)

func TestBotWorkShowInSessionsLifecycle(t *testing.T) {
	e := newCardEnv(t)
	endTurn := e.begin(t, "Build health sync")
	workID, endWork := e.startWork(t, "Implement health sync")
	endTurn()
	defer endWork()

	// Default bot work lands inside a user project (not the Bots workspace) or check project.
	sess, proj, ok := e.svc.FindSession(workID)
	if !ok {
		t.Fatalf("work session %s not found", workID)
	}
	if !sess.IsBotWork() || !sess.IsHiddenBotWork() || !sess.IsHiddenBotSession() || sess.ShowInSessions {
		t.Fatalf("unexpected initial bot work flags: bot=%q show=%v", sess.BotID, sess.ShowInSessions)
	}

	// If cardEnv started it in the Bots workspace, also create a bot work session in e.work's user project.
	if proj.IsBotWorkspace() {
		if _, _, err := e.svc.SetSessionShowInSessions(workID, true); err == nil {
			t.Fatal("expected error moving a Bots workspace session into Sessions")
		}
		created, _, err := e.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: e.work.ProjectID,
			Title:     "User project bot task",
			BotID:     e.bot.ID,
			Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: e.bot.ChatSessionID},
		})
		if err != nil {
			t.Fatalf("create user-project bot work: %v", err)
		}
		workID = created.ID
	}

	botChat, _, ok := e.svc.FindSession(e.bot.ChatSessionID)
	if !ok {
		t.Fatal("bot chat not found")
	}

	// While unmoved, the bot owns the session and may manage it without review.
	deleteArgs := json.RawMessage(fmt.Sprintf(`{"session_id":%q}`, workID))
	kongDeleteArgs := json.RawMessage(fmt.Sprintf(`{"method":"agent.session.delete","params":{"session_id":%q}}`, workID))
	if !e.svc.onlyOwnWork(botChat, "session_delete", deleteArgs) {
		t.Fatal("expected unmoved bot work to qualify for onlyOwnWork(session_delete)")
	}
	if !e.svc.onlyOwnWork(botChat, agentproto.CtrlMCPToolKongAPI, kongDeleteArgs) {
		t.Fatal("expected unmoved bot work to qualify for onlyOwnWork(kong_api)")
	}

	// Moving into Sessions makes it visible and removes automatic destructive control from the bot.
	moved, _, err := e.svc.SetSessionShowInSessions(workID, true)
	if err != nil {
		t.Fatalf("SetSessionShowInSessions(true): %v", err)
	}
	if !moved.ShowInSessions || !moved.IsBotWork() || moved.IsHiddenBotWork() || moved.IsHiddenBotSession() {
		t.Fatalf("unexpected moved session flags: %+v", moved)
	}
	if e.svc.onlyOwnWork(botChat, "session_delete", deleteArgs) {
		t.Fatal("moved session should no longer qualify for onlyOwnWork(session_delete)")
	}
	if e.svc.onlyOwnWork(botChat, agentproto.CtrlMCPToolKongAPI, kongDeleteArgs) {
		t.Fatal("moved session should no longer qualify for onlyOwnWork(kong_api)")
	}

	// Pinning works while moved, and moving back to Bot clears pin state and restores hidden status.
	if _, _, err := e.svc.SetSessionPinned(workID, true); err != nil {
		t.Fatalf("SetSessionPinned(true): %v", err)
	}
	back, _, err := e.svc.SetSessionShowInSessions(workID, false)
	if err != nil {
		t.Fatalf("SetSessionShowInSessions(false): %v", err)
	}
	if back.ShowInSessions || back.PinnedAt != nil || back.PinOrderKey != "" || !back.IsHiddenBotWork() {
		t.Fatalf("unexpected moved-back session state: show=%v pinned=%v key=%q", back.ShowInSessions, back.PinnedAt, back.PinOrderKey)
	}
	if !e.svc.onlyOwnWork(botChat, "session_delete", deleteArgs) {
		t.Fatal("expected moved-back bot work to qualify for onlyOwnWork again")
	}

	// Reject non-work targets (bot permanent chat and normal user session).
	if _, _, err := e.svc.SetSessionShowInSessions(e.bot.ChatSessionID, true); err == nil {
		t.Fatal("expected error toggling ShowInSessions on bot permanent chat")
	}
	if _, _, err := e.svc.SetSessionShowInSessions(e.work.ID, true); err == nil {
		t.Fatal("expected error toggling ShowInSessions on normal user session")
	}

	// Ensure context parameter usage stays clean in case callers pass ctx.
	_ = context.Background()
}
