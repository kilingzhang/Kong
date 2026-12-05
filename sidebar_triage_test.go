package main

import (
	"testing"
	"time"
)

func TestSidebarTriageShortcutsAndBatchSettle(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt, svc := env.a, env.tt, env.svc

	t3 := time.Now().Add(-2 * time.Minute).UnixMilli()

	// Make s2 have a pending approval (rank 0) and s3 have an unread error (rank 2).
	sv2 := a.chatCtrl().State.EnsureSessionView(env.s2.ID)
	if _, _, err := svc.SetSessionUnread(env.s3.ID, true); err != nil {
		t.Fatal(err)
	}
	// Create a fourth unread error session via index update alongside s2 pending.
	idx := a.chatCtrl().State.Index
	for i := range idx.Sessions {
		switch idx.Sessions[i].ID {
		case env.s2.ID:
			idx.Sessions[i].PendingCount = 1
			idx.Sessions[i].Status = "running"
			idx.Sessions[i].TurnStartedAt = &t3
			idx.Sessions[i].UpdatedAt = t3
		case env.s3.ID:
			idx.Sessions[i].Status = "error"
			idx.Sessions[i].HasUnread = true
			idx.Sessions[i].UpdatedAt = t3 - 60_000
		}
	}
	a.chatCtrl().ApplyAgentIndex(idx)
	tt.Frame()

	// 1. session.next_attention should jump straight to highest priority pending session s2.
	if !a.executeShortcut("session.next_attention") {
		t.Fatal("expected session.next_attention shortcut handled")
	}
	tt.Frame()
	if got := a.chatCtrl().ActiveSidebarSessionID(a.layout); got != env.s2.ID {
		t.Fatalf("expected jump to highest-priority pending session %s, got %s", env.s2.ID, got)
	}

	// 2. session.settle while active session s2 is still running must block with toast and NOT settle s2.
	a.shell().Toasts.Pending = nil
	if !a.executeShortcut("session.settle") {
		t.Fatal("expected session.settle shortcut handled on running session")
	}
	if len(a.shell().Toasts.Pending) == 0 {
		t.Fatal("expected blocked toast when settling active running session")
	}
	tt.Frame()
	if cur, _ := a.chatCtrl().AgentFindSession(env.s2.ID); cur.SettledAt != nil {
		t.Fatalf("expected running session %s to stay unsettled", env.s2.ID)
	}

	// 3. Jump to next attention (s3, unread error), make it active, then settle + auto-advance to s2.
	if !a.executeShortcut("session.next_attention") {
		t.Fatal("expected second session.next_attention jump")
	}
	tt.Frame()
	if got := a.chatCtrl().ActiveSidebarSessionID(a.layout); got != env.s3.ID {
		t.Fatalf("expected second jump to unread error session %s, got %s", env.s3.ID, got)
	}

	a.shell().Toasts.Pending = nil
	if !a.executeShortcut("session.settle") {
		t.Fatal("expected session.settle shortcut handled on idle session")
	}
	tt.Frame()
	if cur, ok := a.chatCtrl().AgentFindSession(env.s3.ID); !ok || cur.SettledAt == nil {
		t.Fatalf("expected idle session %s to be settled; cur=%+v", env.s3.ID, cur)
	}
	if got := a.chatCtrl().ActiveSidebarSessionID(a.layout); got != env.s2.ID {
		t.Fatalf("expected settling active %s to auto-advance to remaining attention session %s, got %s", env.s3.ID, env.s2.ID, got)
	}

	// 4. Clear s2 active work and test AgentBatchSettleSessions settles s1 + s2 with undo toast.
	idx = a.chatCtrl().State.Index
	for i := range idx.Sessions {
		if idx.Sessions[i].ID == env.s2.ID {
			idx.Sessions[i].Status = "idle"
			idx.Sessions[i].TurnStartedAt = nil
			idx.Sessions[i].PendingCount = 0
		}
	}
	a.chatCtrl().ApplyAgentIndex(idx)
	sv2.PendingRequests = nil
	tt.Frame()

	a.shell().Toasts.Pending = nil
	a.chatCtrl().AgentBatchSettleSessions([]string{env.s1.ID, env.s2.ID})
	if len(a.shell().Toasts.Pending) == 0 {
		t.Fatal("expected batch settle to enqueue undo toast")
	}
	tt.Frame()
	for _, id := range []string{env.s1.ID, env.s2.ID} {
		if cur, ok := a.chatCtrl().AgentFindSession(id); !ok || cur.SettledAt == nil {
			t.Fatalf("expected batch settle on %s; cur=%+v", id, cur)
		}
	}

	// 5. No attention sessions left -> session.next_attention queues friendly toast.
	a.shell().Toasts.Pending = nil
	if !a.executeShortcut("session.next_attention") {
		t.Fatal("expected session.next_attention handled even when queue empty")
	}
	if len(a.shell().Toasts.Pending) == 0 {
		t.Fatal("expected info toast when no attention sessions remain")
	}
	tt.Frame()

	// 6. session.decision_deck toggles standalone Decision Deck overlay cleanly.
	if a.sidebarUI().DecisionDeckOpen() {
		t.Fatal("expected Decision Deck initially closed")
	}
	if !a.executeShortcut("session.decision_deck") {
		t.Fatal("expected session.decision_deck shortcut handled")
	}
	tt.Frame()
	if !a.sidebarUI().DecisionDeckOpen() {
		t.Fatal("expected Decision Deck open after session.decision_deck shortcut")
	}
	if !a.executeShortcut("session.decision_deck") {
		t.Fatal("expected second session.decision_deck shortcut handled")
	}
	tt.Frame()
	if a.sidebarUI().DecisionDeckOpen() {
		t.Fatal("expected second session.decision_deck shortcut to close Decision Deck")
	}
}
