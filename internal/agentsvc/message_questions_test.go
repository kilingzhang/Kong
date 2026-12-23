//go:build !ios && !android

package agentsvc

import (
	"context"
	"testing"

	"kong/internal/agentproto"
)

// An open question card is still there after Kong restarts. A closed one, and
// one of an archived session, stays closed.
func TestMessageQuestionCardsSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(Options{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("questions", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := svc.CreateSession(proj.ID, "kept", "", "")
	if err != nil {
		t.Fatal(err)
	}
	archived, _, err := svc.CreateSession(proj.ID, "archived", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct{ session, item string }{{kept.ID, "open"}, {kept.ID, "skipped"}, {archived.ID, "gone"}} {
		svc.OpenMessageQuestion(agentproto.PendingRequest{
			SessionID: q.session, ItemID: q.item,
			Questions: []agentproto.PendingQuestion{{ID: "0", Question: "Which branch?"}},
		})
	}
	if err := svc.RespondRequest(context.Background(), kept.ID, MessageQuestionIDPrefix+"skipped", agentproto.RequestDecision{Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ArchiveSession(context.Background(), archived.ID); err != nil {
		t.Fatal(err)
	}
	restart := func() {
		t.Helper()
		if err := svc.Close(); err != nil {
			t.Fatal(err)
		}
		if svc, err = New(Options{StateDir: dir}); err != nil {
			t.Fatal(err)
		}
	}
	restart()
	got := svc.PendingRequests(kept.ID)
	if len(got) != 1 || got[0].ID != MessageQuestionIDPrefix+"open" || !got[0].Parked || got[0].Questions[0].Question != "Which branch?" {
		t.Fatalf("cards after restart = %+v", got)
	}
	if left := svc.PendingRequests(archived.ID); len(left) != 0 || svc.WaitsOnUser(kept.ID) {
		t.Fatalf("archived cards = %+v, waits on user = %v", left, svc.WaitsOnUser(kept.ID))
	}
	if err := svc.RespondRequest(context.Background(), kept.ID, got[0].ID, agentproto.RequestDecision{Action: "cancel"}); err != nil {
		t.Fatal(err)
	}
	restart()
	defer svc.Close()
	if left := svc.PendingRequests(kept.ID); len(left) != 0 {
		t.Fatalf("an answered card came back: %+v", left)
	}
}
