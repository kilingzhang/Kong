package chat

import (
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestAgentMatchingSessionsRespectsScopeAndSemanticHits(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	now := time.Now().UnixMilli()
	settledAt := now - 1_000
	archivedAt := now - 2_000
	ctrl.State.Index = agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []agentproto.Session{
			{ID: "active", ProjectID: "proj", Title: "alpha active", Status: "idle", UpdatedAt: now},
			{ID: "settled", ProjectID: "proj", Title: "alpha settled", Status: "idle", SettledAt: &settledAt, UpdatedAt: settledAt},
		},
		ArchivedSessions: []agentproto.Session{
			{ID: "archived", ProjectID: "proj", Title: "unrelated title", Status: "idle", ArchivedAt: &archivedAt, UpdatedAt: archivedAt},
		},
	}
	ctrl.State.SidebarSearch.SessionScope = agentproto.SessionSearchScopeAll
	ctrl.sessionSearch.appliedQuery = "alpha"
	ctrl.sessionSearch.appliedFilter = sessionSearchFilter{scope: agentproto.SessionSearchScopeAll, openedBy: agentproto.OpenedByAll}
	ctrl.sessionSearch.hits = map[string]agentproto.SessionSearchHit{
		"archived": {SessionID: "archived", Source: "semantic", Score: 0.9, Subtitle: "semantic match"},
	}
	ctrl.sessionSearch.sessions = map[string]agentproto.Session{
		"archived": ctrl.State.Index.ArchivedSessions[0],
	}

	ids := func(matches []agentproto.Session) []string {
		out := make([]string, 0, len(matches))
		for _, sess := range matches {
			out = append(out, sess.ID)
		}
		return out
	}

	all := ids(ctrl.AgentMatchingSessions("alpha"))
	for _, want := range []string{"active", "settled", "archived"} {
		if !slices.Contains(all, want) {
			t.Fatalf("expected %s in all-scope matches, got %v", want, all)
		}
	}

	ctrl.State.SidebarSearch.SessionScope = agentproto.SessionSearchScopeActive
	active := ids(ctrl.AgentMatchingSessions("alpha"))
	if len(active) != 1 || active[0] != "active" {
		t.Fatalf("expected only active session in active scope, got %v", active)
	}
}

func TestAgentSessionSearchHitMatchesTheAppliedSearch(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.SidebarSearch.SessionScope = agentproto.SessionSearchScopeAll
	ctrl.sessionSearch.appliedQuery = "alpha beta"
	ctrl.sessionSearch.appliedFilter = sessionSearchFilter{scope: agentproto.SessionSearchScopeAll, openedBy: agentproto.OpenedByAll}
	ctrl.sessionSearch.hits = map[string]agentproto.SessionSearchHit{
		"s1": {SessionID: "s1", Score: 0.8, Subtitle: "match"},
	}
	if hit, ok := ctrl.AgentSessionSearchHit("  alpha \t beta ", "s1"); !ok || hit.Subtitle != "match" {
		t.Fatalf("hit for the applied query = %+v, %v; want the stored hit", hit, ok)
	}
	if _, ok := ctrl.AgentSessionSearchHit("alpha beta", "s2"); ok {
		t.Fatal("a session without a hit reported one")
	}
	if _, ok := ctrl.AgentSessionSearchHit("alpha", "s1"); ok {
		t.Fatal("a query other than the applied one reported a hit")
	}
	ctrl.State.SidebarSearch.SessionScope = agentproto.SessionSearchScopeActive
	if _, ok := ctrl.AgentSessionSearchHit("alpha beta", "s1"); ok {
		t.Fatal("a hit from another scope was reported")
	}
}
