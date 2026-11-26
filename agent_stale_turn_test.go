package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

func TestAgentIndexSettlesStaleRunningTurnHeader(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("stale-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Stale Turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.status = "running"
	sv.activeTurnID = "turn-1"
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Run checks"},
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Status: "running", Command: "go test ./..."},
	}
	for _, it := range sv.items {
		sv.itemByID[it.ID] = it
	}
	tt.Frame()
	if !tt.HasText("Running go test") {
		t.Fatalf("expected running command header before reconciliation, texts=%v", tt.Texts())
	}

	a.applyAgentIndex(agentsvc.IndexSnapshot{
		Projects: []agentsvc.Project{{ID: proj.ID, Name: "stale-proj", RootPath: h.repoDir}},
		Sessions: []agentsvc.Session{{ID: sess.ID, ProjectID: proj.ID, Status: "interrupted"}},
		Revision: snap.Revision + 1,
	})
	tt.Frame()

	if tt.HasText("Running go test") {
		t.Fatalf("running header survived session interruption, texts=%v", tt.Texts())
	}
	if !tt.HasText("Ran go test") {
		t.Fatalf("expected settled trace header, texts=%v", tt.Texts())
	}
	if !tt.HasText("Interrupted") {
		t.Fatalf("expected interrupted notice, texts=%v", tt.Texts())
	}
}

func TestServerStopDetailWarnsRunningSessions(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.index.Sessions = []agentsvc.Session{{ID: "sess-running", Status: "running"}}

	detail := a.serverStopDetail()
	if !strings.Contains(detail, "1 running session") {
		t.Fatalf("stop detail missing running session warning: %q", detail)
	}

	a.agent.index.Sessions[0].Status = "idle"
	if got := a.serverStopDetail(); got != a.msg().ServerStopDetail() {
		t.Fatalf("idle-only stop detail = %q, want %q", got, a.msg().ServerStopDetail())
	}
}

func TestServerConnectionLostIgnoresIntentionalStops(t *testing.T) {
	a := newApp()
	a.server.connected = false
	a.server.lost = true
	if !a.serverConnectionLost() {
		t.Fatal("lost connection should be reported")
	}
	a.server.connected = true
	if a.serverConnectionLost() {
		t.Fatal("connected server should not be reported as lost")
	}
	a.server.connected = false
	a.server.stopping = true
	if a.serverConnectionLost() {
		t.Fatal("intentional stop should not be reported as lost")
	}
	a.server.stopping = false
	a.server.stopRequested = true
	if a.serverConnectionLost() {
		t.Fatal("requested stop should not be reported as lost")
	}
	a.server.stopRequested = false
	a.allowQuit = true
	if a.serverConnectionLost() {
		t.Fatal("app quit should not be reported as lost")
	}
}

func TestAgentServerConnectionLostBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("lost-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Lost Server", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	a.bindActivePaneToSession(sess.ID)
	sv := a.agent.ensureSessionView(sess.ID)
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Run the checks"},
	}
	sv.itemByID["u1"] = sv.items[0]
	tt.Frame()
	if tt.HasText("Connection interrupted") {
		t.Fatalf("banner shown without a connection loss, texts=%v", tt.Texts())
	}

	a.server.connected = false
	a.server.lost = true
	tt.Frame()
	if !tt.HasText("Connection interrupted") {
		t.Fatalf("missing reconnect banner after server loss, texts=%v", tt.Texts())
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "codex-server-connection-banner.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	a.server.lost = false
	tt.Frame()
	if tt.HasText("Connection interrupted") {
		t.Fatalf("banner survived reconnection, texts=%v", tt.Texts())
	}
}

func seedStaleRunningTurn(a *app, sessionID string) *agentSessionView {
	sv := a.agent.ensureSessionView(sessionID)
	sv.status = "running"
	sv.activeTurnID = "turn-1"
	sv.items = []*agentRenderItem{
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Status: "running"},
		{ID: "cmd-2", TurnID: "turn-1", Kind: "command", Status: "running"},
		{ID: "msg-1", TurnID: "turn-1", Kind: "assistant", Status: "completed", Completed: true},
	}
	for _, it := range sv.items {
		sv.itemByID[it.ID] = it
	}
	return sv
}

func assertStaleTurnSettled(t *testing.T, sv *agentSessionView, wantStatus string) {
	t.Helper()
	if sv.activeTurnID != "" {
		t.Fatalf("activeTurnID = %q, want cleared", sv.activeTurnID)
	}
	for _, it := range sv.items {
		if !it.Completed {
			t.Fatalf("item %s still marked running", it.ID)
		}
	}
	if got := sv.items[0].Status; got != wantStatus {
		t.Fatalf("item status = %q, want %q", got, wantStatus)
	}
	segs := groupAgentTurnSegments(sv.items, sv.activeTurnID)
	if len(segs) == 0 {
		t.Fatal("expected at least one turn segment")
	}
	if sum := analyzeAgentTurnTrace(sv, segs[len(segs)-1]); sum.anyTraceRunning {
		t.Fatal("trace header still reports a running turn")
	}
}

func TestAgentIndexSettlesStaleRunningTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.applyAgentIndex(agentsvc.IndexSnapshot{
		Sessions: []agentsvc.Session{{ID: "sess-stale", Status: "interrupted"}},
	})

	assertStaleTurnSettled(t, sv, "interrupted")
	if !sv.interrupted {
		t.Fatal("session should be marked interrupted")
	}
}

func TestAgentAttachSettlesStaleRunningTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	changed := a.applyAgentAttachResult("sess-stale", agentsvc.HydrateResult{
		Session: agentsvc.Session{ID: "sess-stale", Status: "interrupted"},
	})
	if !changed {
		t.Fatal("attach should report a change when settling stale items")
	}

	assertStaleTurnSettled(t, sv, "interrupted")
}

func TestAgentTurnStartedSettlesPreviousTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-stale",
		TurnID:    "turn-2",
	})

	if sv.activeTurnID != "turn-2" {
		t.Fatalf("activeTurnID = %q, want turn-2", sv.activeTurnID)
	}
	if sv.status != "running" {
		t.Fatalf("status = %q, want running", sv.status)
	}
	for _, it := range sv.items[:2] {
		if !it.Completed || it.Status != "interrupted" {
			t.Fatalf("previous-turn item %s = completed:%v status:%q, want settled as interrupted", it.ID, it.Completed, it.Status)
		}
	}
}

func TestAgentHydrateClearsStaleActiveTurn(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.applyAgentHydrateResult(agentsvc.HydrateResult{
		Session: agentsvc.Session{ID: "sess-stale", Status: "interrupted"},
	})

	assertStaleTurnSettled(t, sv, "interrupted")
}

func TestAgentSupplementalHydratePreservesTranscript(t *testing.T) {
	a := newApp()
	const sid = "supplemental-review"
	session := agentsvc.Session{ID: sid, Status: "running"}
	sv := a.agent.ensureSessionView(sid)
	user := &agentRenderItem{ID: "user", TurnID: "first", Kind: "user", SentAtMs: 10, Completed: true}
	answer := &agentRenderItem{ID: "answer", TurnID: "first", Kind: "assistant", Text: "cached", CompletedAtMs: 30, Completed: true}
	stream := &agentRenderItem{ID: "stream", TurnID: "second", Kind: "assistant", Text: "streaming", StartedAtMs: 40}
	sv.items = []*agentRenderItem{user, answer, stream}
	sv.rebuildItemIndexes()
	sv.truncated, sv.oldestLoadedTurnID, sv.latestTurnID = true, "first", "second"
	partial := agentsvc.HydrateResult{
		Session: session, ActiveTurnID: "second", LastSeq: 4,
		SupplementalItems: []agentsvc.SupplementalHistoryItem{{
			TurnID: "first",
			Item: agentsvc.TurnItem{ID: "card", Kind: agentsvc.TurnItemKindExtensionArtifact, StartedAtMs: 20, CompletedAtMs: 20,
				ArtifactCard: &agentsvc.ArtifactCardMeta{PluginID: "ryugi", Kind: "document", Slug: "review", UpdatedAtMs: 20}},
		}},
	}
	a.applyAgentHydrateResult(partial)
	card := sv.lookupRenderItem("first", "card")
	if len(sv.items) != 4 || card == nil || sv.items[0] != user || sv.items[1] != card || sv.items[2] != answer || sv.items[3] != stream {
		t.Fatalf("supplemental card must be inserted between existing rows: %+v", sv.items)
	}
	partial.SupplementalItems[0].Item.ArtifactCard.Status = "submitted"
	partial.SupplementalItems[0].Item.ArtifactCard.UpdatedAtMs = 60
	a.applyAgentHydrateResultWithMode(partial, true)
	partial.SupplementalItems[0].Item.ArtifactCard.Status = "ready"
	partial.SupplementalItems[0].Item.ArtifactCard.UpdatedAtMs = 20
	partial.LastSeq, partial.ActiveTurnID, partial.Session.Status = 3, "", "idle"
	a.applyAgentHydrateResultWithMode(partial, true)
	if len(sv.items) != 4 || sv.items[1] != card || card.ArtifactCard.Status != "submitted" ||
		stream.Text != "streaming" || stream.Completed || sv.activeTurnID != "second" || sv.lastSeq != 4 ||
		!sv.truncated || sv.oldestLoadedTurnID != "first" || sv.latestTurnID != "second" {
		t.Fatalf("refresh or delayed history replaced live or paging state: %+v", sv.items)
	}
	cold := newApp()
	cold.applyAgentHydrateResult(partial)
	if rows := cold.agent.ensureSessionView(sid).items; len(rows) != 1 || rows[0].ID != "card" || rows[0].TurnID != "first" {
		t.Fatalf("cold client missing the review: %+v", rows)
	}
}

func TestAgentHydrateSettlesPersistedRunningTurnWhenSessionInterrupted(t *testing.T) {
	a := newApp()

	a.applyAgentHydrateResult(agentsvc.HydrateResult{
		Session: agentsvc.Session{ID: "sess-stale", Status: "interrupted"},
		Turns: []agentsvc.HydrateTurn{{
			TurnID: "turn-1",
			Status: "running",
			Items: []agentsvc.TurnItem{
				{ID: "cmd-1", Kind: "command", Status: "running"},
				{ID: "msg-1", Kind: "assistant", Status: "completed"},
			},
		}},
	})

	sv := a.agent.ensureSessionView("sess-stale")
	assertStaleTurnSettled(t, sv, "interrupted")
}
