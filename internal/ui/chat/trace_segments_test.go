package chat

import (
	"testing"
)

func TestGroupAgentTurnSegmentsMidTurnVsStandaloneCompaction(t *testing.T) {
	// Mid-turn compactions (including an omitted-prefix compaction before later work,
	// duplicate completed records, and an active running compaction) stay folded inside
	// the turn's work trace without inflating ToolCount.
	u1 := &AgentRenderItem{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run long audit"}
	cmp0 := &AgentRenderItem{
		ID: "cmp0", TurnID: "t1", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 12_000,
		DetailMeta: AgentRenderDetailMeta{CompactedFromTokens: 239_000, CompactedToTokens: 30_000},
	}
	cmd1 := &AgentRenderItem{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", DurationMs: 14_000, Command: "go test ."}
	cmp1a := &AgentRenderItem{ID: "cmp1", TurnID: "t1", Kind: "compaction", Completed: true, Status: "completed"}
	cmp1b := &AgentRenderItem{
		ID: "cmp1", TurnID: "t1", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 14_000,
		DetailMeta: AgentRenderDetailMeta{CompactedFromTokens: 240_000, CompactedToTokens: 30_100},
	}
	sub1 := &AgentRenderItem{ID: "sub1", TurnID: "t1", Kind: "subagent", Completed: true, Status: "completed", DurationMs: 5_000}
	cmp2 := &AgentRenderItem{
		ID: "cmp2", TurnID: "t1", Kind: "compaction", Completed: false, Status: "running",
		DetailMeta: AgentRenderDetailMeta{CompactedFromTokens: 240_000},
	}

	segs := GroupAgentTurnSegments([]*AgentRenderItem{u1, cmp0, cmd1, cmp1a, cmp1b, sub1, cmp2}, "t1")
	if len(segs) != 2 {
		t.Fatalf("len(segs) = %d, want 2 (user + unified trace)", len(segs))
	}
	if segs[1].CompactionItem != nil || !segs[1].IsActive || len(segs[1].TraceItems) != 5 {
		t.Fatalf("expected 5 folded trace items (deduped cmp1) in active seg, got seg=%+v", segs[1])
	}
	if segs[1].TraceItems[2] != cmp1b {
		t.Fatalf("expected duplicate completed compaction to merge richer token/duration record, got %+v", segs[1].TraceItems[2])
	}
	sum := AnalyzeAgentTurnTrace(nil, segs[1])
	if sum.CompactionCount != 3 || sum.ToolCount != 2 || !sum.AnyTraceRunning {
		t.Fatalf("unexpected trace summary: CompactionCount=%d ToolCount=%d Running=%v", sum.CompactionCount, sum.ToolCount, sum.AnyTraceRunning)
	}
	groups := BuildAgentTimelineGroups(segs[1].TraceItems)
	if len(groups) != 3 || groups[0].Kind != AgentTimelineTools || groups[1].Kind != agentTimelineSubagents || groups[2].Kind != AgentTimelineTools || !groups[2].Running {
		t.Fatalf("unexpected timeline groups for mid-turn compactions: %+v", groups)
	}

	// Post-answer compaction and manual /compact remain standalone boundary segments.
	a1 := &AgentRenderItem{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."}
	cmpAfter := &AgentRenderItem{ID: "cmp-after", TurnID: "t1", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 20_000}
	uCompact := &AgentRenderItem{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "/compact"}
	cmpManual := &AgentRenderItem{ID: "cmp-man", TurnID: "t2", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 18_000}

	standaloneSegs := GroupAgentTurnSegments([]*AgentRenderItem{u1, cmd1, a1, cmpAfter, uCompact, cmpManual}, "")
	if len(standaloneSegs) != 5 || standaloneSegs[2].CompactionItem != cmpAfter || standaloneSegs[4].CompactionItem != cmpManual {
		t.Fatalf("expected post-answer and manual /compact compactions to stay standalone, got %+v", standaloneSegs)
	}
}
