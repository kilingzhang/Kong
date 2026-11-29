package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongrpc"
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
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Run checks"},
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Status: "running", Command: "go test ./..."},
	}
	for _, it := range sv.Items {
		sv.ItemByID[it.ID] = it
	}
	tt.Frame()
	if !tt.HasText("Running go test") {
		t.Fatalf("expected running command header before reconciliation, texts=%v", tt.Texts())
	}

	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: proj.ID, Name: "stale-proj", RootPath: h.repoDir}},
		Sessions: []agentproto.Session{{ID: sess.ID, ProjectID: proj.ID, Status: "interrupted"}},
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
	a.chatCtrl().State.Index.Sessions = []agentproto.Session{{ID: "sess-running", Status: "running"}}

	detail := a.gwMgr().ServerStopDetail()
	if !strings.Contains(detail, "1 running session") {
		t.Fatalf("stop detail missing running session warning: %q", detail)
	}

	a.chatCtrl().State.Index.Sessions[0].Status = "idle"
	if got := a.gwMgr().ServerStopDetail(); got != a.msg().ServerStopDetail() {
		t.Fatalf("idle-only stop detail = %q, want %q", got, a.msg().ServerStopDetail())
	}
}

func TestServerConnectionLostIgnoresIntentionalStops(t *testing.T) {
	a := newApp()
	a.server.Connected = false
	a.server.ConnLife.Lost = true
	if !a.gwMgr().ServerConnectionLost() {
		t.Fatal("lost connection should be reported")
	}
	a.server.Connected = true
	if a.gwMgr().ServerConnectionLost() {
		t.Fatal("connected server should not be reported as lost")
	}
	a.server.Connected = false
	a.server.Ops.Stopping = true
	if a.gwMgr().ServerConnectionLost() {
		t.Fatal("intentional stop should not be reported as lost")
	}
	a.server.Ops.Stopping = false
	a.server.ConnLife.StopRequested = true
	if a.gwMgr().ServerConnectionLost() {
		t.Fatal("requested stop should not be reported as lost")
	}
	a.server.ConnLife.StopRequested = false
	a.allowQuit = true
	if a.gwMgr().ServerConnectionLost() {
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
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Run the checks"},
	}
	sv.ItemByID["u1"] = sv.Items[0]
	tt.Frame()
	if tt.HasText("Connection interrupted") {
		t.Fatalf("banner shown without a connection loss, texts=%v", tt.Texts())
	}

	a.server.Connected = false
	a.server.ConnLife.Lost = true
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

	a.server.ConnLife.Lost = false
	tt.Frame()
	if tt.HasText("Connection interrupted") {
		t.Fatalf("banner survived reconnection, texts=%v", tt.Texts())
	}
}

func seedStaleRunningTurn(a *app, sessionID string) *chat.SessionView {
	sv := a.chatCtrl().State.EnsureSessionView(sessionID)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Status: "running"},
		{ID: "cmd-2", TurnID: "turn-1", Kind: "command", Status: "running"},
		{ID: "msg-1", TurnID: "turn-1", Kind: "assistant", Status: "completed", Completed: true},
	}
	for _, it := range sv.Items {
		sv.ItemByID[it.ID] = it
	}
	return sv
}

func assertStaleTurnSettled(t *testing.T, sv *chat.SessionView, wantStatus string) {
	t.Helper()
	if sv.ActiveTurnID != "" {
		t.Fatalf("activeTurnID = %q, want cleared", sv.ActiveTurnID)
	}
	for _, it := range sv.Items {
		if !it.Completed {
			t.Fatalf("item %s still marked running", it.ID)
		}
	}
	if got := sv.Items[0].Status; got != wantStatus {
		t.Fatalf("item status = %q, want %q", got, wantStatus)
	}
	segs := chat.GroupAgentTurnSegments(sv.Items, sv.ActiveTurnID)
	if len(segs) == 0 {
		t.Fatal("expected at least one turn segment")
	}
	if sum := chat.AnalyzeAgentTurnTrace(sv, segs[len(segs)-1]); sum.AnyTraceRunning {
		t.Fatal("trace header still reports a running turn")
	}
}

func TestAgentIndexSettlesStaleRunningTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "sess-stale", Status: "interrupted"}},
	})

	assertStaleTurnSettled(t, sv, "interrupted")
	if !sv.Interrupted {
		t.Fatal("session should be marked interrupted")
	}
}

func TestAgentAttachSettlesStaleRunningTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	changed := a.chatCtrl().ApplyAgentAttachResult("sess-stale", agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-stale", Status: "interrupted"},
	})
	if !changed {
		t.Fatal("attach should report a change when settling stale items")
	}

	assertStaleTurnSettled(t, sv, "interrupted")
}

func TestAgentTurnStartedSettlesPreviousTurnItems(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "sess-stale",
		TurnID:    "turn-2",
	})

	if sv.ActiveTurnID != "turn-2" {
		t.Fatalf("activeTurnID = %q, want turn-2", sv.ActiveTurnID)
	}
	if sv.Status != "running" {
		t.Fatalf("status = %q, want running", sv.Status)
	}
	for _, it := range sv.Items[:2] {
		if !it.Completed || it.Status != "interrupted" {
			t.Fatalf("previous-turn item %s = completed:%v status:%q, want settled as interrupted", it.ID, it.Completed, it.Status)
		}
	}
}

func TestAgentHydrateClearsStaleActiveTurn(t *testing.T) {
	a := newApp()
	sv := seedStaleRunningTurn(a, "sess-stale")

	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-stale", Status: "interrupted"},
	})

	assertStaleTurnSettled(t, sv, "interrupted")
}

func TestAgentSupplementalHydratePreservesTranscript(t *testing.T) {
	a := newApp()
	const sid = "supplemental-review"
	session := agentproto.Session{ID: sid, Status: "running"}
	sv := a.chatCtrl().State.EnsureSessionView(sid)
	user := &chat.AgentRenderItem{ID: "user", TurnID: "first", Kind: "user", SentAtMs: 10, Completed: true}
	answer := &chat.AgentRenderItem{ID: "answer", TurnID: "first", Kind: "assistant", Text: "cached", CompletedAtMs: 30, Completed: true}
	stream := &chat.AgentRenderItem{ID: "stream", TurnID: "second", Kind: "assistant", Text: "streaming", StartedAtMs: 40}
	sv.Items = []*chat.AgentRenderItem{user, answer, stream}
	sv.RebuildItemIndexes()
	sv.Truncated, sv.OlderPull.OldestLoadedTurnID, sv.LatestTurnID = true, "first", "second"
	partial := agentproto.HydrateResult{
		Session: session, ActiveTurnID: "second", LastSeq: 4,
		SupplementalItems: []agentproto.SupplementalHistoryItem{{
			TurnID: "first",
			Item: agentproto.TurnItem{ID: "card", Kind: agentproto.TurnItemKindExtensionArtifact, StartedAtMs: 20, CompletedAtMs: 20,
				ArtifactCard: &agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "review", UpdatedAtMs: 20}},
		}},
	}
	a.chatCtrl().ApplyAgentHydrateResult(partial)
	card := sv.LookupRenderItem("first", "card")
	if len(sv.Items) != 4 || card == nil || sv.Items[0] != user || sv.Items[1] != card || sv.Items[2] != answer || sv.Items[3] != stream {
		t.Fatalf("supplemental card must be inserted between existing rows: %+v", sv.Items)
	}
	partial.SupplementalItems[0].Item.ArtifactCard.Status = "submitted"
	partial.SupplementalItems[0].Item.ArtifactCard.UpdatedAtMs = 60
	a.chatCtrl().ApplyAgentHydrateResultWithMode(partial, true)
	partial.SupplementalItems[0].Item.ArtifactCard.Status = "ready"
	partial.SupplementalItems[0].Item.ArtifactCard.UpdatedAtMs = 20
	partial.LastSeq, partial.ActiveTurnID, partial.Session.Status = 3, "", "idle"
	a.chatCtrl().ApplyAgentHydrateResultWithMode(partial, true)
	if len(sv.Items) != 4 || sv.Items[1] != card || card.ArtifactCard.Status != "submitted" ||
		stream.Text != "streaming" || stream.Completed || sv.ActiveTurnID != "second" || sv.LastSeq != 4 ||
		!sv.Truncated || sv.OlderPull.OldestLoadedTurnID != "first" || sv.LatestTurnID != "second" {
		t.Fatalf("refresh or delayed history replaced live or paging state: %+v", sv.Items)
	}
	cold := newApp()
	cold.chatCtrl().ApplyAgentHydrateResult(partial)
	if rows := cold.chatCtrl().State.EnsureSessionView(sid).Items; len(rows) != 1 || rows[0].ID != "card" || rows[0].TurnID != "first" {
		t.Fatalf("cold client missing the review: %+v", rows)
	}
}

func TestAgentHydrateSettlesPersistedRunningTurnWhenSessionInterrupted(t *testing.T) {
	a := newApp()

	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "sess-stale", Status: "interrupted"},
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1",
			Status: "running",
			Items: []agentproto.TurnItem{
				{ID: "cmd-1", Kind: "command", Status: "running"},
				{ID: "msg-1", Kind: "assistant", Status: "completed"},
			},
		}},
	})

	sv := a.chatCtrl().State.EnsureSessionView("sess-stale")
	assertStaleTurnSettled(t, sv, "interrupted")
}

func TestAgentAttachBatchReplayFIFOOrderingWithStalledMainThread(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true
	a.server.Gen = 7
	a.server.Connected = true

	// Simulate the macOS main thread executing the first queued batch while the
	// attach RPC response arrives on its background goroutine.
	enteredBatch1 := make(chan struct{}, 1)
	releaseBatch1 := make(chan struct{})
	var mainCalls atomic.Int32
	var mainMu sync.Mutex
	a.shell().Dispatch.RunOnMainHook = func(fn func()) {
		if mainCalls.Add(1) == 1 {
			select {
			case enteredBatch1 <- struct{}{}:
			default:
			}
			<-releaseBatch1
		}
		mainMu.Lock()
		defer mainMu.Unlock()
		fn()
	}

	const sid = "sess-batch-fifo"
	sess := agentproto.Session{ID: sid, ProjectID: "proj-1", Title: "FIFO Replay", Status: "idle"}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{sess}, Revision: 10})
	sv := a.chatCtrl().State.EnsureSessionView(sid)
	sv.Hydration.Hydrated = true
	sv.LastSeq = 100
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "turn-0", Kind: "user", Text: "earlier", Completed: true, Status: "completed"},
		{ID: "a0", TurnID: "turn-0", Kind: "assistant", Text: "earlier answer", Completed: true, Status: "completed"},
	}
	sv.RebuildItemIndexes()
	a.chatCtrl().State.Attached[sid] = true

	gw := newFakeGateway(localServerID)
	gw.onEvent = func(ev kongrpc.SequencedEvent) {
		a.gwMgr().HandleGatewaySequencedEvent(a.server.Gen, ev)
	}
	attachDone := make(chan struct{})
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		// Batch 1 starts turn-1 with partial trace items.
		gw.EmitEvent("", "agent_session_events_batch", []agentproto.SessionEvent{
			{Seq: 101, Type: "turn_started", SessionID: sid, TurnID: "turn-1"},
			{Seq: 102, Type: "item_started", SessionID: sid, TurnID: "turn-1", ItemID: "u1", Status: "user", Text: "fix all"},
			{Seq: 103, Type: "item_completed", SessionID: sid, TurnID: "turn-1", ItemID: "cmd-1", Status: "command", Item: &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Status: "completed"}},
		})
		// Wait until drainUIUpdates has picked up Batch 1 and paused on Main.
		select {
		case <-enteredBatch1:
		case <-time.After(2 * time.Second):
			t.Error("timed out waiting for Batch 1 to enter main thread")
		}
		// Batch 2 carries the final assistant answer and turn_completed.
		gw.EmitEvent("", "agent_session_events_batch", []agentproto.SessionEvent{
			{Seq: 104, Type: "item_completed", SessionID: sid, TurnID: "turn-1", ItemID: "msg-final", Status: "assistant", Text: "All fixes applied and verified."},
			{Seq: 105, Type: "turn_completed", SessionID: sid, TurnID: "turn-1", Status: "completed"},
		})
		close(attachDone)
		return agentproto.HydrateResult{
			Session:  sess,
			Replayed: true,
			LastSeq:  105,
		}, nil
	})
	a.gwMgr().SetActiveGateway(gw, localServerID, "Local", "local", 0)

	a.chatCtrl().AgentAttachSession(sid, false)
	select {
	case <-attachDone:
	case <-time.After(2 * time.Second):
		t.Fatal("attach RPC did not complete")
	}
	// Let the attach goroutine post its completion before unblocking Main.
	time.Sleep(30 * time.Millisecond)
	close(releaseBatch1)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mainMu.Lock()
		done := !sv.Hydration.AttachInFlight && sv.LastSeq == 105 && sv.LookupRenderItem("turn-1", "msg-final") != nil
		mainMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mainMu.Lock()
	defer mainMu.Unlock()
	if sv.Hydration.AttachInFlight {
		t.Fatal("attachInFlight remained true")
	}
	if sv.LastSeq != 105 {
		t.Fatalf("sv.LastSeq = %d, want 105", sv.LastSeq)
	}
	ans := sv.LookupRenderItem("turn-1", "msg-final")
	if ans == nil || ans.Text != "All fixes applied and verified." || !ans.Completed {
		t.Fatalf("final replayed assistant item missing or incomplete: %+v", ans)
	}
	if sv.Status != "idle" || sv.ActiveTurnID != "" {
		t.Fatalf("view remained active after completed replay: status=%q activeTurnID=%q", sv.Status, sv.ActiveTurnID)
	}
	gotSess, ok := a.chatCtrl().AgentFindSession(sid)
	if !ok || gotSess.Status != "idle" || gotSess.HasActiveWork() {
		t.Fatalf("index session corrupted during batch replay: %+v", gotSess)
	}
	if calls := gw.CallCount("agent.session.attach"); calls != 1 {
		t.Fatalf("expected single replay attach call with no gap fallback, got %d", calls)
	}
}

func TestAgentAttachReplayGapFallsBackToFullHydrate(t *testing.T) {
	a := newApp()
	const sid = "sess-replay-gap"
	sess := agentproto.Session{ID: sid, ProjectID: "proj-1", Title: "Gap Recovery", Status: "idle"}
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{Sessions: []agentproto.Session{sess}, Revision: 2})
	sv := a.chatCtrl().State.EnsureSessionView(sid)
	sv.Hydration.Hydrated = true
	sv.LastSeq = 100
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "turn-0", Kind: "user", Text: "first", Completed: true, Status: "completed"},
	}
	sv.RebuildItemIndexes()
	a.chatCtrl().State.Attached[sid] = true

	var attachCalls atomic.Int32
	hydratedDone := make(chan struct{})
	gw := newFakeGateway(localServerID)
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var req struct {
			Hydrate bool `json:"hydrate"`
		}
		_ = json.Unmarshal(raw, &req)
		call := attachCalls.Add(1)
		if call == 1 {
			if req.Hydrate {
				t.Errorf("first attach call should be incremental replay, got hydrate=true")
			}
			// Simulate a lost batch: server claims Replayed=true up to seq 105,
			// but only seq 101..102 ever reached the client.
			return agentproto.HydrateResult{
				Session:  sess,
				Replayed: true,
				ReplayedEvents: []agentproto.SessionEvent{
					{Seq: 101, Type: "turn_started", SessionID: sid, TurnID: "turn-1"},
					{Seq: 102, Type: "item_completed", SessionID: sid, TurnID: "turn-1", ItemID: "cmd-1", Status: "command"},
				},
				LastSeq: 105,
			}, nil
		}
		if !req.Hydrate {
			t.Errorf("second attach call after replay gap must set hydrate=true")
		}
		defer close(hydratedDone)
		return agentproto.HydrateResult{
			Session: sess,
			LastSeq: 105,
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-1",
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "u1", Kind: "user", Text: "fix all", Status: "completed"},
						{ID: "msg-final", Kind: "assistant", Text: "Recovered full answer", Status: "completed"},
					},
				},
			},
		}, nil
	})
	a.gwMgr().SetActiveGateway(gw, localServerID, "Local", "local", 0)

	a.chatCtrl().AgentAttachSession(sid, false)
	select {
	case <-hydratedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("expected automatic full hydrate after replay gap")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !sv.Hydration.AttachInFlight && sv.LastSeq == 105 && sv.LookupRenderItem("turn-1", "msg-final") != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sv.LastSeq != 105 || sv.Status != "idle" || sv.ActiveTurnID != "" {
		t.Fatalf("unexpected view state after gap recovery: seq=%d status=%q active=%q", sv.LastSeq, sv.Status, sv.ActiveTurnID)
	}
	if ans := sv.LookupRenderItem("turn-1", "msg-final"); ans == nil || ans.Text != "Recovered full answer" {
		t.Fatalf("missing recovered final answer: %+v", ans)
	}
	if got := attachCalls.Load(); got != 2 {
		t.Fatalf("attach call count = %d, want 2", got)
	}
}

func TestAgentSessionEventsBatchPreservesIndexAndAttachReconcilesStatus(t *testing.T) {
	a := newApp()
	const localID = "sess-local-batch"
	const remoteNode = "host:peer-batch"
	const remoteRawID = "sess-remote-batch"
	remoteID := qualifyServerEntityID(remoteNode, remoteRawID)

	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: localID, ProjectID: "p1", Status: "idle"}},
		Revision: 1,
	})
	a.gwMgr().RecordServerAgentIndex(remoteNode, agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: remoteRawID, ProjectID: "p2", Status: "idle"}},
		Revision: 1,
	})

	// Split historical batch containing only turn_started (no turn_completed yet)
	// must NOT flip the authoritative sidebar index to running.
	rawLocal, _ := json.Marshal([]agentproto.SessionEvent{
		{Seq: 10, Type: "turn_started", SessionID: localID, TurnID: "t-hist"},
	})
	a.chatCtrl().HandleAgentServerEvent("agent_session_events_batch", rawLocal)
	if s, ok := a.chatCtrl().AgentFindSession(localID); !ok || s.Status != "idle" || s.HasActiveWork() {
		t.Fatalf("local batch replay corrupted index status: %+v", s)
	}

	rawRemote, _ := json.Marshal([]agentproto.SessionEvent{
		{Seq: 10, Type: "turn_started", SessionID: remoteRawID, TurnID: "t-hist"},
	})
	a.gwMgr().HandleMeshNodeEvent(remoteNode, kongrpc.SequencedEvent{Type: "agent_session_events_batch", Data: rawRemote})
	if s, ok := a.chatCtrl().AgentFindSession(remoteID); !ok || s.Status != "idle" || s.HasActiveWork() {
		t.Fatalf("remote batch replay corrupted index status: %+v", s)
	}

	// Disk-cache hydration with a stale running snapshot must NOT overwrite a newer idle index.
	a.chatCtrl().ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session:      agentproto.Session{ID: localID, Status: "running"},
		ActiveTurnID: "t-stale-cache",
		LastSeq:      10,
	}, false, true)
	if s, ok := a.chatCtrl().AgentFindSession(localID); !ok || s.Status != "idle" {
		t.Fatalf("disk cache hydrate clobbered live idle index: %+v", s)
	}

	// Live authoritative attach result MUST reconcile a stale running index back to idle.
	now := time.Now().UnixMilli()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{
			ID: localID, ProjectID: "p1", Status: "running",
			TurnStartedAt: &now, BackgroundTaskCount: 1, BackgroundWakeupPending: true,
		}},
		Revision: 2,
	})
	if !a.chatCtrl().ApplyAgentAttachResult(localID, agentproto.HydrateResult{
		Session: agentproto.Session{ID: localID, Status: "idle"},
		LastSeq: 20,
	}) {
		t.Fatal("expected applyAgentAttachResult to report change when reconciling stale running index")
	}
	if s, ok := a.chatCtrl().AgentFindSession(localID); !ok || s.Status != "idle" || s.HasActiveWork() || s.TurnStartedAt != nil {
		t.Fatalf("live attach did not reconcile stale running index: %+v", s)
	}
	a.gw.Mu.RLock()
	backing := a.gw.LocalAgentIndex.Sessions[0]
	a.gw.Mu.RUnlock()
	if backing.Status != "idle" || backing.HasActiveWork() || backing.TurnStartedAt != nil {
		t.Fatalf("live attach did not reconcile backing local index: %+v", backing)
	}
}

func TestStaleHydrateNeverRollsBackNewerLiveViewAndColdViewCatchesUp(t *testing.T) {
	// Part A: Already-hydrated view at seq 20 (idle) must ignore a stale
	// non-force hydrate response snapshotted at seq 15 (running).
	a := newApp()
	const sid = "sess-stale-hydrate"
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: sid, ProjectID: "p1", Status: "idle"}},
		Revision: 3,
	})
	sv := a.chatCtrl().State.EnsureSessionView(sid)
	sv.Hydration.Hydrated = true
	sv.LastSeq = 20
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "hi", Completed: true, Status: "completed"},
		{ID: "msg-live", TurnID: "turn-1", Kind: "assistant", Text: "Final live answer", Completed: true, Status: "completed"},
	}
	sv.RebuildItemIndexes()

	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session:      agentproto.Session{ID: sid, ProjectID: "p1", Status: "running"},
		ActiveTurnID: "turn-1",
		LastSeq:      15,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1",
			Status: "inProgress",
			Items:  []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "hi", Status: "completed"}},
		}},
	})
	if sv.LastSeq != 20 || sv.Status != "idle" || sv.ActiveTurnID != "" {
		t.Fatalf("stale hydrate rolled back live view: seq=%d status=%q active=%q", sv.LastSeq, sv.Status, sv.ActiveTurnID)
	}
	if ans := sv.LookupRenderItem("turn-1", "msg-live"); ans == nil || ans.Text != "Final live answer" {
		t.Fatalf("stale hydrate wiped live answer: %+v", sv.Items)
	}

	// Part B: Cold unhydrated view that received live events up to seq 20 while
	// its initial hydrate at seq 15 was in flight must load older turns AND
	// trigger an incremental after_seq=15 replay to recover 16..20.
	b := newApp()
	b.winLifecycle.runtimeReady = true
	b.server.Connected = true
	var bMainMu sync.Mutex
	b.shell().Dispatch.RunOnMainHook = func(fn func()) {
		bMainMu.Lock()
		defer bMainMu.Unlock()
		fn()
	}
	const coldID = "sess-cold-catchup"
	b.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: coldID, ProjectID: "p1", Status: "idle"}},
		Revision: 4,
	})
	b.chatCtrl().State.Attached[coldID] = true
	csv := b.chatCtrl().State.EnsureSessionView(coldID)
	csv.Hydration.Hydrated = false
	csv.LastSeq = 20
	csv.Status = "idle"

	catchUpCalled := make(chan uint64, 1)
	gw := newFakeGateway(localServerID)
	gw.Handle("agent.session.attach", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var req struct {
			Hydrate  bool   `json:"hydrate"`
			AfterSeq uint64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &req)
		if !req.Hydrate {
			catchUpCalled <- req.AfterSeq
		}
		return agentproto.HydrateResult{
			Session:  agentproto.Session{ID: coldID, ProjectID: "p1", Status: "idle"},
			Replayed: true,
			ReplayedEvents: []agentproto.SessionEvent{
				{Seq: 19, Type: "item_completed", SessionID: coldID, TurnID: "turn-1", ItemID: "msg-final", Status: "assistant", Text: "Caught up answer"},
				{Seq: 20, Type: "turn_completed", SessionID: coldID, TurnID: "turn-1", Status: "completed"},
			},
			LastSeq: 20,
		}, nil
	})
	b.gwMgr().SetActiveGateway(gw, localServerID, "Local", "local", 0)

	b.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session:      agentproto.Session{ID: coldID, ProjectID: "p1", Status: "running"},
		ActiveTurnID: "turn-1",
		LastSeq:      15,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-0",
			Status: "completed",
			Items:  []agentproto.TurnItem{{ID: "u0", Kind: "user", Text: "older turn", Status: "completed"}},
		}},
	})
	select {
	case gotAfter := <-catchUpCalled:
		if gotAfter != 15 {
			t.Fatalf("catch-up after_seq = %d, want 15", gotAfter)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cold stale hydrate did not trigger incremental catch-up replay")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bMainMu.Lock()
		done := !csv.Hydration.AttachInFlight && csv.LastSeq == 20 && csv.LookupRenderItem("turn-1", "msg-final") != nil
		bMainMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	bMainMu.Lock()
	defer bMainMu.Unlock()
	if csv.LookupRenderItem("turn-0", "u0") == nil || csv.LookupRenderItem("turn-1", "msg-final") == nil {
		t.Fatalf("expected both older turn and caught-up live answer, got %+v", csv.Items)
	}
	if csv.Status != "idle" || csv.ActiveTurnID != "" {
		t.Fatalf("cold catch-up left view active: status=%q active=%q", csv.Status, csv.ActiveTurnID)
	}
}

func TestSettledTurnNeverResurrectedByDelayedTurnStartRPC(t *testing.T) {
	a := newApp()
	const sid = "sess-fast-turn"
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: sid, ProjectID: "p1", Status: "running"}},
		Revision: 1,
	})
	sv := a.chatCtrl().State.EnsureSessionView(sid)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, Type: "turn_started", SessionID: sid, TurnID: "turn-fast"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 2, Type: "turn_completed", SessionID: sid, TurnID: "turn-fast", Status: "completed"})

	// Delayed agent.turn.start RPC response arrives after turn_completed.
	a.chatCtrl().FinishSubmittedTurnOnMain(chat.SubmittedTurnOutcome{
		Req:       chat.AgentTurnSubmitRequest{SessionID: sid},
		Sid:       localServerID,
		Sv:        sv,
		Gen:       a.gwMgr().ServerGenFor(localServerID),
		OutTurnID: "turn-fast",
	})
	if sv.ActiveTurnID != "" || sv.Status != "idle" {
		t.Fatalf("delayed turn.start resurrected settled turn: active=%q status=%q", sv.ActiveTurnID, sv.Status)
	}

	// Same guard for atomic session create.
	a.chatCtrl().ApplyBoundAtomicTurnStart(sv, nil, chat.AgentTurnSubmitRequest{SessionID: sid, Prompt: "quick"}, "turn-fast")
	if sv.ActiveTurnID != "" || sv.Status != "idle" {
		t.Fatalf("delayed atomic create resurrected settled turn: active=%q status=%q", sv.ActiveTurnID, sv.Status)
	}
}

func TestSetAgentSessionStatusUpdatesBackingHostIndex(t *testing.T) {
	a := newApp()
	const sid = "sess-backing-sync"
	now := time.Now().UnixMilli()
	a.gwMgr().RecordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: sid, ProjectID: "p1", Status: "running", TurnStartedAt: &now}},
		Revision: 5,
	})

	a.chatCtrl().SetAgentSessionStatus(sid, "idle", "")
	// Simulate another host updating its index and triggering a merged rebuild.
	a.gwMgr().RebuildMergedAgentIndex()

	got, ok := a.chatCtrl().AgentFindSession(sid)
	if !ok || got.Status != "idle" || got.HasActiveWork() || got.TurnStartedAt != nil {
		t.Fatalf("rebuildMergedAgentIndex resurrected stale running status: %+v", got)
	}
}
