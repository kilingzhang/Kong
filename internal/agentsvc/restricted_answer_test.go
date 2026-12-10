//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

const restrictedAnswerRawText = "raw answer that safety moderation hides"

func TestActiveTurnTrackingDropsRestrictedAnswerText(t *testing.T) {
	t.Parallel()

	var tr activeTurnTracking
	tr.appendAssistantDelta("c1", "first note")
	tr.appendAssistantDelta("a1", restrictedAnswerRawText)
	tr.appendAssistantDelta("", " keeps streaming")
	tr.appendAssistantDelta("a2", "second reply")
	if want := "first note\n\n" + restrictedAnswerRawText + " keeps streaming\n\nsecond reply"; tr.assistantText.String() != want {
		t.Fatalf("assistant text = %q, want %q", tr.assistantText.String(), want)
	}

	// Dropping a middle item keeps its neighbours separated by one blank line.
	tr.dropAssistantItemText("a1")
	if want := "first note\n\nsecond reply"; tr.assistantText.String() != want {
		t.Fatalf("after dropping the restricted answer = %q, want %q", tr.assistantText.String(), want)
	}
	// Dropping the first item drops the blank line that separated it from the next.
	tr.dropAssistantItemText("c1")
	if tr.assistantText.String() != "second reply" {
		t.Fatalf("after dropping the first item = %q, want %q", tr.assistantText.String(), "second reply")
	}
	// Text that streams after the restriction is a new item and drops on its own.
	tr.appendAssistantDelta("a3", "third reply")
	tr.dropAssistantItemText("a2")
	if tr.assistantText.String() != "third reply" {
		t.Fatalf("after dropping the second reply = %q, want %q", tr.assistantText.String(), "third reply")
	}
	tr.dropAssistantItemText("a3")
	if tr.assistantText.Len() != 0 {
		t.Fatalf("assistant text = %q, want empty", tr.assistantText.String())
	}
	tr.dropAssistantItemText("a3")
	tr.dropAssistantItemText("")
	if tr.assistantText.Len() != 0 {
		t.Fatalf("dropping an unknown item must not change the text, got %q", tr.assistantText.String())
	}
}

func TestRestrictedAnswerKeepsNoTextInOutcomeHistoryOrHydration(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Restricted", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Restricted answer",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID] = &managedProviderSession{
		ps:         &spyWakeupProviderSession{svc: svc, sessionID: sess.ID},
		driverName: agentproto.DriverClaude,
	}
	svc.providers.providerMu.Unlock()

	const turnID = "mod-turn-1"
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{Type: "turn_started", TurnID: turnID, Status: "running"})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:   "item_started",
		TurnID: turnID,
		ItemID: "mod-msg-1",
		Status: "running",
		Item:   &agentproto.TurnItem{ID: "mod-msg-1", Kind: "assistant", Status: "running"},
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:   "agent_delta",
		TurnID: turnID,
		ItemID: "mod-msg-1",
		Delta:  restrictedAnswerRawText,
	})
	restricted := agentproto.TurnItem{
		ID:     "mod-msg-1",
		Kind:   agentproto.TurnItemKindNotification,
		Source: agentproto.TurnItemSourceAnswerHidden,
		Status: "completed",
	}
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:   "item_completed",
		TurnID: turnID,
		ItemID: restricted.ID,
		Status: restricted.Kind,
		Item:   &restricted,
	})
	assertNoRestrictedAnswerText(t, svc, sess.ID, "mid-turn")

	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:      "turn_completed",
		TurnID:    turnID,
		Status:    "completed",
		TurnItems: []agentproto.TurnItem{restricted},
	})
	// The settled hook, which digests the turn's assistant text, runs on its own.
	svc.sched.schedWG.Wait()

	stored, _, found := svc.store.FindSession(sess.ID)
	if !found || stored.Triage == nil {
		t.Fatalf("expected a settled turn digest, got %+v", stored)
	}
	if stored.Triage.Summary != "" || stored.Triage.SummaryMarkdown != "" {
		t.Fatalf("turn digest must not describe a restricted answer: %+v", stored.Triage)
	}
	assertNoRestrictedAnswerText(t, svc, sess.ID, "after turn completion")
}

// assertNoRestrictedAnswerText fails when a hydrated view still exposes the answer text.
func assertNoRestrictedAnswerText(t *testing.T, svc *Service, sessionID, stage string) {
	t.Helper()
	svc.FlushSession(sessionID)
	hyd, err := svc.HydrateSession(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("HydrateSession %s: %v", stage, err)
	}
	for _, turn := range hyd.Turns {
		for _, item := range turn.Items {
			if item.ID != "mod-msg-1" {
				continue
			}
			if !agentproto.IsRestrictedAnswer(item) {
				t.Fatalf("%s: item must be a restricted notification, got %+v", stage, item)
			}
			if item.Text != "" || strings.Contains(item.Text, "raw answer") {
				t.Fatalf("%s: restricted item leaked answer text %q", stage, item.Text)
			}
			return
		}
	}
	t.Fatalf("%s: hydrated turns do not include the restricted answer: %+v", stage, hyd.Turns)
}
