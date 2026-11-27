package agentsvc

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/kongdb"
)

func TestTrimHydrateResultForKnownTurns(t *testing.T) {
	mkTurn := func(id, status string, n int) HydrateTurn {
		items := make([]TurnItem, n)
		for i := range items {
			items[i] = TurnItem{ID: id + "-it", Kind: "assistant", Text: "ok"}
		}
		return HydrateTurn{TurnID: id, Status: status, Items: items}
	}

	t.Run("all settled turns match returns empty delta", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "completed", 5),
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t0", Status: "completed", ItemCount: 2},
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "completed", ItemCount: 5},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 2 || len(res.Turns) != 0 || res.PreviousTurnID != "t2" {
			t.Fatalf("unexpected delta result: prefix=%d turns=%d prev=%q", res.IncrementalPrefixTurns, len(res.Turns), res.PreviousTurnID)
		}
	})

	t.Run("new trailing turn returns only delta turn", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "completed", 5),
				mkTurn("t3", "inProgress", 2),
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "completed", ItemCount: 5},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 2 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t3" || res.PreviousTurnID != "t2" {
			t.Fatalf("unexpected delta result: prefix=%d turns=%+v prev=%q", res.IncrementalPrefixTurns, res.Turns, res.PreviousTurnID)
		}
	})

	t.Run("rollback detected falls back to full authoritative turns", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				mkTurn("t1", "completed", 3),
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "completed", ItemCount: 4},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t1" {
			t.Fatalf("expected rollback to fall back to full turns, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("inProgress turn is never skipped even with same item count", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "inProgress", 2),
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "inProgress", ItemCount: 2},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 1 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t2" {
			t.Fatalf("expected inProgress turn to stay in delta, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})
}

func TestMatchPaginatedKnownTurnPrefix(t *testing.T) {
	// newestFirst order: [newest ... oldest]
	mk := func(id string, st protocol.TurnStatus) protocol.Turn {
		return protocol.Turn{ID: id, Status: st}
	}

	// Exact match -> all 2 oldest turns skipped (0 delta items RPCs needed).
	newestFirst := []protocol.Turn{
		mk("t2", protocol.TurnStatusCompleted),
		mk("t1", protocol.TurnStatusCompleted),
	}
	known := []KnownTurnFingerprint{
		{TurnID: "t0", Status: "completed", ItemCount: 2},
		{TurnID: "t1", Status: "completed", ItemCount: 3},
		{TurnID: "t2", Status: "completed", ItemCount: 4},
	}
	if got := matchPaginatedKnownTurnPrefix(newestFirst, known); got != 2 {
		t.Fatalf("exact match: got %d, want 2", got)
	}

	// New running turn t3 -> skip settled prefix t1..t2, load only t3.
	newestWithDelta := []protocol.Turn{
		mk("t3", protocol.TurnStatusInProgress),
		mk("t2", protocol.TurnStatusCompleted),
		mk("t1", protocol.TurnStatusCompleted),
	}
	if got := matchPaginatedKnownTurnPrefix(newestWithDelta, known); got != 2 {
		t.Fatalf("delta match: got %d, want 2", got)
	}

	// Rollback: server only has t1, client still had t1..t2 -> must return 0.
	rolledBack := []protocol.Turn{
		mk("t1", protocol.TurnStatusCompleted),
	}
	if got := matchPaginatedKnownTurnPrefix(rolledBack, known); got != 0 {
		t.Fatalf("rollback must disable prefix skip, got %d", got)
	}
}

func TestSessionDiskHistoryCacheValidatesMtimeAndSize(t *testing.T) {
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := &Service{stateDir: dir, db: db}

	// Antigravity: save populates memory cache + stamp; load hits cache; external
	// disk modification invalidates cache immediately.
	agyDoc := persistedSessionHistory{
		SessionID: "sess-agy-1",
		ThreadID:  "thr-1",
		Turns: []HydrateTurn{
			{TurnID: "t1", Status: "completed", Items: []TurnItem{{ID: "i1", Kind: "assistant", Text: "v1"}}},
		},
	}
	svc.saveLocalHistory(localHistoryNamespaceAntigravity, "sess-agy-1", agyDoc)
	got1 := svc.loadLocalHistory(localHistoryNamespaceAntigravity, "sess-agy-1")
	if len(got1.Turns) != 1 || got1.Turns[0].Items[0].Text != "v1" {
		t.Fatalf("unexpected initial agy load: %+v", got1)
	}
	// Mutating returned clone must not corrupt cached copy.
	got1.Turns[0].Items[0].Text = "mutated-local"
	got2 := svc.loadLocalHistory(localHistoryNamespaceAntigravity, "sess-agy-1")
	if got2.Turns[0].Items[0].Text != "v1" {
		t.Fatalf("cache was mutated through returned copy: %+v", got2)
	}
	// External DB row update with new content + future timestamp invalidates stamp.
	agyDoc.Turns[0].Items[0].Text = "v2-external-update"
	raw, err := json.Marshal(agyDoc)
	if err != nil {
		t.Fatal(err)
	}
	futureMs := time.Now().Add(2 * time.Second).UnixMilli()
	if err := svc.db.PutEngineSessionState("antigravity", validSessionHistoryKey("sess-agy-1"), string(raw), futureMs); err != nil {
		t.Fatal(err)
	}
	got3 := svc.loadLocalHistory(localHistoryNamespaceAntigravity, "sess-agy-1")
	if got3.Turns[0].Items[0].Text != "v2-external-update" {
		t.Fatalf("expected external DB change to invalidate cache, got %q", got3.Turns[0].Items[0].Text)
	}

	// Claude: same stamp validation check.
	clDoc := persistedSessionHistory{
		SessionID: "sess-cl-1",
		ThreadID:  "cl-thr-1",
		Turns: []HydrateTurn{
			{TurnID: "ct1", Status: "completed", Items: []TurnItem{{ID: "ci1", Kind: "assistant", Text: "cl-v1"}}},
		},
	}
	svc.saveLocalHistory(localHistoryNamespaceClaude, "sess-cl-1", clDoc)
	clGot := svc.loadLocalHistory(localHistoryNamespaceClaude, "sess-cl-1")
	if len(clGot.Turns) != 1 || clGot.Turns[0].Items[0].Text != "cl-v1" {
		t.Fatalf("unexpected initial claude load: %+v", clGot)
	}
	clDoc.Turns[0].Items[0].Text = "cl-v2-external"
	clRaw, err := json.Marshal(clDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.db.PutEngineSessionState("claude", validSessionHistoryKey("sess-cl-1"), string(clRaw), futureMs); err != nil {
		t.Fatal(err)
	}
	clGot2 := svc.loadLocalHistory(localHistoryNamespaceClaude, "sess-cl-1")
	if clGot2.Turns[0].Items[0].Text != "cl-v2-external" {
		t.Fatalf("expected external claude DB change to invalidate cache, got %q", clGot2.Turns[0].Items[0].Text)
	}
}

func TestTrimHydrateResultForKnownTurnsActiveAndOverlay(t *testing.T) {
	ov0 := int64(0)
	ov100 := int64(100)

	t.Run("settled turn with active running item is not trimmed", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items:  []TurnItem{{ID: "cmd-bg", Kind: "command", Status: "running"}},
				},
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected turn with running item not trimmed, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("settled turn with active subagent is not trimmed", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items: []TurnItem{{
						ID:        "sub-1",
						Kind:      "subagent",
						Status:    SubagentStatusCompleted,
						Subagents: []SubagentStateMeta{{SubagentID: "c1", Status: SubagentStatusRunning}},
					}},
				},
			},
		}
		known := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected turn with active subagent not trimmed, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("offline overlay update breaks prefix match while matching version trims cleanly", func(t *testing.T) {
		res := HydrateResult{
			Turns: []HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items: []TurnItem{{
						ID:     "a1",
						Kind:   "assistant",
						Status: "completed",
						ExtensionOverlays: map[string]*TurnItemOverlay{
							"translation": {PluginID: "translation", Status: "ready", Translated: "你好", UpdatedAtMs: 100},
						},
					}},
				},
			},
		}
		staleKnown := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, staleKnown)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected stale overlay_version=0 not to trim ready overlay, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}

		freshKnown := []KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov100},
		}
		TrimHydrateResultForKnownTurns(&res, freshKnown)
		if res.IncrementalPrefixTurns != 1 || len(res.Turns) != 0 {
			t.Fatalf("expected matching overlay_version=100 to trim cleanly, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})
}

func TestStoreBumpRuntimeRevisionSnapshot(t *testing.T) {
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := &Store{db: db, now: time.Now}
	proj, _, _, err := st.AddProject("p", dir)
	if err != nil {
		t.Fatal(err)
	}
	_, snap1, err := st.CreateSessionWithOptions(CreateSessionOptions{ProjectID: proj.ID, Title: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	snap2 := st.BumpRuntimeRevisionSnapshot()
	if snap2.Revision != snap1.Revision+1 {
		t.Fatalf("expected BumpRuntimeRevisionSnapshot rev=%d, got %d", snap1.Revision+1, snap2.Revision)
	}
	snap3 := st.Snapshot()
	if snap3.Revision != snap2.Revision {
		t.Fatalf("expected Snapshot rev=%d after bump, got %d", snap2.Revision, snap3.Revision)
	}
}
