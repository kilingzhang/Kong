package main

import (
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func TestSessionDiskCacheRoundTripAndEpochHandling(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	remoteSID := qualifyServerEntityID("host-alpha", "sess-1")
	a := newApp()
	a.persistSettings = true
	a.hub.conns["host-alpha"] = &serverConnState{
		record:    kongd.HostRecord{ID: "host-alpha"},
		connected: true,
		status:    kongd.ServerStatus{InstanceID: "inst-epoch-1"},
	}

	hasEarlier := true
	hyd := agentsvc.HydrateResult{
		Session: agentsvc.Session{
			ID:        remoteSID,
			Status:    "idle",
			UpdatedAt: 1700000100,
		},
		Truncated:       true,
		HasEarlierTurns: &hasEarlier,
		LastSeq:         42,
		Turns: []agentsvc.HydrateTurn{
			{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentsvc.TurnItem{
					{ID: "u1", Kind: "user", Text: "hello", Status: "completed"},
					{ID: "a1", Kind: "assistant", Text: "world", Status: "completed"},
				},
			},
			{
				TurnID: "turn-2",
				Status: "completed",
				Items: []agentsvc.TurnItem{
					{ID: "u2", Kind: "user", Text: "next", Status: "completed"},
					{ID: "a2", Kind: "assistant", Text: "answer", Status: "completed"},
				},
			},
		},
	}
	a.applyAgentHydrateResult(hyd)

	// 1. Fresh app with SAME server instance ID restores immediately and preserves lastSeq for ring replay.
	b := newApp()
	b.persistSettings = true
	b.hub.conns["host-alpha"] = &serverConnState{
		record:    kongd.HostRecord{ID: "host-alpha"},
		connected: true,
		status:    kongd.ServerStatus{InstanceID: "inst-epoch-1"},
	}
	if !b.hydrateSessionFromDiskCache(remoteSID) {
		t.Fatal("expected disk cache restore to succeed on same epoch")
	}
	svB := b.agent.ensureSessionView(remoteSID)
	if !svB.hydrated || len(svB.items) != 4 || svB.lastSeq != 42 || svB.needsHydrate || !svB.truncated {
		t.Fatalf("same-epoch restore mismatch: hydrated=%v items=%d lastSeq=%d needsHydrate=%v truncated=%v",
			svB.hydrated, len(svB.items), svB.lastSeq, svB.needsHydrate, svB.truncated)
	}

	// 2. Fresh app with DIFFERENT server instance ID STILL renders cached items immediately,
	// resets lastSeq to 0, and sets needsHydrate=true so known_turns incremental sync runs.
	c := newApp()
	c.persistSettings = true
	c.hub.conns["host-alpha"] = &serverConnState{
		record:    kongd.HostRecord{ID: "host-alpha"},
		connected: true,
		status:    kongd.ServerStatus{InstanceID: "inst-epoch-2"},
	}
	if !c.hydrateSessionFromDiskCache(remoteSID) {
		t.Fatal("expected disk cache restore to succeed on new epoch")
	}
	svC := c.agent.ensureSessionView(remoteSID)
	if !svC.hydrated || len(svC.items) != 4 || svC.lastSeq != 0 || !svC.needsHydrate {
		t.Fatalf("new-epoch restore mismatch: hydrated=%v items=%d lastSeq=%d needsHydrate=%v",
			svC.hydrated, len(svC.items), svC.lastSeq, svC.needsHydrate)
	}
}

func TestSessionIncrementalKnownTurnsMerge(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	sid := "sess-inc"
	hasEarlier := true
	initial := agentsvc.HydrateResult{
		Session:         agentsvc.Session{ID: sid, Status: "idle"},
		Truncated:       true,
		HasEarlierTurns: &hasEarlier,
		LastSeq:         10,
		Turns: []agentsvc.HydrateTurn{
			{
				TurnID: "t1",
				Status: "completed",
				Items: []agentsvc.TurnItem{
					{ID: "u1", Kind: "user", Text: "q1", Status: "completed"},
					{ID: "a1", Kind: "assistant", Text: "r1", Status: "completed"},
				},
			},
			{
				TurnID: "t2",
				Status: "completed",
				Items: []agentsvc.TurnItem{
					{ID: "u2", Kind: "user", Text: "q2", Status: "completed"},
					{ID: "a2", Kind: "assistant", Text: "r2", Status: "completed"},
				},
			},
		},
	}
	a.applyAgentHydrateResult(initial)
	sv := a.agent.ensureSessionView(sid)

	known := buildKnownTurnFingerprints(sv)
	if len(known) != 2 || known[0].TurnID != "t1" || known[0].ItemCount != 2 || known[1].TurnID != "t2" || known[1].ItemCount != 2 {
		t.Fatalf("unexpected known fingerprints: %+v", known)
	}

	// Case A: server has identical turns -> 0 turns sent, client preserves items and truncated flag.
	unchanged := initial
	unchanged.LastSeq = 12
	agentsvc.TrimHydrateResultForKnownTurns(&unchanged, known)
	if unchanged.IncrementalPrefixTurns != 2 || len(unchanged.Turns) != 0 {
		t.Fatalf("expected 0-turn delta, got prefix=%d turns=%d", unchanged.IncrementalPrefixTurns, len(unchanged.Turns))
	}
	a.applyAgentHydrateResult(unchanged)
	if len(sv.items) != 4 || !sv.truncated || sv.oldestLoadedTurnID != "t1" || sv.lastSeq != 12 {
		t.Fatalf("after unchanged delta: items=%d truncated=%v oldest=%q lastSeq=%d",
			len(sv.items), sv.truncated, sv.oldestLoadedTurnID, sv.lastSeq)
	}

	// Case B: server has 1 new trailing turn -> only t3 sent, client merges [t1, t2, t3].
	withT3 := initial
	withT3.LastSeq = 20
	withT3.Turns = append(append([]agentsvc.HydrateTurn(nil), initial.Turns...), agentsvc.HydrateTurn{
		TurnID: "t3",
		Status: "completed",
		Items: []agentsvc.TurnItem{
			{ID: "u3", Kind: "user", Text: "q3", Status: "completed"},
			{ID: "a3", Kind: "assistant", Text: "r3", Status: "completed"},
		},
	})
	agentsvc.TrimHydrateResultForKnownTurns(&withT3, buildKnownTurnFingerprints(sv))
	if withT3.IncrementalPrefixTurns != 2 || len(withT3.Turns) != 1 || withT3.Turns[0].TurnID != "t3" {
		t.Fatalf("expected 1-turn delta for t3, got prefix=%d turns=%+v", withT3.IncrementalPrefixTurns, withT3.Turns)
	}
	a.applyAgentHydrateResult(withT3)
	if len(sv.items) != 6 || sv.items[0].ID != "u1" || sv.items[5].ID != "a3" || !sv.truncated || sv.oldestLoadedTurnID != "t1" {
		t.Fatalf("after incremental merge: items=%d truncated=%v oldest=%q", len(sv.items), sv.truncated, sv.oldestLoadedTurnID)
	}

	// Case C: rollback on server (only t1 remains) -> full turns sent, client drops t2 & t3.
	rolledBack := initial
	rolledBack.Turns = initial.Turns[:1]
	agentsvc.TrimHydrateResultForKnownTurns(&rolledBack, buildKnownTurnFingerprints(sv))
	if rolledBack.IncrementalPrefixTurns != 0 || len(rolledBack.Turns) != 1 {
		t.Fatalf("expected rollback to send full turns, got prefix=%d turns=%d", rolledBack.IncrementalPrefixTurns, len(rolledBack.Turns))
	}
	a.applyAgentHydrateResult(rolledBack)
	if len(sv.items) != 2 || sv.items[1].ID != "a1" {
		t.Fatalf("after rollback: expected 2 items ending at a1, got %d", len(sv.items))
	}
}

func TestHotSessionPoolSelectionAndBackgroundRedrawSuppression(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	wl := a.ensureLayout()
	visibleID := "@host-1/sess-visible"
	for _, blk := range wl.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat {
			blk.SessionID = visibleID
			break
		}
	}

	now := time.Now()
	// 1 visible + 1 running + 8 idle background sessions attached on host-1.
	a.agent.attached[visibleID] = true
	runID := "@host-1/sess-running"
	a.agent.attached[runID] = true
	a.agent.ensureSessionView(runID).status = "running"

	for i := 0; i < hotSessionAttachLimit+2; i++ {
		id := qualifyServerEntityID("host-1", "sess-idle-"+string(rune('a'+i)))
		a.agent.attached[id] = true
		sv := a.agent.ensureSessionView(id)
		sv.status = "idle"
		sv.lastViewedAt = now.Add(time.Duration(i) * time.Second)
	}

	desired := map[string]struct{}{visibleID: {}}
	evict := a.selectHotSessionsToDetach(desired)
	if len(evict) != 2 {
		t.Fatalf("expected 2 oldest idle sessions evicted beyond hot limit %d, got %v", hotSessionAttachLimit, evict)
	}
	for _, id := range evict {
		if id == visibleID || id == runID {
			t.Fatalf("must not evict visible or running session, got %q", id)
		}
	}

	// Background streaming delta must not trigger UI redraw; visible delta or turn_completed must.
	if a.agentSessionEventRequiresRedraw(agentsvc.SessionEvent{SessionID: runID, Type: "agent_delta"}) {
		t.Fatal("expected background agent_delta not to require UI redraw")
	}
	if !a.agentSessionEventRequiresRedraw(agentsvc.SessionEvent{SessionID: runID, Type: "turn_completed"}) {
		t.Fatal("expected background turn_completed to require UI redraw for sidebar status")
	}
	if !a.agentSessionEventRequiresRedraw(agentsvc.SessionEvent{SessionID: visibleID, Type: "agent_delta"}) {
		t.Fatal("expected visible session agent_delta to require UI redraw")
	}
}

func TestSessionDiskCacheDetectsStaleMetadataOnSameEpoch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	sessID := qualifyServerEntityID("host-stale", "sess-stale-meta")
	a := newApp()
	a.persistSettings = true
	a.hub.conns["host-stale"] = &serverConnState{
		record:    kongd.HostRecord{ID: "host-stale"},
		connected: true,
		status:    kongd.ServerStatus{InstanceID: "inst-same"},
	}

	oldSess := agentsvc.Session{
		ID:           sessID,
		ProjectID:    qualifyServerEntityID("host-stale", "proj-1"),
		Status:       "idle",
		MessageCount: 2,
		UpdatedAt:    1700000000,
	}
	sv := a.agent.ensureSessionView(sessID)
	sv.hydrated = true
	sv.lastSeq = 0 // idle session with no stream events yet
	sv.status = "idle"
	sv.latestTurnID = "turn-1"
	sv.promptSuggestion = &agentsvc.PromptSuggestion{TurnID: "turn-1", Text: "Run focused tests"}
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Text: "hi", Completed: true, Status: "completed"},
		{ID: "a1", TurnID: "turn-1", Kind: "assistant", Text: "hello", Completed: true, Status: "completed"},
	}
	a.saveSessionDiskCacheAsync(sessID, sv, oldSess)

	// Re-open with same server epoch, but sidebar index reports newer UpdatedAt / MessageCount.
	a2 := newApp()
	a2.persistSettings = true
	a2.prefs.Developer.PromptSuggestions = true
	a2.hub.conns["host-stale"] = &serverConnState{
		record:    kongd.HostRecord{ID: "host-stale"},
		connected: true,
		status:    kongd.ServerStatus{InstanceID: "inst-same"},
	}
	a2.agent.index = agentsvc.IndexSnapshot{
		Sessions: []agentsvc.Session{{
			ID:           sessID,
			ProjectID:    qualifyServerEntityID("host-stale", "proj-1"),
			Status:       "idle",
			MessageCount: 4,
			UpdatedAt:    1700000500,
		}},
	}
	if !a2.hydrateSessionFromDiskCache(sessID) {
		t.Fatal("expected instant disk cache restore")
	}
	sv2 := a2.agent.ensureSessionView(sessID)
	if !sv2.hydrated || len(sv2.items) != 2 {
		t.Fatalf("expected cached items rendered immediately, got hydrated=%v len=%d", sv2.hydrated, len(sv2.items))
	}
	if !sv2.needsHydrate {
		t.Fatal("expected needsHydrate=true when sidebar metadata advanced on same epoch")
	}
	if sv2.promptSuggestion == nil || sv2.promptSuggestion.TurnID != "turn-1" || sv2.promptSuggestion.Text != "Run focused tests" {
		t.Fatalf("expected promptSuggestion restored from disk cache, got %+v", sv2.promptSuggestion)
	}
}

func TestAutoItemPullsSkippedOnDiskCacheAndHiddenPrefetch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	sessID := "sess-trunc"
	hyd := agentsvc.HydrateResult{
		Session: agentsvc.Session{ID: sessID, ProjectID: "proj-1", Status: "idle"},
		Turns: []agentsvc.HydrateTurn{{
			TurnID: "turn-1",
			Status: "completed",
			Items: []agentsvc.TurnItem{{
				ID:              "a1",
				Kind:            "assistant",
				Text:            "truncated prose...",
				Status:          "completed",
				DetailTruncated: true,
			}},
		}},
	}

	// Disk-cache restore must not kick off item_detail pulls immediately.
	a.applyAgentHydrateResultWithOptions(hyd, false, true)
	sv := a.agent.ensureSessionView(sessID)
	if sv.activeItemPulls != 0 {
		t.Fatalf("disk cache restore must not start item pulls, got %d", sv.activeItemPulls)
	}

	// Non-visible background hydrate must not kick off item_detail pulls either.
	a.applyAgentHydrateResultWithOptions(hyd, false, false)
	if sv.activeItemPulls != 0 {
		t.Fatalf("hidden background hydrate must not start item pulls, got %d", sv.activeItemPulls)
	}
}
