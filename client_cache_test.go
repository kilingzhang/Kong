package main

import (
	"path/filepath"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/clientcache"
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
		AgentIndex: agentsvc.IndexSnapshot{
			Revision: 12,
			Projects: []agentsvc.Project{{ID: "p1", Name: "LocalProj", RootPath: "/tmp/p1"}},
			Sessions: []agentsvc.Session{{ID: "s1", ProjectID: "p1", Title: "Cached Local"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex local: %v", err)
	}
	if err := st.SaveNodeIndex(clientcache.CachedNodeIndex{
		NodeID:     "peer-dev",
		InstanceID: "peer-inst-7",
		Revision:   34,
		AgentIndex: agentsvc.IndexSnapshot{
			Revision: 34,
			Projects: []agentsvc.Project{{ID: "p2", Name: "RemoteProj", RootPath: "/tmp/p2"}},
			Sessions: []agentsvc.Session{{ID: "s2", ProjectID: "p2", Title: "Cached Remote"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex peer: %v", err)
	}
	if err := st.SaveSession(clientcache.CachedSessionHydrate{
		SessionID:  "s1",
		ServerID:   localServerID,
		InstanceID: "local-inst-1",
		LastSeq:    88,
		Hydrate: agentsvc.HydrateResult{
			Session: agentsvc.Session{ID: "s1", ProjectID: "p1", Title: "Cached Local", Status: "idle"},
			LastSeq: 88,
			Turns: []agentsvc.HydrateTurn{
				{
					TurnID: "turn-1",
					Status: "completed",
					Items: []agentsvc.TurnItem{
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
					Items: []agentsvc.TurnItem{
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
	serverRes := agentsvc.HydrateResult{
		Turns: []agentsvc.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items:  make([]agentsvc.TurnItem, 5),
			},
			{
				TurnID:         "turn-2",
				Status:         "completed",
				ItemsTruncated: true,
				OmittedItems:   3,
				Items:          make([]agentsvc.TurnItem, 2),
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
		AgentIndex: agentsvc.IndexSnapshot{
			Revision: 5,
			Projects: []agentsvc.Project{{ID: "p1", Name: "Proj", RootPath: "/tmp/p1"}},
			Sessions: []agentsvc.Session{{ID: "s1", ProjectID: "p1", Title: "Cached"}},
		},
	}); err != nil {
		t.Fatalf("SaveNodeIndex: %v", err)
	}
	translating := &agentsvc.TurnItemOverlay{
		PluginID:    translationPluginID,
		Kind:        "assistant_translation",
		Status:      "translating",
		UpdatedAtMs: 100,
	}
	ready := &agentsvc.TurnItemOverlay{
		PluginID:    translationPluginID,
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
		Hydrate: agentsvc.HydrateResult{
			Session: agentsvc.Session{ID: "s1", ProjectID: "p1", Title: "Cached", Status: "idle"},
			LastSeq: 40,
			Turns: []agentsvc.HydrateTurn{
				{
					TurnID: "turn-live",
					Status: "completed",
					Items: []agentsvc.TurnItem{{
						ID:     "a1",
						Kind:   "assistant",
						Text:   "Build succeeded.",
						Status: "completed",
						ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
							translationPluginID: translating,
						},
					}},
				},
				{
					TurnID: "turn-done",
					Status: "completed",
					Items: []agentsvc.TurnItem{{
						ID:     "a2",
						Kind:   "assistant",
						Text:   "Done.",
						Status: "completed",
						ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
							translationPluginID: ready,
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
	if ov := liveItem.ExtensionOverlays[translationPluginID]; ov != nil {
		t.Fatalf("expected transient translating overlay discarded, got %+v", ov)
	}
	if ov := doneItem.ExtensionOverlays[translationPluginID]; ov == nil || ov.Status != "ready" {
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
	a.applyAgentHydrateResultWithOptions(agentsvc.HydrateResult{
		Session: agentsvc.Session{ID: "s1", ProjectID: "p1", Title: "Cached", Status: "idle"},
		Turns:   []agentsvc.HydrateTurn{{TurnID: "turn-live", Status: "completed", Items: []agentsvc.TurnItem{{ID: "a1", Kind: "assistant", Text: "Build succeeded.", Status: "completed"}}}},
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
		Hydrate: agentsvc.HydrateResult{
			Session:      agentsvc.Session{ID: "s-cached-running", ProjectID: "p1", Title: "Mid-Turn Cache", Status: "running"},
			ActiveTurnID: "turn-1",
			LastSeq:      42,
			Turns: []agentsvc.HydrateTurn{{
				TurnID: "turn-1",
				Status: "inProgress",
				Items:  []agentsvc.TurnItem{{ID: "cmd-1", Kind: "command", Status: "running"}},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_ = st.Close()

	a := newApp()
	a.initClientCacheAt(dbPath)
	defer a.closeClientCache()
	a.recordLocalAgentIndex(agentsvc.IndexSnapshot{
		Sessions: []agentsvc.Session{{ID: "s-cached-running", ProjectID: "p1", Title: "Mid-Turn Cache", Status: "idle"}},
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
