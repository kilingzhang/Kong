package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func TestSessionOverviewDesiredSessionsCoverActiveShelf(t *testing.T) {
	a, _ := newTestChatController(newFakeChatHost())
	archivedAt := int64(1)
	settledAt := int64(2)
	a.State.Index.Sessions = []agentproto.Session{
		{ID: "running", Title: "Running", Status: "running"},
		{ID: "background", Title: "Background", Status: "idle", BackgroundTaskCount: 1},
		{ID: "wakeup", Title: "Wakeup", Status: "idle", BackgroundWakeupPending: true},
		{ID: "idle", Title: "Idle task", Status: "idle"},
		{ID: "settled", Title: "Settled", Status: "idle", SettledAt: &settledAt},
		{ID: "hidden", Title: "Hidden", Status: "running", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent}},
		{ID: "untouched", Status: "idle"},
		{ID: "archived", Title: "Archived", Status: "running", ArchivedAt: &archivedAt},
	}
	a.sessionOverviewOpen = true
	desired := a.sessionOverviewDesired()
	for _, id := range []string{"running", "background", "wakeup", "idle"} {
		if _, ok := desired[id]; !ok {
			t.Fatalf("active-shelf session %q was not requested for attachment", id)
		}
	}
	for _, id := range []string{"settled", "hidden", "untouched", "archived"} {
		if _, ok := desired[id]; ok {
			t.Fatalf("excluded session %q was requested for attachment", id)
		}
	}
	if !a.AgentSessionEventRequiresRedraw(agentproto.SessionEvent{
		SessionID: "running", Type: "agent_delta",
	}) {
		t.Fatal("overview open should keep background stream events redrawing")
	}
}
