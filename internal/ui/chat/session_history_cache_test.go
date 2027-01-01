package chat

import (
	"context"
	"fmt"
	"path/filepath"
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
func (g *historyTestGateway) CallNode(_ context.Context, _, method string, params, out any) error {
	return g.call(method, params, out)
}

type historyTestHost struct {
	*fakeChatHost
	updates   chan func()
	phoneRoot bool
}

func (h *historyTestHost) PostHubUIUpdate(fn func()) { h.updates <- fn }
func (h *historyTestHost) UsesPhoneSessionRoot() bool {
	if h != nil && h.phoneRoot {
		return true
	}
	return h.fakeChatHost.UsesPhoneSessionRoot()
}

type historyTestGatewayHost struct {
	fakeGatewayHost
	host *historyTestHost
	ctrl *Controller
}

func (*historyTestGatewayHost) IsRuntimeReady() bool     { return true }
func (*historyTestGatewayHost) SetAgentIndexLoaded(bool) {}

// IsAllowQuit keeps the gateway from starting a server of its own.
func (*historyTestGatewayHost) IsAllowQuit() bool { return true }
func (h *historyTestGatewayHost) ApplyAgentIndex(snap agentproto.IndexSnapshot) {
	h.ctrl.State.Index = snap
}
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
		CachedTraceGroups:  map[agentchat.TraceOf][]AgentTimelineGroup{{Key: "t", Steps: 1}: {{Items: old.Items}}},
		CachedDisplayTurns: [][]AgentTurnSegment{{{AnswerItem: item}}}}
	old.TurnDiff = "settled diff"
	old.LastSeq = 99
	old.Hydration.NeedsHydrate = true
	old.SavedPane = agentchat.SessionSavedPaneState{SavedDraft: "unfinished draft", HasSavedPaneState: true}
	old.Disclosures.ExpandedTools["tool"] = true
	old.TimelineGroups = map[string]*AgentTimelineGroupState{"manual": {Override: -1}, "automatic": {}}

	budget := recent.EstimateDetachedHistoryBytes() + small.EstimateDetachedHistoryBytes()
	a.pruneDetachedSessionHistory(budget)
	if len(recent.Items) == 0 || len(small.Items) == 0 || !recent.Hydration.Hydrated || !small.Hydration.Hydrated {
		t.Fatal("small and more recent views fit together and should remain warm")
	}
	if len(old.Items) != 0 || old.LookupRenderItem(item.TurnID, item.ID) != nil || old.TurnCache.TurnMetaFirst != nil ||
		old.TurnCache.CachedTraceGroups != nil || old.TurnCache.CachedDisplayTurns != nil ||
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
	offline := add("@offline/cold")
	diskOnly := add("disk-only")
	paged := add("paged")
	unconfirmed := add("unconfirmed")
	eligible := add("eligible")
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID, blk.SideChatTabs = "visible", []string{"companion"}
	pv := a.State.EnsurePaneView("selection-block")
	pv.Shown, pv.Citations.Selecting = "selected", true
	a.State.Attached["attached"] = true
	busy.Hydration.AttachInFlight = true
	for i := range a.State.Index.Sessions {
		if a.State.Index.Sessions[i].ID == "background" {
			a.State.Index.Sessions[i].BackgroundTaskCount = 1
		}
	}
	optimistic.Items[0].Optimistic = true
	pulling.OlderPull.ActiveItemPulls = 1
	diskOnly.historyRetention.source = sessionHistoryDiskOnly // pin even if a live event already cleared DiskCacheOnly
	unconfirmed.historyRetention.unconfirmedDetach = a.gwMgr.ServerGenFor(gateway.LocalServerID) + 1
	a.ApplyAgentOlderTurns("paged", agentproto.OlderTurnsResult{Turns: []agentproto.HydrateTurn{{TurnID: "earlier", Status: "completed", Items: []agentproto.TurnItem{{
		ID: "first", Kind: "user", Text: "previously loaded beginning", Status: "completed",
	}}}}})
	if len(paged.Items) != 2 || paged.Items[0].ID != "first" {
		t.Fatal("fixture did not page in the older turn")
	}
	a.pruneDetachedSessionHistory(0)
	for _, view := range []*SessionView{visible, companion, selected, attached, busy, background, optimistic, pulling, offline, diskOnly, unconfirmed} {
		if len(view.Items) == 0 || !view.Hydration.Hydrated {
			t.Fatal("evicted a pinned, active, in-flight, or offline history")
		}
	}
	if len(eligible.Items) != 0 || len(paged.Items) != 0 {
		t.Fatal("history that can load again should leave, with its older pages")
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
	view.SavedPane = agentchat.SessionSavedPaneState{SavedDraft: "continue later", HasSavedPaneState: true}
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

func TestOlderPullSeqGuardsAgainstBackgroundHydrateClobber(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true
	a.State.Index.Sessions = []agentproto.Session{{ID: "paged-seq", Status: "idle"}}
	sv := a.State.EnsureSessionView("paged-seq")
	sv.Hydration.Hydrated = true
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-5"
	sv.Items = []*AgentRenderItem{{
		ID: "a-5", TurnID: "turn-5", Kind: "assistant", Status: "completed", Completed: true, Text: "recent answer",
	}}
	sv.IndexRenderItem(sv.Items[0])

	olderReqStarted := make(chan struct{})
	releaseOlderReq := make(chan struct{})
	backend.call = func(method string, _ any, out any) error {
		if method == "agent.session.older_turns" {
			close(olderReqStarted)
			<-releaseOlderReq
			*out.(*agentproto.OlderTurnsResult) = agentproto.OlderTurnsResult{
				Turns: []agentproto.HydrateTurn{{
					TurnID: "turn-1",
					Status: "completed",
					Items:  []agentproto.TurnItem{{ID: "a-1", Kind: "assistant", Status: "completed", Text: "stale older answer"}},
				}},
			}
			return nil
		}
		return fmt.Errorf("unexpected RPC %s", method)
	}

	// Start in-flight older_turns RPC.
	a.agentLoadOlderSession("paged-seq")
	<-olderReqStarted
	if !sv.OlderPull.OlderBusy {
		t.Fatal("expected OlderBusy=true while older_turns RPC is in flight")
	}

	// 1. Background incremental/supplemental hydrate must NOT clobber OlderBusy.
	a.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session:                agentproto.Session{ID: "paged-seq", Status: "idle"},
		IncrementalPrefixTurns: 1,
	}, false, false)
	if !sv.OlderPull.OlderBusy {
		t.Fatal("supplemental background hydrate must preserve OlderBusy for active pull")
	}

	// 2. Force hydrate resets the timeline and bumps OlderPullSeq, invalidating the stale pull.
	a.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "paged-seq", Status: "idle"},
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-fresh",
			Status: "completed",
			Items:  []agentproto.TurnItem{{ID: "a-fresh", Kind: "assistant", Status: "completed", Text: "fresh turn"}},
		}},
	}, true, false)
	if sv.OlderPull.OlderBusy {
		t.Fatal("expected force hydrate to reset OlderBusy")
	}

	close(releaseOlderReq)
	awaitHistoryUIUpdate(t, host)
	for _, it := range sv.Items {
		if it != nil && it.ID == "a-1" {
			t.Fatalf("stale older_turns response was not discarded after force hydrate: %+v", sv.Items)
		}
	}
}

func historyTestResult(text string, seq uint64) agentproto.HydrateResult {
	return agentproto.HydrateResult{Session: agentproto.Session{ID: "cold", Status: "idle"}, LastSeq: seq,
		Turns: []agentproto.HydrateTurn{{TurnID: "cold-turn", Status: "completed",
			Items: []agentproto.TurnItem{{ID: "cold-answer", Kind: "assistant", Status: "completed", Text: text}}}}}
}

func TestSyncAgentAttachmentsRehydratesStuckAttachedSession(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	a.State.Index.Sessions = []agentproto.Session{{ID: "s1", Status: "idle"}}
	blk := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blk.SessionID = "s1"

	sv := a.State.EnsureSessionView("s1")
	sv.Hydration.Hydrated = false
	sv.Hydration.AttachInFlight = false
	sv.Hydration.Hydrating = false
	sv.Hydration.HydrateError = false
	a.State.Attached["s1"] = true

	attachParams := make(chan map[string]any, 1)
	backend.call = func(method string, params, out any) error {
		if method == "agent.session.attach" {
			attachParams <- params.(map[string]any)
			*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
				Session: agentproto.Session{ID: "s1", Status: "idle"},
				LastSeq: 3,
				Turns: []agentproto.HydrateTurn{{
					TurnID: "t1",
					Status: "completed",
					Items:  []agentproto.TurnItem{{ID: "a1", Kind: "assistant", Status: "completed", Text: "recovered reply"}},
				}},
			}
			return nil
		}
		return fmt.Errorf("unexpected RPC %s", method)
	}

	a.SyncAgentAttachments()
	awaitHistoryUIUpdate(t, host)

	select {
	case sent := <-attachParams:
		if sent["session_id"] != "s1" || sent["hydrate"] != true {
			t.Fatalf("expected hydrate attach for stuck attached session s1, got %v", sent)
		}
	default:
		t.Fatal("expected SyncAgentAttachments to issue agent.session.attach for unhydrated attached session")
	}
	if !sv.Hydration.Hydrated || len(sv.Items) != 1 || sv.Items[0].Text != "recovered reply" {
		t.Fatalf("expected stuck attached session to hydrate, hydrated=%v items=%+v", sv.Hydration.Hydrated, sv.Items)
	}
}

func TestReconcileAgentServerConnectedPreservesDiskCacheNeedsHydrate(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true

	blkCold := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blkCold.SessionID = "cold-disk"
	blkWarm := host.layout.CreateBlock(kit.BlockKindAgentChat)
	blkWarm.SessionID = "warm-live"

	svCold := a.State.EnsureSessionView("cold-disk")
	svCold.Hydration.Hydrated = true
	svCold.Hydration.DiskCacheOnly = true
	svCold.Hydration.NeedsHydrate = true
	svCold.LastSeq = 0

	svWarm := a.State.EnsureSessionView("warm-live")
	svWarm.Hydration.Hydrated = true
	svWarm.Hydration.DiskCacheOnly = false
	svWarm.LastSeq = 12

	if !svCold.NeedsFullHydrateOnSameEpochReconnect() {
		t.Fatal("expected DiskCacheOnly view with LastSeq=0 to require full hydrate on same-epoch reconnect")
	}
	if svWarm.NeedsFullHydrateOnSameEpochReconnect() {
		t.Fatal("did not expect warm live view to force full hydrate on same-epoch reconnect")
	}

	attachBySession := make(chan map[string]any, 4)
	backend.call = func(method string, params, out any) error {
		if method == "agent.session.attach" {
			p := params.(map[string]any)
			sid := p["session_id"].(string)
			attachBySession <- p
			if sid == "cold-disk" {
				res := historyTestResult("fresh server reply", 15)
				res.Session.ID = "cold-disk"
				*out.(*agentproto.HydrateResult) = res
			} else {
				*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
					Session:  agentproto.Session{ID: "warm-live", Status: "idle"},
					Replayed: true,
					LastSeq:  12,
				}
			}
			return nil
		}
		return fmt.Errorf("unexpected RPC %s", method)
	}

	a.ReconcileAgentServerConnected(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{
			{ID: "cold-disk", Status: "idle"},
			{ID: "warm-live", Status: "idle"},
		},
	}, true, false)

	if !svCold.Hydration.NeedsHydrate {
		t.Fatal("ReconcileAgentServerConnected cleared NeedsHydrate on DiskCacheOnly session")
	}
	if svWarm.Hydration.NeedsHydrate {
		t.Fatal("ReconcileAgentServerConnected unexpectedly forced NeedsHydrate on warm-live session")
	}

	awaitHistoryUIUpdate(t, host)
	awaitHistoryUIUpdate(t, host)

	seen := make(map[string]map[string]any, 2)
	for range 2 {
		select {
		case sent := <-attachBySession:
			seen[sent["session_id"].(string)] = sent
		default:
			t.Fatal("missing agent.session.attach RPC after reconnect")
		}
	}
	if seen["cold-disk"]["hydrate"] != true || seen["cold-disk"]["after_seq"] != nil {
		t.Fatalf("expected cold-disk to rehydrate from server, got %v", seen["cold-disk"])
	}
	if seen["warm-live"]["hydrate"] != false || seen["warm-live"]["after_seq"] != uint64(12) {
		t.Fatalf("expected warm-live to replay from seq 12, got %v", seen["warm-live"])
	}
	if len(svCold.Items) != 1 || svCold.Items[0].Text != "fresh server reply" {
		t.Fatalf("expected cold-disk items replaced with fresh server reply, got %+v", svCold.Items)
	}
}

func TestSyncAgentAttachmentsMetadataAttachPreservesHydratedReplay(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true
	host.phoneRoot = true

	a.State.Index.Sessions = []agentproto.Session{
		{ID: "warm-pend", Status: "idle", PendingCount: 1},
		{ID: "cold-pend", Status: "idle", PendingCount: 1},
	}

	svWarm := addDetachedHistory(a, "warm-pend", time.Now(), "existing turn")
	svWarm.LastSeq = 20

	svCold := a.State.EnsureSessionView("cold-pend")

	attachBySession := make(chan map[string]any, 4)
	backend.call = func(method string, params, out any) error {
		if method != "agent.session.attach" {
			return fmt.Errorf("unexpected RPC %s", method)
		}
		p := params.(map[string]any)
		sid := p["session_id"].(string)
		attachBySession <- p
		switch sid {
		case "warm-pend":
			*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
				Session:  agentproto.Session{ID: "warm-pend", Status: "idle", PendingCount: 1},
				Replayed: true,
				LastSeq:  20,
				PendingRequests: []agentproto.PendingRequest{{
					ID:        "req-warm",
					SessionID: "warm-pend",
					Kind:      agentproto.PendingRequestCommandExecution,
					Command:   "ls",
				}},
			}
		case "cold-pend":
			*out.(*agentproto.HydrateResult) = agentproto.HydrateResult{
				Session: agentproto.Session{ID: "cold-pend", Status: "idle", PendingCount: 1},
				LastSeq: 7,
				PendingRequests: []agentproto.PendingRequest{{
					ID:        "req-cold",
					SessionID: "cold-pend",
					Kind:      agentproto.PendingRequestCommandExecution,
					Command:   "pwd",
				}},
			}
		}
		return nil
	}

	a.SyncAgentAttachments()
	awaitHistoryUIUpdate(t, host)
	awaitHistoryUIUpdate(t, host)

	seen := make(map[string]map[string]any, 2)
	for range 2 {
		select {
		case sent := <-attachBySession:
			seen[sent["session_id"].(string)] = sent
		default:
			t.Fatal("missing agent.session.attach RPC for pending session")
		}
	}
	if seen["warm-pend"]["hydrate"] != false || seen["warm-pend"]["after_seq"] != uint64(20) || seen["warm-pend"]["batch_replay"] != true {
		t.Fatalf("already-hydrated session must replay after seq 20 instead of resetting cursor, got %v", seen["warm-pend"])
	}
	if seen["cold-pend"]["hydrate"] != false || seen["cold-pend"]["after_seq"] != nil || seen["cold-pend"]["batch_replay"] != nil {
		t.Fatalf("unhydrated pending session must send lightweight metadata attach, got %v", seen["cold-pend"])
	}
	if len(svWarm.PendingRequests) != 1 || svWarm.PendingRequests[0].ID != "req-warm" {
		t.Fatalf("expected warm-pend PendingRequests updated, got %+v", svWarm.PendingRequests)
	}
	if svCold.Hydration.Hydrated {
		t.Fatal("metadata-only attach must keep cold-pend Hydrated=false")
	}
	if len(svCold.PendingRequests) != 1 || svCold.PendingRequests[0].ID != "req-cold" {
		t.Fatalf("expected cold-pend PendingRequests populated, got %+v", svCold.PendingRequests)
	}
}

func TestNonForceHydratePreservesInFlightOlderPull(t *testing.T) {
	a, host, backend := newHistoryTestController(t)
	host.runtimeReady = true
	a.State.Index.Sessions = []agentproto.Session{{ID: "pull-preserve", Status: "idle"}}
	sv := a.State.EnsureSessionView("pull-preserve")
	sv.Hydration.Hydrated = true
	sv.Truncated = true
	sv.OlderPull.OldestLoadedTurnID = "turn-4"
	sv.Items = []*AgentRenderItem{
		{ID: "a-4", TurnID: "turn-4", Kind: "assistant", Status: "completed", Completed: true, Text: "older answer 4"},
		{ID: "a-5", TurnID: "turn-5", Kind: "assistant", Status: "completed", Completed: true, Text: "recent answer 5"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}

	olderReqStarted := make(chan struct{})
	releaseOlderReq := make(chan struct{})
	backend.call = func(method string, _ any, out any) error {
		switch method {
		case "agent.session.older_turns":
			close(olderReqStarted)
			<-releaseOlderReq
			*out.(*agentproto.OlderTurnsResult) = agentproto.OlderTurnsResult{
				Turns: []agentproto.HydrateTurn{{
					TurnID: "turn-3",
					Status: "completed",
					Items:  []agentproto.TurnItem{{ID: "a-3", Kind: "assistant", Status: "completed", Text: "older answer 3"}},
				}},
				HasMore: false,
			}
			return nil
		default:
			return fmt.Errorf("unexpected RPC %s", method)
		}
	}

	a.agentLoadOlderSession("pull-preserve")
	<-olderReqStarted
	if !sv.OlderPull.OlderBusy {
		t.Fatalf("expected OlderBusy true")
	}

	// Non-force hydrate with a newly added recent turn while preserving the older prefix
	// must NOT reset OlderBusy.
	a.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "pull-preserve", Status: "idle"},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-5",
				Status: "completed",
				Items:  []agentproto.TurnItem{{ID: "a-5", Kind: "assistant", Status: "completed", Text: "recent answer 5"}},
			},
			{
				TurnID: "turn-6",
				Status: "completed",
				Items:  []agentproto.TurnItem{{ID: "a-6", Kind: "assistant", Status: "completed", Text: "recent answer 6"}},
			},
		},
		Truncated: true,
	}, false, false)

	if !sv.OlderPull.OlderBusy {
		t.Fatal("non-force hydrate with preserved older prefix clobbered OlderBusy")
	}
	if sv.OlderPull.OldestLoadedTurnID != "turn-4" {
		t.Fatalf("OldestLoadedTurnID = %q, want turn-4", sv.OlderPull.OldestLoadedTurnID)
	}

	// Release older_turns -> still applies cleanly because OlderPullSeq did not bump.
	close(releaseOlderReq)
	awaitHistoryUIUpdate(t, host)
	if sv.OlderPull.OlderBusy || len(sv.Items) == 0 || sv.Items[0].ID != "a-3" {
		t.Fatalf("expected preserved in-flight older_turns to prepend a-3, got %+v", sv.Items)
	}
}

func TestHydrateRunningSessionSettlesStaleHistoricalFailedTurnCommands(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	sess := agentproto.Session{
		ID:                  "sess-hydrate-stale",
		Status:              "running",
		BackgroundTaskCount: 1,
		UserSelection: agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
		},
	}
	a.State.Index.Sessions = []agentproto.Session{sess}

	a.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session:      sess,
		ActiveTurnID: "turn-2",
		LastSeq:      42,
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "failed",
				Items: []agentproto.TurnItem{
					{ID: "cmd-stale-1", Kind: "command", Status: "running", Command: "echo stale"},
					{ID: "sub-keep-1", Kind: "subagent", Status: agentproto.SubagentStatusRunning},
					{ID: "cmp-fail-1", Kind: "compaction", Status: "running"},
				},
			},
			{
				TurnID: "turn-2",
				Status: "inProgress",
				Items: []agentproto.TurnItem{
					{ID: "cmd-live-2", Kind: "command", Status: "running", Command: "echo live"},
				},
			},
		},
	}, false, false)

	sv := a.State.EnsureSessionView(sess.ID)
	cmd1 := sv.LookupRenderItem("turn-1", "cmd-stale-1")
	if cmd1 == nil || !cmd1.Completed || cmd1.Background || cmd1.Status != "completed" {
		t.Fatalf("expected Turn 1 failed command settled and not marked background, got %+v", cmd1)
	}
	cmp1 := sv.LookupRenderItem("turn-1", "cmp-fail-1")
	if cmp1 == nil || !cmp1.Completed || cmp1.Status != "failed" {
		t.Fatalf("expected Turn 1 failed compaction settled as failed, got %+v", cmp1)
	}
	cmd2 := sv.LookupRenderItem("turn-2", "cmd-live-2")
	if cmd2 == nil || cmd2.Completed || cmd2.Status != "running" {
		t.Fatalf("expected active Turn 2 command to remain running, got %+v", cmd2)
	}

	// Older turn paging also settles stale historical running commands while running.
	a.ApplyAgentOlderTurns(sess.ID, agentproto.OlderTurnsResult{
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-0",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: "cmd-older-0", Kind: "command", Status: "running"},
				{ID: "th-older-0", Kind: "thought", Status: "completed"},
			},
		}},
	})
	cmd0 := sv.LookupRenderItem("turn-0", "cmd-older-0")
	if cmd0 == nil || !cmd0.Completed || cmd0.Background || cmd0.Status != "completed" {
		t.Fatalf("expected paged older Turn 0 stale command settled, got %+v", cmd0)
	}
}

// What a step held while running never stands in for its whole output.
func TestRunningStepOutputIsNotTakenForAllOfIt(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	a.State.Index.Sessions = []agentproto.Session{{ID: "steps", Status: "running"}}
	turn := func(status string, output string, truncated bool) agentproto.HydrateResult {
		return agentproto.HydrateResult{
			Session:      agentproto.Session{ID: "steps", Status: "running"},
			ActiveTurnID: "t",
			Turns: []agentproto.HydrateTurn{{TurnID: "t", Status: "running", Items: []agentproto.TurnItem{
				{ID: "cmd", Kind: "command", Status: status, Output: output, DetailTruncated: truncated, HasDetail: truncated},
			}}},
		}
	}
	a.ApplyAgentHydrateResultWithOptions(turn("running", "first line", false), false, false)
	a.ApplyAgentHydrateResultWithOptions(turn("completed", "", true), false, false)
	cur := a.State.EnsureSessionView("steps").LookupRenderItem("t", "cmd")
	if cur == nil || !cur.DetailMeta.DetailTruncated {
		t.Fatalf("partial output taken for all of it: %+v", cur)
	}
}

// A chat reopened from its copy knows as much about itself as before: which
// steps are still to load, and how many a turn has in all.
func TestAPartlyHeldTurnSurvivesTheCopyOnDisk(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	a.gwMgr.InitClientCacheAt(filepath.Join(t.TempDir(), clientcache.FileName))
	sess := agentproto.Session{ID: "long", Status: "idle"}
	a.State.Index.Sessions = []agentproto.Session{sess}
	closed := agentproto.TurnItem{ID: "s31", Kind: "command", Command: "make", Status: "completed", HasDetail: true, DetailTruncated: true}
	a.ApplyAgentHydrateResult(agentproto.HydrateResult{Session: sess, Truncated: true, Turns: []agentproto.HydrateTurn{
		{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{{ID: "u1", Kind: "user", Text: "Hello", Status: "completed"}}},
		{TurnID: "t2", Status: "completed", ItemCount: 40, EarlierStepsBefore: "s31", Items: []agentproto.TurnItem{closed, {ID: "a", Kind: "assistant", Text: "Done", Status: "completed"}}},
	}})
	store := a.gw.Cache.Store
	a.gwMgr.FlushClientCacheSaveSessionOnMain(sess.ID)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, ok, err := store.LoadSession(sess.ID); err != nil || time.Now().After(deadline) {
			t.Fatalf("no copy was saved: %v", err)
		} else if ok {
			break
		}
	}

	a.State.EnsureSessionView(sess.ID).evictDetachedHistory()
	if !a.gwMgr.HydrateSessionFromClientCache(sess.ID) {
		t.Fatal("the chat did not open from its copy")
	}
	sv := a.State.EnsureSessionView(sess.ID)
	if state := sv.OlderPull.EarlierSteps["t2"]; state == nil || state.Before != "s31" || sv.TurnServerItemCount["t2"] != 40 {
		t.Errorf("steps still to load: %+v, of %d steps, want those before s31 of 40", state, sv.TurnServerItemCount["t2"])
	}
	if step := sv.LookupRenderItem("t2", "s31"); step == nil || !step.DetailMeta.DetailTruncated || !step.DetailMeta.HasDetail {
		t.Errorf("a closed step came back as %+v, want one whose contents load", step)
	}
	if !sv.Truncated || sv.OlderPull.OldestLoadedTurnID != "t1" {
		t.Errorf("older turns: more %v before %q, want more before t1", sv.Truncated, sv.OlderPull.OldestLoadedTurnID)
	}
}
