package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongdb"
)

func TestTrimHydrateResultForKnownTurns(t *testing.T) {
	mkTurn := func(id, status string, n int) agentproto.HydrateTurn {
		items := make([]agentproto.TurnItem, n)
		for i := range items {
			items[i] = agentproto.TurnItem{ID: id + "-it", Kind: "assistant", Text: "ok"}
		}
		return agentproto.HydrateTurn{TurnID: id, Status: status, Items: items}
	}

	t.Run("all settled turns match returns empty delta", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "completed", 5),
			},
		}
		known := []agentproto.KnownTurnFingerprint{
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
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "completed", 5),
				mkTurn("t3", "inProgress", 2),
			},
		}
		known := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "completed", ItemCount: 5},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 2 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t3" || res.PreviousTurnID != "t2" {
			t.Fatalf("unexpected delta result: prefix=%d turns=%+v prev=%q", res.IncrementalPrefixTurns, res.Turns, res.PreviousTurnID)
		}
	})

	t.Run("rollback detected falls back to full authoritative turns", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				mkTurn("t1", "completed", 3),
			},
		}
		known := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "completed", ItemCount: 4},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t1" {
			t.Fatalf("expected rollback to fall back to full turns, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("inProgress turn is never skipped even with same item count", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				mkTurn("t1", "completed", 3),
				mkTurn("t2", "inProgress", 2),
			},
		}
		known := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 3},
			{TurnID: "t2", Status: "inProgress", ItemCount: 2},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 1 || len(res.Turns) != 1 || res.Turns[0].TurnID != "t2" {
			t.Fatalf("expected inProgress turn to stay in delta, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})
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
	agyDoc := PersistedSessionHistory{
		SessionID: "sess-agy-1",
		ThreadID:  "thr-1",
		Turns: []agentproto.HydrateTurn{
			{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{{ID: "i1", Kind: "assistant", Text: "v1"}}},
		},
	}
	svc.saveLocalHistory(LocalHistoryNamespaceAntigravity, "sess-agy-1", agyDoc)
	got1 := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, "sess-agy-1")
	if len(got1.Turns) != 1 || got1.Turns[0].Items[0].Text != "v1" {
		t.Fatalf("unexpected initial agy load: %+v", got1)
	}
	// Mutating returned clone must not corrupt cached copy.
	got1.Turns[0].Items[0].Text = "mutated-local"
	got2 := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, "sess-agy-1")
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
	got3 := svc.loadLocalHistory(LocalHistoryNamespaceAntigravity, "sess-agy-1")
	if got3.Turns[0].Items[0].Text != "v2-external-update" {
		t.Fatalf("expected external DB change to invalidate cache, got %q", got3.Turns[0].Items[0].Text)
	}

	// Claude: same stamp validation check.
	clDoc := PersistedSessionHistory{
		SessionID: "sess-cl-1",
		ThreadID:  "cl-thr-1",
		Turns: []agentproto.HydrateTurn{
			{TurnID: "ct1", Status: "completed", Items: []agentproto.TurnItem{{ID: "ci1", Kind: "assistant", Text: "cl-v1"}}},
		},
	}
	svc.saveLocalHistory(LocalHistoryNamespaceClaude, "sess-cl-1", clDoc)
	clGot := svc.loadLocalHistory(LocalHistoryNamespaceClaude, "sess-cl-1")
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
	clGot2 := svc.loadLocalHistory(LocalHistoryNamespaceClaude, "sess-cl-1")
	if clGot2.Turns[0].Items[0].Text != "cl-v2-external" {
		t.Fatalf("expected external claude DB change to invalidate cache, got %q", clGot2.Turns[0].Items[0].Text)
	}
}

func TestTrimHydrateResultForKnownTurnsActiveAndOverlay(t *testing.T) {
	ov0 := int64(0)
	ov100 := int64(100)

	t.Run("settled turn with active running item is not trimmed", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items:  []agentproto.TurnItem{{ID: "cmd-bg", Kind: "command", Status: "running"}},
				},
			},
		}
		known := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected turn with running item not trimmed, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("settled turn with active subagent is not trimmed", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items: []agentproto.TurnItem{{
						ID:        "sub-1",
						Kind:      "subagent",
						Status:    agentproto.SubagentStatusCompleted,
						Subagents: []agentproto.SubagentStateMeta{{SubagentID: "c1", Status: agentproto.SubagentStatusRunning}},
					}},
				},
			},
		}
		known := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, known)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected turn with active subagent not trimmed, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}
	})

	t.Run("offline overlay update breaks prefix match while matching version trims cleanly", func(t *testing.T) {
		res := agentproto.HydrateResult{
			Turns: []agentproto.HydrateTurn{
				{
					TurnID: "t1",
					Status: "completed",
					Items: []agentproto.TurnItem{{
						ID:     "a1",
						Kind:   "assistant",
						Status: "completed",
						ExtensionOverlays: map[string]*agentproto.TurnItemOverlay{
							"translation": {PluginID: "translation", Status: "ready", Translated: "你好", UpdatedAtMs: 100},
						},
					}},
				},
			},
		}
		staleKnown := []agentproto.KnownTurnFingerprint{
			{TurnID: "t1", Status: "completed", ItemCount: 1, OverlayVersion: &ov0},
		}
		TrimHydrateResultForKnownTurns(&res, staleKnown)
		if res.IncrementalPrefixTurns != 0 || len(res.Turns) != 1 {
			t.Fatalf("expected stale overlay_version=0 not to trim ready overlay, got prefix=%d turns=%+v", res.IncrementalPrefixTurns, res.Turns)
		}

		freshKnown := []agentproto.KnownTurnFingerprint{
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
	_, snap1, err := st.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Title: "s1"})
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

type singleflightMockCodexDriver struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (d *singleflightMockCodexDriver) Name() string { return agentproto.DriverCodex }
func (d *singleflightMockCodexDriver) OpenSession(context.Context, ProviderSessionConfig) (ProviderSession, error) {
	return nil, ErrUnsupportedCapability
}
func (d *singleflightMockCodexDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *singleflightMockCodexDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *singleflightMockCodexDriver) Close() error { return nil }
func (d *singleflightMockCodexDriver) LoadPersistedTurns(context.Context, agentproto.Session, agentproto.Project, HistoryLoadOptions) (HistorySnapshot, error) {
	return HistorySnapshot{}, nil
}
func (d *singleflightMockCodexDriver) HydrateSession(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d.calls.Add(1) == 1 {
		close(d.entered)
	}
	<-d.release
	return agentproto.HydrateResult{
		Session: sess,
		Turns: []agentproto.HydrateTurn{{
			TurnID: "t-sf-1",
			Status: "completed",
			Items:  []agentproto.TurnItem{{ID: "a-sf-1", Kind: "assistant", Status: "completed", Text: "singleflight ok"}},
		}},
	}, nil
}

func TestHydrateSessionWithKnownTurnsSingleflight(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	drv := &singleflightMockCodexDriver{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("sf-proj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineCodex,
		Model:     "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "codex-thr-sf", 1000)
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	ov := int64(0)
	known := []agentproto.KnownTurnFingerprint{
		{TurnID: "t-old", Status: "completed", ItemCount: 2, OverlayVersion: &ov},
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	results := make([]agentproto.HydrateResult, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.HydrateSessionWithKnownTurns(context.Background(), sess.ID, known)
		}(i)
		if i == 0 {
			<-drv.entered
		}
	}
	time.Sleep(30 * time.Millisecond)
	close(drv.release)
	wg.Wait()

	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error: %v", i, errs[i])
		}
		if len(results[i].Turns) != 1 || results[i].Turns[0].TurnID != "t-sf-1" {
			t.Fatalf("caller %d turns = %+v, want [t-sf-1]", i, results[i].Turns)
		}
	}
	if got := drv.calls.Load(); got != 1 {
		t.Fatalf("driver HydrateSession calls = %d, want 1 via singleflight", got)
	}
}
