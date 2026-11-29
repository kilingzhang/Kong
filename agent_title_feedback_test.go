package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"strings"
	"testing"
	"time"

	"kong/locales"
)

func hasToastID(closes []string, id string) bool {
	for _, got := range closes {
		if got == id {
			return true
		}
	}
	return false
}

func pendingToastTexts(a *app) []string {
	out := make([]string, 0, len(a.shell().Toasts.Pending))
	for _, t := range a.shell().Toasts.Pending {
		out = append(out, t.Title+" "+t.Description)
	}
	return out
}

func TestRegenerateTitleClickShowsProgressThenError(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("alpha-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Initial Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	// Regenerate Title needs a thread before it reaches the service, so give
	// the client one; the service still has none and reports the failure the
	// user must see.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].SetActiveNativeThreadID("thr-feedback")
		}
	}

	a.shell().Toasts.Pending = nil
	a.shell().Toasts.Closes = nil
	a.chatCtrl().AgentRegenerateSessionTitle(sess.ID)

	if !hasToastID(a.shell().Toasts.Closes, chat.AgentTitleRegenToastID) {
		t.Fatalf("expected the progress toast to be closed on failure, closes=%v", a.shell().Toasts.Closes)
	}
	found := false
	for _, text := range pendingToastTexts(a) {
		if strings.Contains(text, "thread") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected a visible error toast for the failed regeneration, toasts=%v", pendingToastTexts(a))
	}

	// The failure must reach the window, not only the queue.
	tt := newTester(t, a)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("session has no Codex thread to title yet") {
		t.Fatalf("expected the failure in the window, texts=%v", tt.Texts())
	}
}

func TestTitleEventsReportOutcomes(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"

	a.shell().Toasts.Pending = nil
	a.shell().Toasts.Closes = nil
	a.chatCtrl().HandleAgentTitleEvent(agentproto.TitleEvent{
		Kind:      agentproto.TitleEventSingle,
		Status:    agentproto.TitleStatusFailed,
		SessionID: "sess-1",
		Error:     "sample failed",
	})
	if !hasToastID(a.shell().Toasts.Closes, chat.AgentTitleRegenToastID) {
		t.Fatalf("expected the progress toast to close, closes=%v", a.shell().Toasts.Closes)
	}
	if texts := pendingToastTexts(a); len(texts) != 1 || !strings.Contains(texts[0], "sample failed") {
		t.Fatalf("expected the failure reason, got %v", texts)
	}
}

func TestTitleRegenBlockedReasonOrderAndToast(t *testing.T) {
	tx := locales.In("en")
	archivedAt := time.Now().UnixMilli()

	cases := []struct {
		name       string
		mutate     func(*agentproto.Session)
		turnActive bool
		want       string
	}{
		{"pending wins over running", func(s *agentproto.Session) { s.TitlePending = true }, true, tx.AgentTitleRegenBlockedPending()},
		{"running", func(*agentproto.Session) {}, true, tx.AgentTitleRegenBlockedRunning()},
		{"archived", func(s *agentproto.Session) { s.ArchivedAt = &archivedAt }, false, tx.AgentTitleRegenBlockedArchived()},
		{"creation mode", func(s *agentproto.Session) { s.Lineage.Role = agentproto.SessionRoleCreation }, false, tx.AgentTitleRegenBlockedCreation()},
		{"no thread", func(s *agentproto.Session) { s.SetActiveNativeThreadID("") }, false, tx.AgentTitleRegenBlockedNoThread()},
		{"available", func(*agentproto.Session) {}, false, ""},
	}
	for _, tc := range cases {
		sess := agentproto.Session{ID: "sess-1"}
		sess.SetActiveNativeThreadID("thr-1")
		tc.mutate(&sess)
		if got := chat.AgentTitleRegenBlockedReason(tx, sess, tc.turnActive); got != tc.want {
			t.Fatalf("%s: blocked reason = %q, want %q", tc.name, got, tc.want)
		}
	}

	// The blocked click reports the reason through a toast instead of staying dead.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.shell().Toasts.Pending = nil
	a.shell().Toasts.Closes = nil
	a.shell().ActionBlockedToast(tx.AgentRegenerateTitle(), tx.AgentTitleRegenBlockedRunning())
	texts := pendingToastTexts(a)
	if len(texts) != 1 || !strings.Contains(texts[0], tx.AgentTitleRegenBlockedRunning()) {
		t.Fatalf("expected a toast carrying the blocked reason, got %v", texts)
	}
	if len(a.shell().Toasts.Pending) == 1 && a.shell().Toasts.Pending[0].Type != "blocked" {
		t.Fatalf("expected the blocked toast tone, got %q", a.shell().Toasts.Pending[0].Type)
	}
}
