package wireinspector

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestSupportsEngineAndCacheColor(t *testing.T) {
	if !SupportsEngine(agentproto.EngineCodex) {
		t.Fatal("expected Codex to support wire inspector")
	}
	if !SupportsEngine(agentproto.EngineAntigravity) {
		t.Fatal("expected Antigravity to support wire inspector")
	}
	if SupportsEngine(agentproto.EngineClaude) {
		t.Fatal("did not expect Claude to support wire inspector")
	}
	p := kit.Colors(true)
	if CacheColor(0.90, p) != p.Success {
		t.Fatal("expected >=80% cache hit rate to use Success color")
	}
	if CacheColor(0.55, p) != p.Warning {
		t.Fatal("expected 40-79% cache hit rate to use Warning color")
	}
	if CacheColor(0.20, p) != p.Danger {
		t.Fatal("expected <40% cache hit rate to use Danger color")
	}
}

func TestMaybeScheduleRefreshZeroCostWhenClosed(t *testing.T) {
	fh := newFakeHost()
	fh.engines["s1"] = agentproto.EngineCodex
	ctrl := New(fh)

	ctrl.MaybeScheduleRefresh("s1", "item_completed")
	if fh.traceCalls != 0 || ctrl.State("s1") != nil {
		t.Fatalf("expected closed inspector to stay zero-cost, traceCalls=%d state=%v", fh.traceCalls, ctrl.State("s1"))
	}

	fh.openSessions["s1"] = true
	ctrl.MaybeScheduleRefresh("s1", "unrelated_event")
	if fh.traceCalls != 0 {
		t.Fatalf("expected unrelated event to skip refresh, traceCalls=%d", fh.traceCalls)
	}

	ctrl.MaybeScheduleRefresh("s1", "turn_completed")
	if fh.traceCalls != 1 {
		t.Fatalf("expected open inspector refresh call, got %d", fh.traceCalls)
	}
}

func TestFetchTraceIncrementalAndFullReload(t *testing.T) {
	fh := newFakeHost()
	fh.engines["s1"] = agentproto.EngineCodex
	var calls int
	fh.traceFn = func(_ context.Context, _ string, afterOffset int64, _ int) (agentproto.CodexWireTraceSnapshot, error) {
		calls++
		switch calls {
		case 1:
			return agentproto.CodexWireTraceSnapshot{
				SessionID:  "s1",
				FileOffset: 120,
				RPCSeq:     10,
				Turns:      []agentproto.CodexWireTurnSummary{{Index: 1, Model: "gpt-6.2-astra"}},
			}, nil
		case 2:
			// Unchanged payload with new RPCSeq triggers full reload (afterOffset == 0).
			return agentproto.CodexWireTraceSnapshot{
				SessionID: "s1",
				Unchanged: true,
				RPCSeq:    11,
			}, nil
		default:
			if afterOffset != 0 {
				t.Fatalf("expected fallback full reload with afterOffset=0, got %d", afterOffset)
			}
			return agentproto.CodexWireTraceSnapshot{
				SessionID:  "s1",
				FileOffset: 240,
				RPCSeq:     11,
				Turns:      []agentproto.CodexWireTurnSummary{{Index: 1}, {Index: 2}},
			}, nil
		}
	}
	ctrl := New(fh)
	ctrl.FetchTrace("s1", false)
	st := ctrl.EnsureState("s1")
	if !st.LoadedOnce || st.lastOffset != 120 || len(st.Snapshot.Turns) != 1 {
		t.Fatalf("unexpected initial state: %+v", st)
	}

	st.loadedTurns[1] = []agentproto.CodexWireTraceEntry{{ID: "e1"}}
	ctrl.FetchTrace("s1", false)
	if calls != 3 || st.lastOffset != 240 || len(st.Snapshot.Turns) != 2 {
		t.Fatalf("expected RPCSeq bump to trigger full reload, calls=%d offset=%d turns=%d", calls, st.lastOffset, len(st.Snapshot.Turns))
	}
	if len(st.loadedTurns) != 0 {
		t.Fatalf("expected full reload to clear cached per-turn details, got %+v", st.loadedTurns)
	}
}

func TestCloseSessionStopsPendingTimer(t *testing.T) {
	ctrl := New(newFakeHost())
	st := ctrl.EnsureState("s1")
	st.refreshPending = true
	st.refreshTimer = time.AfterFunc(time.Hour, func() {})
	ctrl.CloseSession("s1")
	if st.refreshPending || st.refreshTimer != nil {
		t.Fatalf("expected CloseSession to clear timer and pending flag, pending=%v timer=%v", st.refreshPending, st.refreshTimer)
	}
}

func TestBuildTurnSegmentsAndFilters(t *testing.T) {
	entries := []agentproto.CodexWireTraceEntry{
		{ID: "u1", Kind: "user", Preview: "hi"},
		{ID: "r1", Kind: "reasoning", RawBytes: 100},
		{ID: "c1", Kind: "tool_call", CallID: "call-1", RawBytes: 200, DeltaInputTokens: 500},
		{ID: "o1", Kind: "tool_output", CallID: "call-1", RawBytes: 300, HasCacheRate: true, CacheHitRate: 0.75},
		{ID: "a1", Kind: "assistant", Preview: "done"},
	}
	segs := buildTurnSegments("t-1", entries)
	if len(segs) != 3 {
		t.Fatalf("expected 3 segments (user, exec group, assistant), got %d", len(segs))
	}
	execSeg := segs[1]
	if !execSeg.isExecRun || execSeg.thinkCount != 1 || execSeg.toolCount != 1 || len(execSeg.steps) != 2 {
		t.Fatalf("unexpected exec group pairing: %+v", execSeg)
	}
	if execSeg.steps[1].call == nil || execSeg.steps[1].output == nil {
		t.Fatalf("expected tool_call and tool_output to pair by CallID: %+v", execSeg.steps[1])
	}
	turn := agentproto.CodexWireTurnSummary{
		InputTokens:  20_000,
		HasCacheRate: true,
		CacheHitRate: 0.50,
		Models:       []string{"gpt-6.2-astra", "gpt-6.2-sol"},
	}
	if !turnMatchesFilter(turn, "low_cache") || !turnMatchesFilter(turn, "switched") || !turnMatchesModel(turn, "gpt-6.2-sol") {
		t.Fatal("expected turn filters and model matching to succeed")
	}
}
