package wireinspector

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestFormatTokensCompact(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1_000, "1K"},
		{1_500, "1.5K"},
		{48_000, "48K"},
		{196_000, "196K"},
		{999_499, "999K"},
		{999_500, "1M"},
		{999_999, "1M"},
		{100_000_000, "100M"},
		{999_500_000, "1B"},
		{999_999_999, "1B"},
		{1_000_000_000, "1B"},
		{1_500_000_000, "1.5B"},
		{1_000_000, "1M"},
		{1_500_000, "1.5M"},
		{-48_000, "-48K"},
	}
	for _, tc := range cases {
		if got := formatTokensCompact(tc.in); got != tc.want {
			t.Errorf("formatTokensCompact(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatBytesCompact(t *testing.T) {
	cases := []struct {
		in   int
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1_024, "1 KB"},
		{1_536, "1.5 KB"},
		{91_204, "89.1 KB"},
		{1_048_575, "1 MB"},
		{1_048_576, "1 MB"},
		{1_572_864, "1.5 MB"},
		{1_073_741_823, "1 GB"},
		{1_073_741_824, "1 GB"},
	}
	for _, tc := range cases {
		if got := formatBytesCompact(tc.in); got != tc.want {
			t.Errorf("formatBytesCompact(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatUSDPrecision(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "$0.00"},
		{0.0001, "$0.0001"},
		{0.0012, "$0.001"},
		{0.0099, "$0.010"},
		{0.0123, "$0.01"},
		{1.234, "$1.23"},
	}
	for _, tc := range cases {
		if got := formatUSD(tc.in); got != tc.want {
			t.Errorf("formatUSD(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestKindStyleLabelsAndTones(t *testing.T) {
	p := kit.Colors(false)
	cases := []struct {
		kind      string
		wantLabel string
	}{
		{"developer", "DEV"},
		{"rpc", "RPC"},
		{"turn_context", "CTX"},
		{"user", "USER"},
		{"assistant", "ASST"},
		{"reasoning", "THINK"},
		{"tool_call", "TOOL"},
		{"tool_output", "OUT"},
		{"compaction", "CMP"},
		{"message", "MSG"},
		{"some_very_long_kind", "SOME"},
	}
	for _, tc := range cases {
		label, _ := kindStyle(tc.kind, p)
		if label != tc.wantLabel {
			t.Errorf("kindStyle(%q) label = %q, want %q", tc.kind, label, tc.wantLabel)
		}
	}
	if _, tone := kindStyle("compaction", p); tone != p.Danger {
		t.Error("expected compaction to use the Danger tone")
	}
	if _, tone := kindStyle("assistant", p); tone != p.Success {
		t.Error("expected assistant to use the Success tone")
	}
	if _, tone := kindStyle("tool_call", p); tone != p.Warning {
		t.Error("expected tool_call to use the Warning tone")
	}
}

func TestResolveTelemetryDiagnosticsNormalizesModelStats(t *testing.T) {
	base := func(stats []agentproto.CodexWireModelStats) agentproto.CodexWireTraceSnapshot {
		return agentproto.CodexWireTraceSnapshot{ModelStats: stats}
	}

	partial := resolveTelemetryDiagnostics(base([]agentproto.CodexWireModelStats{
		{Model: "priced", InputTokens: 600, CostUSD: 1, CostSource: "priced"},
		{Model: "free", InputTokens: 400},
	}))
	if partial.PricedTokenShare != 0.6 {
		t.Fatalf("partial share = %v, want 0.6", partial.PricedTokenShare)
	}
	if !partial.HasUnpricedModels || partial.AllUnpriced {
		t.Fatalf("partial flags = unpriced:%v all:%v, want true/false", partial.HasUnpricedModels, partial.AllUnpriced)
	}

	allPriced := resolveTelemetryDiagnostics(base([]agentproto.CodexWireModelStats{
		{Model: "a", InputTokens: 600, CostUSD: 1, CostSource: "priced"},
		{Model: "b", InputTokens: 400, CostUSD: 1, CostSource: "priced"},
	}))
	if allPriced.PricedTokenShare != 1 || allPriced.HasUnpricedModels || allPriced.AllUnpriced {
		t.Fatalf("all-priced diagnostics = %+v", allPriced)
	}

	allUnpriced := resolveTelemetryDiagnostics(base([]agentproto.CodexWireModelStats{
		{Model: "a", InputTokens: 600},
		{Model: "b", InputTokens: 400},
	}))
	if !allUnpriced.AllUnpriced || allUnpriced.HasUnpricedModels || allUnpriced.PricedTokenShare != 0 {
		t.Fatalf("all-unpriced diagnostics = %+v", allUnpriced)
	}

	unpricedWithoutTokens := resolveTelemetryDiagnostics(base([]agentproto.CodexWireModelStats{
		{Model: "a", InputTokens: 600, CostUSD: 1, CostSource: "priced"},
		{Model: "b"},
	}))
	if unpricedWithoutTokens.HasUnpricedModels || unpricedWithoutTokens.PricedTokenShare != 1 {
		t.Fatalf("zero-token unpriced model should not flag partial pricing: %+v", unpricedWithoutTokens)
	}

	backendFlag := resolveTelemetryDiagnostics(agentproto.CodexWireTraceSnapshot{
		ModelStats:  []agentproto.CodexWireModelStats{{Model: "a", InputTokens: 100, CostUSD: 1, CostSource: "priced"}},
		Diagnostics: agentproto.CodexWireDiagnostics{PricedTokenShare: 1, HasUnpricedModels: true},
	})
	if backendFlag.HasUnpricedModels {
		t.Fatalf("expected stale backend flag to be cleared: %+v", backendFlag)
	}

	empty := agentproto.CodexWireTraceSnapshot{Diagnostics: agentproto.CodexWireDiagnostics{PricedTokenShare: 0.25}}
	if got := resolveTelemetryDiagnostics(empty); got.PricedTokenShare != 0.25 {
		t.Fatalf("expected no-model snapshot to stay unchanged, got %+v", got)
	}
}

func TestFormatSummaryReport(t *testing.T) {
	snap := agentproto.CodexWireTraceSnapshot{
		ThreadID:        "thread-1",
		RolloutPath:     "/tmp/rollout.jsonl",
		FileSize:        2_048,
		ContextWindow:   200_000,
		CurrentTokens:   100_000,
		CompactionCount: 1,
		TotalTurns:      2,
		TotalEntries:    9,
		TotalCostUSD:    1.5,
		TotalCacheSaved: 0.2,
		ModelStats: []agentproto.CodexWireModelStats{{
			Model: "m1", Calls: 2, InputTokens: 1_000, OutputTokens: 100, CacheHitRate: 0.5, CostUSD: 1.5, CacheSavingsUSD: 0.2, CostSource: "priced",
		}},
		Diagnostics: agentproto.CodexWireDiagnostics{
			PricedTokenShare: 1, AvgCallsPerTurn: 2, ModelSwitchCount: 1, LowCacheTurnCount: 1, EffectiveCostPer1M: 2.5,
		},
		SingleModelEstimates: []agentproto.CodexWireSingleModelEstimate{
			{Model: "m1", EstCostUSD: 1.2, EstCacheSavedUSD: 0.1, CostPer1MTokens: 2, HasDelta: true, DeltaUSD: -0.3, DeltaPct: -20},
		},
		Turns: []agentproto.CodexWireTurnSummary{{
			Index: 1, Model: "m1", Calls: 1, CostUSD: 0.7, InputTokens: 1_000, HasCacheRate: true, CacheHitRate: 0.5,
			PromptPreview: "line1\nline2 | pipe",
		}},
	}
	report := formatSummaryReport(snap, agentproto.EngineCodex)
	for _, want := range []string{
		"# Codex Orchestration & Cost Report",
		"- Thread: `thread-1`",
		"- Rollout: `/tmp/rollout.jsonl` (2 KB)",
		"- Context: 100K / 200K (50.0%), Compactions: 1, Turns: 2, Entries: 9",
		"- Actual Cost: $1.50 (Cache Saved: $0.20)",
		"- Effective mixed-routing cost: $2.50 / 1M tokens",
		"## Single-Model Estimates (Session Models Only)",
		"Single cheaper by $0.30 (20.0%)",
		"| #1 | m1 | 1 | 50% | $0.70 | line1 line2 \\| pipe |",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("summary report missing %q\nreport:\n%s", want, report)
		}
	}
	if antigravity := formatSummaryReport(snap, agentproto.EngineAntigravity); !strings.Contains(antigravity, "Antigravity Orchestration") {
		t.Error("expected antigravity report title")
	}
	if generic := formatSummaryReport(snap, ""); !strings.Contains(generic, "Agent Orchestration") {
		t.Error("expected generic report title")
	}
}

func TestFormatSummaryReportTruncatesPromptByRune(t *testing.T) {
	prompt := strings.Repeat("中", 80)
	snap := agentproto.CodexWireTraceSnapshot{
		ThreadID: "thread-1",
		Turns: []agentproto.CodexWireTurnSummary{{
			Index: 1, Model: "m1", Calls: 1, PromptPreview: prompt,
		}},
	}
	report := formatSummaryReport(snap, agentproto.EngineCodex)
	if !utf8.ValidString(report) {
		t.Fatalf("report is not valid UTF-8:\n%q", report)
	}
	want := strings.Repeat("中", 72) + "…"
	if !strings.Contains(report, want) {
		t.Fatalf("expected %d runes plus ellipsis, got:\n%s", 72, report)
	}
	if strings.Contains(report, strings.Repeat("中", 73)) {
		t.Fatalf("prompt was not truncated at 72 runes:\n%s", report)
	}
}

func TestFormatSummaryReportKeepsCountsWithoutContextWindow(t *testing.T) {
	report := formatSummaryReport(agentproto.CodexWireTraceSnapshot{
		ThreadID:     "thread-1",
		TotalTurns:   2,
		TotalEntries: 9,
	}, agentproto.EngineCodex)
	if !strings.Contains(report, "- Turns: 2, Entries: 9") {
		t.Fatalf("expected turn and entry counts without a context window:\n%s", report)
	}
}

func TestTurnTooltipIncludesPromptAndTurnID(t *testing.T) {
	turn := agentproto.CodexWireTurnSummary{
		StartedAt:     "2026-12-11T10:00:00+08:00",
		EndedAt:       "2026-12-11T10:02:30+08:00",
		Model:         "m1",
		Effort:        "high",
		Calls:         2,
		InputTokens:   1_000,
		CachedTokens:  500,
		OutputTokens:  100,
		TurnID:        "abc",
		PromptPreview: "  hello\nworld  ",
	}
	tip := turnTooltip(locales.In("en"), turn)
	for _, want := range []string{"Duration 2m30s", "m1 · high", "turn abc", "hello\nworld"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tooltip missing %q: %q", want, tip)
		}
	}
	zh := turnTooltip(locales.In("zh-Hans"), turn)
	for _, want := range []string{"耗时 2m30s", "输入 1K · 缓存 500 · 输出 100", "Turn abc"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Chinese tooltip missing %q: %q", want, zh)
		}
	}
}

func TestFormatDurationShort(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, ""},
		{500 * time.Millisecond, "<1s"},
		{59 * time.Second, "59s"},
		{time.Minute + 5*time.Second, "1m05s"},
		{time.Hour + 2*time.Minute, "1h02m"},
	}
	for _, tc := range cases {
		if got := formatDurationShort(tc.in); got != tc.want {
			t.Errorf("formatDurationShort(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBuildTurnSegmentsTotalsFollowPairedSteps(t *testing.T) {
	entries := []agentproto.CodexWireTraceEntry{
		{ID: "r1", Kind: "reasoning", DeltaInputTokens: 100, CostUSD: 0.1},
		{ID: "c1", Kind: "tool_call", CallID: "call-1", DeltaInputTokens: 200, CostUSD: 0.2},
		{ID: "o1", Kind: "tool_output", CallID: "call-1", DeltaInputTokens: 200, CostUSD: 0.2},
	}
	segs := buildTurnSegments("t-1", entries)
	if len(segs) != 1 || !segs[0].isExecRun {
		t.Fatalf("expected one exec group, got %+v", segs)
	}
	if segs[0].deltaSum != 300 {
		t.Errorf("deltaSum = %d, want 300 (one delta per paired step)", segs[0].deltaSum)
	}
	if math.Abs(segs[0].costSum-0.3) > 1e-9 {
		t.Errorf("costSum = %v, want 0.3 (one cost per duplicated annotation)", segs[0].costSum)
	}
	if segs[0].toolCount != 1 || segs[0].thinkCount != 1 {
		t.Errorf("counts = tools:%d thoughts:%d, want 1/1", segs[0].toolCount, segs[0].thinkCount)
	}
}

func TestBuildTurnSegmentsKeepsDistinctCallAndOutputUsage(t *testing.T) {
	entries := []agentproto.CodexWireTraceEntry{
		{ID: "c1", Kind: "tool_call", CallID: "call-1", DeltaInputTokens: 200, CostUSD: 0.2},
		{ID: "o1", Kind: "tool_output", CallID: "call-1", DeltaInputTokens: 50, CostUSD: 0.3},
	}
	segs := buildTurnSegments("t-1", entries)
	if len(segs) != 1 {
		t.Fatalf("expected one exec group, got %+v", segs)
	}
	if segs[0].deltaSum != 250 {
		t.Errorf("deltaSum = %d, want 250 for distinct annotations", segs[0].deltaSum)
	}
	if math.Abs(segs[0].costSum-0.5) > 1e-9 {
		t.Errorf("costSum = %v, want 0.5 for distinct annotations", segs[0].costSum)
	}
}

func TestBuildTurnSegmentsCountsOrphanToolOutput(t *testing.T) {
	entries := []agentproto.CodexWireTraceEntry{
		{ID: "o1", Kind: "tool_output", CallID: "missing-call", DeltaInputTokens: 10},
	}
	segs := buildTurnSegments("t-1", entries)
	if len(segs) != 1 || segs[0].toolCount != 1 {
		t.Fatalf("expected orphan tool output to count as a tool step, got %+v", segs)
	}
}

func TestBuildTurnSegmentsWeightsCacheByInputTokens(t *testing.T) {
	entries := []agentproto.CodexWireTraceEntry{
		{ID: "r1", Kind: "reasoning", InputTokens: 1_000, HasCacheRate: true, CacheHitRate: 0.20},
		{ID: "c1", Kind: "tool_call", CallID: "call-1", InputTokens: 9_000},
		{ID: "o1", Kind: "tool_output", CallID: "call-1", HasCacheRate: true, CacheHitRate: 0.90},
	}
	segs := buildTurnSegments("t-1", entries)
	if len(segs) != 1 || segs[0].cacheWeight != 10_000 {
		t.Fatalf("unexpected cache weight: %+v", segs)
	}
	want := (0.20*1_000 + 0.90*9_000) / 10_000.0
	if got := segs[0].cacheSum / float64(segs[0].cacheWeight); math.Abs(got-want) > 1e-9 {
		t.Errorf("weighted cache rate = %v, want %v", got, want)
	}
}

func TestFetchTraceQueuesWhileLoading(t *testing.T) {
	fh := newFakeHost()
	fh.engines["s1"] = agentproto.EngineCodex
	ctrl := New(fh)
	st := ctrl.EnsureState("s1")
	st.Loading = true

	ctrl.FetchTrace("s1", true)
	if !st.refresh.queued || !st.refresh.force {
		t.Fatalf("expected forced refresh to queue while loading: queued=%v force=%v", st.refresh.queued, st.refresh.force)
	}
	ctrl.FetchTrace("s1", false)
	if !st.refresh.force {
		t.Fatal("expected queued force flag to stay sticky")
	}
	if fh.traceCalls != 0 {
		t.Fatalf("expected no RPC while loading, got %d calls", fh.traceCalls)
	}
}

func TestEvictIdleStateDropsOldestClosedSession(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	for i := 0; i < maxTrackedSessions; i++ {
		st := ctrl.EnsureState(fmt.Sprintf("s%d", i))
		st.lastUsed = time.Now().Add(-time.Duration(maxTrackedSessions-i) * time.Minute)
	}
	fh.openSessions["s1"] = true

	ctrl.EnsureState("new")
	if ctrl.State("s0") != nil {
		t.Fatal("expected the oldest closed session to be evicted")
	}
	if ctrl.State("s1") == nil {
		t.Fatal("expected an open session to survive eviction")
	}
	if len(ctrl.states) != maxTrackedSessions {
		t.Fatalf("state count = %d, want %d", len(ctrl.states), maxTrackedSessions)
	}

	ctrl.EnsureState("new2")
	if ctrl.State("s2") != nil {
		t.Fatal("expected the next oldest closed session to be evicted")
	}
	if ctrl.State("s1") == nil {
		t.Fatal("expected the open session to keep surviving eviction")
	}
}
