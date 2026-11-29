package main

import (
	"kong/internal/agentproto"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/clientcache"
	translationui "kong/internal/ui/chat/translation"
)

func TestClientCacheColdStartAndKnownTurnFingerprints(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)

	// 1. Seed client-cache.db with a local node index, a peer node index, and a settled session.
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("clientcache.Open: %v", err)
	}
	if err := st.SaveNodeIndex(clientcache.CachedNodeIndex{
		NodeID:     localServerID,
		InstanceID: "local-inst-1",
		Revision:   12,
		AgentIndex: agentproto.IndexSnapshot{
			Revision: 12,
			Projects: []agentproto.Project{{ID: "p1", Name: "LocalProj", RootPath: "/tmp/p1"}},
			Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Cached Local"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex local: %v", err)
	}
	if err := st.SaveNodeIndex(clientcache.CachedNodeIndex{
		NodeID:     "peer-dev",
		InstanceID: "peer-inst-7",
		Revision:   34,
		AgentIndex: agentproto.IndexSnapshot{
			Revision: 34,
			Projects: []agentproto.Project{{ID: "p2", Name: "RemoteProj", RootPath: "/tmp/p2"}},
			Sessions: []agentproto.Session{{ID: "s2", ProjectID: "p2", Title: "Cached Remote"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex peer: %v", err)
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s1",
		ServerID:   localServerID,
		InstanceID: "local-inst-1",
		LastSeq:    88,
		Hydrate: agentproto.HydrateResult{
			Session: agentproto.Session{ID: "s1", ProjectID: "p1", Title: "Cached Local", Status: "idle"},
			LastSeq: 88,
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-1",
					Status: "completed",
					Items: []agentproto.TurnItem{
						{ID: "u1", Kind: "user", Text: "hi", Status: "completed"},
						{ID: "t1", Kind: "command", Command: "ls", Output: "trimmed...", DetailTruncated: true, Status: "completed"},
						{ID: "c1", Kind: "compaction", Status: "completed"},
						{ID: "c2", Kind: "compaction", Status: "completed"},
						{ID: "a1", Kind: "assistant", Text: "done", Status: "completed"},
					},
				},
				{
					TurnID:         "turn-2",
					Status:         "completed",
					ItemsTruncated: true,
					OmittedItems:   3,
					OmittedBefore:  "a2",
					Items: []agentproto.TurnItem{
						{ID: "u2", Kind: "user", Text: "more", Status: "completed"},
						{ID: "a2", Kind: "assistant", Text: "ok", Status: "completed"},
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	// 2. Cold-start app loads cached indexes and populates KnownPeerRevisions immediately.
	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()

	if !a.agent.indexLoaded || a.gw.localAgentIndex.Revision != 12 {
		t.Fatalf("expected local cached index rev=12, got loaded=%v rev=%d", a.agent.indexLoaded, a.gw.localAgentIndex.Revision)
	}
	if a.server.status.InstanceID != "local-inst-1" {
		t.Fatalf("expected cached local instance ID, got %q", a.server.status.InstanceID)
	}
	peers := a.currentKnownPeerRevisions()
	if cur := peers["peer-dev"]; cur.InstanceID != "peer-inst-7" || cur.Revision != 34 {
		t.Fatalf("expected peer-dev cursor (peer-inst-7, 34), got %+v", cur)
	}

	// 3. Hydrating s1 from client-cache.db renders immediately with sameEpoch -> needsHydrate=false.
	if !a.hydrateSessionFromClientCache("s1") {
		t.Fatal("expected hydrateSessionFromClientCache(s1) to succeed")
	}
	sv := a.agent.ensureSessionView("s1")
	if !sv.hydration.hydrated || sv.hydration.needsHydrate || sv.lastSeq != 88 {
		t.Fatalf("expected hydrated=true needsHydrate=false lastSeq=88, got %v %v %d",
			sv.hydration.hydrated, sv.hydration.needsHydrate, sv.lastSeq)
	}

	// 4. Verify known_turns preserves raw server item count (5 despite compaction merge),
	//    keeps completed status despite DetailTruncated=true, and preserves OmittedItems=3.
	known := buildKnownTurnFingerprints(sv)
	if len(known) != 2 {
		t.Fatalf("expected 2 known turns, got %+v", known)
	}
	if known[0].TurnID != "turn-1" || known[0].Status != "completed" || known[0].ItemCount != 5 || known[0].OmittedItems != 0 {
		t.Fatalf("unexpected turn-1 fingerprint: %+v", known[0])
	}
	if known[1].TurnID != "turn-2" || known[1].Status != "completed" || known[1].ItemCount != 2 || known[1].OmittedItems != 3 {
		t.Fatalf("unexpected turn-2 fingerprint: %+v", known[1])
	}

	// 5. Verify server TrimHydrateResultForKnownTurns matches BOTH turns cleanly (0 turns resent!).
	serverRes := agentproto.HydrateResult{
		Turns: []agentproto.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items:  make([]agentproto.TurnItem, 5),
			},
			{
				TurnID:         "turn-2",
				Status:         "completed",
				ItemsTruncated: true,
				OmittedItems:   3,
				Items:          make([]agentproto.TurnItem, 2),
			},
		},
	}
	agentsvc.TrimHydrateResultForKnownTurns(&serverRes, known)
	if serverRes.IncrementalPrefixTurns != 2 || len(serverRes.Turns) != 0 {
		t.Fatalf("expected full 2-turn prefix match with 0 turns resent, got prefix=%d turns=%d",
			serverRes.IncrementalPrefixTurns, len(serverRes.Turns))
	}
}

func TestClientCacheDiscardsTransientTranslationOverlayAndRepairsTurn(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)

	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("clientcache.Open: %v", err)
	}
	if err := st.SaveNodeIndex(clientcache.CachedNodeIndex{
		NodeID:     localServerID,
		InstanceID: "local-inst-2",
		Revision:   5,
		AgentIndex: agentproto.IndexSnapshot{
			Revision: 5,
			Projects: []agentproto.Project{{ID: "p1", Name: "Proj", RootPath: "/tmp/p1"}},
			Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Cached"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex: %v", err)
	}
	translating := &agentproto.TurnItemOverlay{
		PluginID:    translationui.PluginID,
		Kind:        "assistant_translation",
		Status:      "translating",
		UpdatedAtMs: 100,
	}
	ready := &agentproto.TurnItemOverlay{
		PluginID:    translationui.PluginID,
		Kind:        "assistant_translation",
		Status:      "ready",
		Translated:  "构建成功。",
		UpdatedAtMs: 90,
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s1",
		ServerID:   localServerID,
		InstanceID: "local-inst-2",
		LastSeq:    40,
		Hydrate: agentproto.HydrateResult{
			Session: agentproto.Session{ID: "s1", ProjectID: "p1", Title: "Cached", Status: "idle"},
			LastSeq: 40,
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "turn-live",
					Status: "completed",
					Items: []agentproto.TurnItem{{
						ID:     "a1",
						Kind:   "assistant",
						Text:   "Build succeeded.",
						Status: "completed",
						ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
							translationui.PluginID: translating,
						},
					}},
				},
				{
					TurnID: "turn-done",
					Status: "completed",
					Items: []agentproto.TurnItem{{
						ID:     "a2",
						Kind:   "assistant",
						Text:   "Done.",
						Status: "completed",
						ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
							translationui.PluginID: ready,
						},
					}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()
	if !a.hydrateSessionFromClientCache("s1") {
		t.Fatal("expected hydrateSessionFromClientCache(s1) to succeed")
	}
	sv := a.agent.ensureSessionView("s1")

	// The in-flight progress marker cannot survive a restart, so it must be gone
	// from the restored view while the settled ready overlay stays intact.
	var liveItem, doneItem *agentRenderItem
	for _, it := range sv.items {
		switch it.ID {
		case "a1":
			liveItem = it
		case "a2":
			doneItem = it
		}
	}
	if liveItem == nil || doneItem == nil {
		t.Fatalf("expected both cached items restored, got %+v", sv.items)
	}
	if ov := liveItem.ExtensionOverlays[translationui.PluginID]; ov != nil {
		t.Fatalf("expected transient translating overlay discarded, got %+v", ov)
	}
	if ov := doneItem.ExtensionOverlays[translationui.PluginID]; ov == nil || ov.Status != "ready" {
		t.Fatalf("expected ready overlay preserved, got %+v", ov)
	}

	// The affected turn must be re-fetched and must not be trimmed by known_turns.
	if !sv.hydration.needsHydrate {
		t.Fatal("expected needsHydrate=true after discarding a transient overlay")
	}
	if !sv.hydration.repairTurns["turn-live"] {
		t.Fatalf("expected turn-live marked for repair, got %+v", sv.hydration.repairTurns)
	}
	if sv.hydration.repairTurns["turn-done"] {
		t.Fatalf("expected unaffected turn-done left alone, got %+v", sv.hydration.repairTurns)
	}
	known := buildKnownTurnFingerprints(sv)
	for _, fp := range known {
		if fp.TurnID == "turn-live" {
			t.Fatalf("repair turn must be excluded from known_turns, got %+v", known)
		}
	}
	if len(known) != 1 || known[0].TurnID != "turn-done" {
		t.Fatalf("expected only turn-done in known_turns, got %+v", known)
	}

	// A real server hydrate clears the repair mark once the turn comes back.
	a.applyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "s1", ProjectID: "p1", Title: "Cached", Status: "idle"},
		Turns:   []agentproto.HydrateTurn{{TurnID: "turn-live", Status: "completed", Items: []agentproto.TurnItem{{ID: "a1", Kind: "assistant", Text: "Build succeeded.", Status: "completed"}}}},
	}, false, false)
	if sv.hydration.repairTurns["turn-live"] {
		t.Fatalf("expected repair mark cleared after authoritative hydrate, got %+v", sv.hydration.repairTurns)
	}
}

func TestClientCacheHydrateAlignsStaleRunningSnapshotWithLiveIdleIndex(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "client-cache.db")
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s-cached-running",
		ServerID:   localServerID,
		InstanceID: "inst-1",
		LastSeq:    42,
		Hydrate: agentproto.HydrateResult{
			Session:      agentproto.Session{ID: "s-cached-running", ProjectID: "p1", Title: "Mid-Turn Cache", Status: "running"},
			ActiveTurnID: "turn-1",
			LastSeq:      42,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-1",
				Status: "inProgress",
				Items:  []agentproto.TurnItem{{ID: "cmd-1", Kind: "command", Status: "running"}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()
	a.recordLocalAgentIndex(agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "s-cached-running", ProjectID: "p1", Title: "Mid-Turn Cache", Status: "idle"}},
		Revision: 9,
	})
	if !a.hydrateSessionFromClientCache("s-cached-running") {
		t.Fatal("expected hydrateSessionFromClientCache to succeed")
	}
	sv := a.agent.ensureSessionView("s-cached-running")
	if sv.status != "idle" || sv.activeTurnID != "" {
		t.Fatalf("disk cache flashed stale running state despite live idle index: status=%q active=%q", sv.status, sv.activeTurnID)
	}
	if sess, ok := a.agentFindSession("s-cached-running"); !ok || sess.Status != "idle" || sess.HasActiveWork() {
		t.Fatalf("live idle index mutated by disk cache: %+v", sess)
	}
}

func TestClientCacheCrossEpochResetsLastSeq(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s-cross-epoch",
		ServerID:   localServerID,
		InstanceID: "inst-old",
		LastSeq:    2500,
		Hydrate: agentproto.HydrateResult{
			Session: agentproto.Session{ID: "s-cross-epoch", ProjectID: "p1", Title: "Cross Epoch", Status: "idle"},
			LastSeq: 2500,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-old",
				Status: "completed",
				Items:  []agentproto.TurnItem{{ID: "u-old", Kind: "user", Text: "Old prompt", Status: "completed"}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()
	a.server.status.InstanceID = "inst-new"

	if !a.hydrateSessionFromClientCache("s-cross-epoch") {
		t.Fatal("expected hydrateSessionFromClientCache to succeed")
	}
	sv := a.agent.ensureSessionView("s-cross-epoch")
	if sv.lastSeq != 0 {
		t.Fatalf("expected cross-epoch cache load to reset lastSeq to 0, got %d", sv.lastSeq)
	}
	if !sv.hydration.needsHydrate || !sv.hydration.diskCacheOnly {
		t.Fatalf("expected needsHydrate=true diskCacheOnly=true, got %v %v", sv.hydration.needsHydrate, sv.hydration.diskCacheOnly)
	}

	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "s-cross-epoch",
		TurnID:    "turn-new",
		Seq:       5,
		Status:    "running",
	})
	if sv.lastSeq != 5 || sv.activeTurnID != "turn-new" {
		t.Fatalf("expected live event at Seq=5 to apply after cross-epoch reset, got lastSeq=%d activeTurnID=%q", sv.lastSeq, sv.activeTurnID)
	}
	if sv.hydration.diskCacheOnly {
		t.Fatal("expected live event to clear diskCacheOnly")
	}
}

func TestClientCacheDiskOnlyAcceptsLowerSeqAuthoritativeHydrate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s-disk-overwrite",
		ServerID:   localServerID,
		InstanceID: "inst-old",
		LastSeq:    2500,
		Hydrate: agentproto.HydrateResult{
			Session: agentproto.Session{ID: "s-disk-overwrite", ProjectID: "p1", Title: "Disk Only", Status: "idle"},
			LastSeq: 2500,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-cached",
				Status: "completed",
				Items:  []agentproto.TurnItem{{ID: "u-cached", Kind: "user", Text: "Cached text", Status: "completed"}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()
	a.server.status.InstanceID = "inst-old"

	if !a.hydrateSessionFromClientCache("s-disk-overwrite") {
		t.Fatal("expected hydrateSessionFromClientCache to succeed")
	}
	sv := a.agent.ensureSessionView("s-disk-overwrite")
	if sv.lastSeq != 2500 || !sv.hydration.diskCacheOnly {
		t.Fatalf("expected initial disk load with lastSeq=2500 diskCacheOnly=true, got %d %v", sv.lastSeq, sv.hydration.diskCacheOnly)
	}

	// Authoritative server hydrate from a reset epoch carries lower LastSeq=50 and must overwrite disk cache.
	a.applyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "s-disk-overwrite", ProjectID: "p1", Title: "Disk Only", Status: "idle"},
		LastSeq: 50,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-fresh",
			Status: "completed",
			Items: []agentproto.TurnItem{
				{ID: "u-fresh", Kind: "user", Text: "Fresh prompt", Status: "completed"},
				{ID: "a-fresh", Kind: "assistant", Text: "Fresh answer", Status: "completed"},
			},
		}},
	}, false, false)

	if sv.lastSeq != 50 {
		t.Fatalf("expected authoritative lower-seq hydrate to reset lastSeq=50, got %d", sv.lastSeq)
	}
	if sv.hydration.diskCacheOnly {
		t.Fatal("expected authoritative server hydrate to clear diskCacheOnly")
	}
	if len(sv.items) != 2 || sv.items[0].ID != "u-fresh" || sv.items[1].ID != "a-fresh" {
		t.Fatalf("expected disk-cached turn to be replaced by fresh server turns, got %+v", sv.items)
	}

	// Once a live event advances lastSeq past 50, stale in-flight hydrates must be rejected again.
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: "s-disk-overwrite",
		TurnID:    "turn-live",
		Seq:       60,
		Status:    "running",
	})
	a.applyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: agentproto.Session{ID: "s-disk-overwrite", ProjectID: "p1", Title: "Disk Only", Status: "idle"},
		LastSeq: 55,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-stale",
			Status: "completed",
			Items:  []agentproto.TurnItem{{ID: "u-stale", Kind: "user", Text: "Stale prompt", Status: "completed"}},
		}},
	}, false, false)
	if sv.lastSeq != 60 || sv.activeTurnID != "turn-live" {
		t.Fatalf("expected stale lower-seq hydrate after live event to be ignored, got lastSeq=%d activeTurn=%q", sv.lastSeq, sv.activeTurnID)
	}
	if len(sv.items) != 2 || sv.items[0].ID != "u-fresh" {
		t.Fatalf("expected stale hydrate not to overwrite items, got %+v", sv.items)
	}
}

func TestClientCachePreservesMetadataAndKnownTurnsActiveOrOverlay(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), clientcache.FileName)
	st, err := clientcache.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	a := newApp()
	a.gw.cache.store = st
	defer a.closeClientCache()

	a.recordLocalAgentIndex(agentproto.IndexSnapshot{
		Revision: 9,
		Projects: []agentproto.Project{{ID: "p1", Name: "Proj", RootPath: "/tmp/p1"}},
		Sessions: []agentproto.Session{{ID: "s-meta", ProjectID: "p1", Title: "Meta", Status: "running", BackgroundTaskCount: 1}},
	})
	a.server.status.InstanceID = "inst-meta"

	sv := a.agent.ensureSessionView("s-meta")
	sv.hydration.hydrated = true
	sv.lastSeq = 77
	sv.turnDiff = "diff --git a/main.go b/main.go\n"
	sv.goal = &agentproto.GoalState{Objective: "Verify full metadata cache", Status: "active"}
	sv.warnings = []string{"Warning A"}
	sv.modelReroute = "claude-opus -> claude-sonnet"
	sv.disclosures.answeredUserInputs = map[string]agentAnsweredUserInput{
		"req-1": {
			TurnID:    "t-settled",
			At:        time.UnixMilli(5000),
			Questions: []agentproto.PendingQuestion{{ID: "q1", Header: "Choice", Question: "Pick one"}},
			Answers:   map[string][]string{"q1": {"yes"}},
		},
	}
	sv.turnStatus["t-settled"] = "completed"
	sv.turnStatus["t-bg"] = "completed"
	sv.items = []*agentRenderItem{
		{
			ID: "a-settled", TurnID: "t-settled", Kind: "assistant", Text: "Done", Status: "completed", Completed: true,
			ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
				translationui.PluginID: {PluginID: translationui.PluginID, Status: "ready", Translated: "完成", UpdatedAtMs: 420},
			},
		},
		{
			ID: "cmd-bg", TurnID: "t-bg", Kind: "command", Command: "tail -f", Status: "running", Background: true, Completed: false,
		},
	}

	// 1. Fingerprints must mark t-bg as inProgress even though turnStatus["t-bg"] == "completed",
	//    and carry OverlayVersion=420 for t-settled.
	fps := buildKnownTurnFingerprints(sv)
	if len(fps) != 2 {
		t.Fatalf("expected 2 fingerprints, got %+v", fps)
	}
	if fps[0].TurnID != "t-settled" || fps[0].Status != "completed" || fps[0].OverlayVersion == nil || *fps[0].OverlayVersion != 420 {
		t.Fatalf("unexpected settled fingerprint: %+v", fps[0])
	}
	if fps[1].TurnID != "t-bg" || fps[1].Status != "inProgress" {
		t.Fatalf("expected turn with active background command to report inProgress, got %+v", fps[1])
	}

	// Once the background command finishes, t-bg reverts to completed.
	sv.items[1].Completed = true
	sv.items[1].Status = "completed"
	fpsDone := buildKnownTurnFingerprints(sv)
	if fpsDone[1].Status != "completed" {
		t.Fatalf("expected finished background command turn to report completed, got %+v", fpsDone[1])
	}

	// 2. Saving to client cache and cold-starting must preserve TurnDiff, Goal, Warnings, ModelReroute, AnsweredInputs.
	a.flushClientCacheSaveSessionOnMain("s-meta")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok, _ := st.LoadSession("s-meta"); ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	a2 := newApp()
	a2.initClientCacheAt(dbPath)
	defer a2.closeClientCache()
	a2.server.status.InstanceID = "inst-meta"
	if !a2.hydrateSessionFromClientCache("s-meta") {
		t.Fatal("expected cold-start hydrateSessionFromClientCache(s-meta) to succeed")
	}
	sv2 := a2.agent.ensureSessionView("s-meta")
	if sv2.turnDiff != sv.turnDiff {
		t.Fatalf("turnDiff = %q, want %q", sv2.turnDiff, sv.turnDiff)
	}
	if !reflect.DeepEqual(sv2.goal, sv.goal) {
		t.Fatalf("goal = %+v, want %+v", sv2.goal, sv.goal)
	}
	if !reflect.DeepEqual(sv2.warnings, sv.warnings) {
		t.Fatalf("warnings = %+v, want %+v", sv2.warnings, sv.warnings)
	}
	if sv2.modelReroute != sv.modelReroute {
		t.Fatalf("modelReroute = %q, want %q", sv2.modelReroute, sv.modelReroute)
	}
	if got := sv2.disclosures.answeredUserInputs["req-1"]; got.TurnID != "t-settled" || len(got.Answers["q1"]) != 1 {
		t.Fatalf("expected AnsweredInputs restored from cache, got %+v", sv2.disclosures.answeredUserInputs)
	}
}
