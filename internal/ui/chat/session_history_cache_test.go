package chat

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/clientcache"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type historyTestGateway struct {
	gateway.Client
	call func(method string, params, out any) error
}

func (*historyTestGateway) Connected() bool { return true }
func (*historyTestGateway) HostID() string  { return "test-ingress" }
func (g *historyTestGateway) CallNode(_ context.Context, _, method string, params, out any) (uint64, error) {
	return 0, g.call(method, params, out)
}

type historyTestHost struct {
	*fakeChatHost
	updates chan func()
}

func (h *historyTestHost) PostHubUIUpdate(fn func()) { h.updates <- fn }

type historyTestGatewayHost struct {
	fakeGatewayHost
	host *historyTestHost
	ctrl *Controller
}

func (*historyTestGatewayHost) IsRuntimeReady() bool { return true }
func (h *historyTestGatewayHost) LookupSessionCore(id string) *agentchat.SessionCore {
	return h.ctrl.State.Sessions[id].core()
}
func (h *historyTestGatewayHost) EnsureSessionCore(id string) *agentchat.SessionCore {
	return h.ctrl.State.EnsureSessionView(id).core()
}
func (h *historyTestGatewayHost) FindSession(id string) (agentproto.Session, bool) {
	return h.ctrl.AgentFindSession(id)
}
func (h *historyTestGatewayHost) ApplyAgentHydrateResultWithOptions(res agentproto.HydrateResult, force, fromDisk bool) {
	h.ctrl.ApplyAgentHydrateResultWithOptions(res, force, fromDisk)
}
func (h *historyTestGatewayHost) PostHubUIUpdate(fn func()) { h.host.PostHubUIUpdate(fn) }

type historyTestStore struct {
	clientcache.Store
	snapshot clientcache.CachedSessionHydrate
	writes   chan clientcache.CachedSessionHydrate
}

func (s *historyTestStore) LoadSession(id string) (clientcache.CachedSessionHydrate, bool, error) {
	return s.snapshot, id == s.snapshot.SessionID, nil
}
func (s *historyTestStore) SaveSession(fresh clientcache.CachedSessionHydrate) error {
	// Keep serving the old snapshot to model a rapid reopen before a write commits.
	s.writes <- fresh
	return nil
}
func (*historyTestStore) Close() error { return nil }

func newHistoryTestController(t *testing.T) (*Controller, *historyTestHost, *historyTestGateway) {
	t.Helper()
	host := &historyTestHost{fakeChatHost: newFakeChatHost(), updates: make(chan func(), 8)}
	gHost := &historyTestGatewayHost{host: host}
	p, rt := prefs.Default(), gateway.NewRuntime()
	backend := &historyTestGateway{}
	rt.Client = backend
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: gHost,
		Srv: &gateway.ServerRuntime{Gen: 1, Status: kongproto.ServerStatus{InstanceID: "epoch"}}})
	ctrl := New(host, mgr, &rt, &p)
	ctrl.State.StateDir = t.TempDir()
	gHost.ctrl = ctrl
	t.Cleanup(mgr.CloseClientCache)
	return ctrl, host, backend
}

func addDetachedHistory(a *Controller, id string, viewed time.Time, text string) *SessionView {
	a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: id, Status: "idle"})
	sv := a.State.EnsureSessionView(id)
	sv.Status, sv.Hydration.Hydrated, sv.Hydration.LastViewedAt = "idle", true, viewed
	it := &AgentRenderItem{ID: id + "-answer", TurnID: id + "-turn", Kind: "assistant", Status: "completed", Completed: true, Text: text}
	sv.Items = []*AgentRenderItem{it}
	sv.IndexRenderItem(it)
	return sv
}

func TestDetachedSessionHistoryBudgetKeepsRecentAndPreservesSessionState(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	now := time.Now()
	old := addDetachedHistory(a, "old", now.Add(-time.Hour), strings.Repeat("a", 4096))
	recent := addDetachedHistory(a, "recent", now, strings.Repeat("b", 4096))
	small := addDetachedHistory(a, "small", now.Add(-time.Minute), "short")
	item := old.Items[0]
	old.TurnCache = agentchat.SessionTurnCache{TurnMetaFirst: item, TurnFirstUserPtr: map[string]*AgentRenderItem{"t": item},
		CachedTraceGroups:  map[string][]AgentTimelineGroup{"t": {{Items: old.Items}}},
		CachedDisplayTurns: [][]AgentTurnSegment{{{AnswerItem: item}}}}
	old.ArtideckReviewItems = map[string]*AgentRenderItem{"t": item}
	old.LatestArtideckReview = item
	old.TurnDiff = "settled diff"
	old.LastSeq = 99
	old.Hydration.NeedsHydrate = true
	old.SavedPane = agentchat.SessionSavedPaneState{SavedDraft: "unfinished draft", HasSavedPaneState: true, SavedPinnedBottom: true}
	old.Disclosures.ExpandedTools["tool"] = true
	old.TimelineGroups = map[string]*AgentTimelineGroupState{"manual": {Override: -1}, "automatic": {}}

	budget := recent.EstimateDetachedHistoryBytes() + small.EstimateDetachedHistoryBytes()
	a.pruneDetachedSessionHistory(budget)
	if len(recent.Items) == 0 || len(small.Items) == 0 || !recent.Hydration.Hydrated || !small.Hydration.Hydrated {
		t.Fatal("small and more recent views fit together and should remain warm")
	}
	if len(old.Items) != 0 || old.LookupRenderItem(item.TurnID, item.ID) != nil || old.TurnCache.TurnMetaFirst != nil ||
		old.TurnCache.CachedTraceGroups != nil || old.TurnCache.CachedDisplayTurns != nil || old.LatestArtideckReview != nil ||
		old.TurnDiff != "" || old.LastSeq != 0 || old.Hydration.Hydrated || !old.needsHistoryHydrate() {
		t.Fatalf("the oldest view should release all heavyweight timeline references and require hydration")
	}
	if old.SavedPane.SavedDraft != "unfinished draft" || !old.Disclosures.ExpandedTools["tool"] ||
		old.TimelineGroups["manual"].Override != -1 || old.TimelineGroups["automatic"] != nil {
		t.Fatal("eviction did not preserve the draft/disclosure choices or kept a disposable group cache")
	}
}

func TestDetachedSessionHistoryPinsWorkspaceAndNonRecoverableViews(t *testing.T) {
	a, host, _ := newHistoryTestController(t)
	add := func(id string) *SessionView { return addDetachedHistory(a, id, time.Now(), "history to keep") }
	visible := add("visible")
	companion := add("companion")
	selected := add("selected")
	attached := add("attached")
	busy := add("busy")
	background := add("background")
	optimistic := add("optimistic")
	pulling := add("pulling")
	anchored := add("anchored")
	offline := add("@offline/cold")
	diskOnly := add("disk-only")
	paged := add("paged")
	unconfirmed := add("unconfirmed")
	eligible := add("eligible")
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID, blk.SideChatTabs = "visible", []string{"companion"}
	pv := a.State.EnsurePaneView("selection-block")
	pv.ScrollAnchor.LastSessionID, pv.MdLayout.HasChatSelection = "selected", true
	a.State.Attached["attached"] = true
	busy.Hydration.AttachInFlight = true
	for i := range a.State.Index.Sessions {
		if a.State.Index.Sessions[i].ID == "background" {
			a.State.Index.Sessions[i].BackgroundTaskCount = 1
		}
	}
	optimistic.Items[0].Optimistic = true
	pulling.OlderPull.ActiveItemPulls = 1
	anchored.SavedPane = agentchat.SessionSavedPaneState{HasSavedPaneState: true, SavedScrollY: 2048, SavedPinnedBottom: false}
	diskOnly.historyRetention.source = sessionHistoryDiskOnly // pin even if a live event already cleared DiskCacheOnly
	unconfirmed.historyRetention.unconfirmedDetach = a.gwMgr.ServerGenFor(gateway.LocalServerID) + 1
	// Run the real page merge rather than setting the retention flag directly.
	a.ApplyAgentOlderTurns("paged", agentproto.OlderTurnsResult{Turns: []agentproto.HydrateTurn{{TurnID: "earlier", Status: "completed", Items: []agentproto.TurnItem{{
		ID: "first", Kind: "user", Text: "previously loaded beginning", Status: "completed",
	}}}}})
	if len(paged.Items) != 2 || paged.Items[0].ID != "first" {
		t.Fatal("fixture did not page in the older turn")
	}
	a.pruneDetachedSessionHistory(0)
	for _, view := range []*SessionView{visible, companion, selected, attached, busy, background, optimistic, pulling, anchored, offline, diskOnly, paged, unconfirmed} {
		if len(view.Items) == 0 || !view.Hydration.Hydrated {
			t.Fatal("evicted a pinned, active, in-flight, anchored, or offline history")
		}
	}
	if len(eligible.Items) != 0 || paged.Items[0].ID != "first" || anchored.SavedPane.SavedScrollY != 2048 {
		t.Fatal("expected eligible history to evict without dropping older turns or the saved scroll position")
	}
}

func awaitHistoryUIUpdate(t *testing.T, host *historyTestHost) {
	t.Helper()
	select {
	case update := <-host.updates:
		update()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for history lifecycle completion")
	}
}

func TestDetachedSessionHistoryWaitsForDetachAndReopensFromStaleDisk(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	// Count each row's uncompressed body like production, without allocating a
	// large fixture: the texts deliberately share this backing string.
	body := strings.Repeat("x", 1<<20)
	view := addDetachedHistory(a, "cold", time.Now(), body)
	for i := 1; i < 33; i++ {
		it := &AgentRenderItem{ID: fmt.Sprint("answer-", i), TurnID: "cold-turn", Kind: "assistant",
			Text: body, Status: "completed", Completed: true}
		view.Items = append(view.Items, it)
		view.IndexRenderItem(it)
	}
	view.LastSeq = 10
	view.SavedPane = agentchat.SessionSavedPaneState{SavedDraft: "continue later", HasSavedPaneState: true, SavedPinnedBottom: true}
	view.Disclosures.ExpandedTools["tool"] = true
	store := &historyTestStore{writes: make(chan clientcache.CachedSessionHydrate, 2), snapshot: clientcache.CachedSessionHydrate{
		SessionID: "cold", InstanceID: "epoch", LastSeq: 9, Hydrate: historyTestResult("stale disk reply", 9),
	}}
	a.gw.Cache.Store = store
	// Some writers schedule a snapshot without setting CacheDirty.
	a.gwMgr.ScheduleClientCacheSaveSession("cold")
	a.State.Attached["cold"] = true
	detachRPC := make(chan struct{})
	attachParams := make(chan map[string]any, 1)
	backend.call = func(method string, params, out any) error {
		switch method {
		case "agent.session.detach":
			<-detachRPC
		case "agent.session.attach":
			attachParams <- params.(map[string]any)
			*out.(*agentproto.HydrateResult) = historyTestResult("authoritative reply", 11)
		default:
			return fmt.Errorf("unexpected RPC %s", method)
		}
		return nil
	}
	a.SyncAgentAttachments()
	a.pruneDetachedSessionHistory(0)
	beforeDetach := len(view.Items)
	close(detachRPC)
	if beforeDetach != 33 {
		t.Fatal("history was evicted before the detach RPC completed")
	}
	awaitHistoryUIUpdate(t, host)
	if len(view.Items) != 0 || view.Hydration.Hydrated {
		t.Fatal("confirmed detach did not prune over-budget history")
	}
	select {
	case write := <-store.writes:
		if write.LastSeq != 10 || len(write.Hydrate.Turns) != 1 || len(write.Hydrate.Turns[0].Items) != 33 {
			t.Fatal("pruning starved the pending offline disk snapshot")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending cache snapshot was not captured before pruning")
	}
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID = "cold"
	a.SyncAgentAttachments()
	if !view.Hydration.Hydrated || view.LastSeq != 9 || len(view.Items) != 1 || view.Items[0].Text != "stale disk reply" {
		t.Fatal("same-epoch disk history should render immediately while the authoritative attach runs")
	}
	awaitHistoryUIUpdate(t, host)
	select {
	case sent := <-attachParams:
		if sent["hydrate"] != true || sent["after_seq"] != nil || sent["batch_replay"] != nil || sent["known_turns"] != nil {
			t.Fatalf("evicted view trusted the stale disk cursor or fingerprints: %v", sent)
		}
	default:
		t.Fatal("backend did not receive an attach RPC")
	}
	if !view.Hydration.Hydrated || view.needsHistoryHydrate() || view.LastSeq != 11 || len(view.Items) != 1 || view.Items[0].Text != "authoritative reply" {
		t.Fatal("cold attach did not replace the disk placeholder with current history")
	}
	if view.SavedPane.SavedDraft != "continue later" || !view.Disclosures.ExpandedTools["tool"] {
		t.Fatal("reopening discarded the saved draft or disclosure choice")
	}
}

func TestDetachedSessionHistoryReplayedDiskBecomesRecoverable(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	a.State.Index.Sessions = []agentproto.Session{{ID: "cold", Status: "idle"}}
	a.gw.Cache.Store = &historyTestStore{snapshot: clientcache.CachedSessionHydrate{
		SessionID: "cold", InstanceID: "epoch", LastSeq: 9, Hydrate: historyTestResult("cached reply", 9),
	}, writes: make(chan clientcache.CachedSessionHydrate, 1)}
	detachFails := true
	attachParams := make(chan map[string]any, 1)
	backend.call = func(method string, params, out any) error {
		switch method {
		case "agent.session.attach":
			attachParams <- params.(map[string]any)
			*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{Session: agentproto.Session{ID: "cold", Status: "idle"}, Replayed: true, LastSeq: 9}
		case "agent.session.detach":
			if detachFails {
				return fmt.Errorf("connection lost during detach")
			}
		default:
			return fmt.Errorf("unexpected RPC %s", method)
		}
		return nil
	}
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID = "cold"
	a.SyncAgentAttachments()
	awaitHistoryUIUpdate(t, host)
	select {
	case sent := <-attachParams:
		if sent["hydrate"] != false || sent["after_seq"] != uint64(9) || sent["batch_replay"] != true {
			t.Fatalf("an already saved same-epoch history should still support replay: %v", sent)
		}
	default:
		t.Fatal("backend did not receive an attach RPC")
	}
	blk.SessionID = ""
	a.SyncAgentAttachments()
	awaitHistoryUIUpdate(t, host)
	a.pruneDetachedSessionHistory(0)
	view := a.State.Sessions["cold"]
	if len(view.Items) != 1 || view.Items[0].Text != "cached reply" {
		t.Fatal("failed detach must keep history resident because the subscription may still be live")
	}

	detachFails = false
	a.agentDetachSession("cold")
	awaitHistoryUIUpdate(t, host)
	a.pruneDetachedSessionHistory(0)
	if len(view.Items) != 0 || !view.needsHistoryHydrate() {
		t.Fatal("a verified disk history should be evictable after confirmed detach")
	}
}

func historyTestResult(text string, seq uint64) agentproto.HydrateResult {
	return agentproto.HydrateResult{Session: agentproto.Session{ID: "cold", Status: "idle"}, LastSeq: seq,
		Turns: []agentproto.HydrateTurn{{TurnID: "cold-turn", Status: "completed",
			Items: []agentproto.TurnItem{{ID: "cold-answer", Kind: "assistant", Status: "completed", Text: text}}}}}
}
