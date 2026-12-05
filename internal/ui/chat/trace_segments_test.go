package chat

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	translationui "kong/internal/ui/chat/translation"
)

func agentDisplayTurnSettled(sv *SessionView, turn []AgentTurnSegment) bool {
	return agentDisplayTurnSettledMode(sv, turn, true)
}

func TestAgentDisplayTurnSettledTransientOverlaysAndDetailLoading(t *testing.T) {
	sv := NewAgentSessionView()
	user := &AgentRenderItem{
		ID:        "u1",
		TurnID:    "t1",
		Kind:      "user",
		Completed: true,
		Status:    "completed",
		Text:      "Explain this output",
	}
	trace := &AgentRenderItem{
		ID:        "tr1",
		TurnID:    "t1",
		Kind:      "command",
		Completed: true,
		Status:    "completed",
		Command:   "echo ok",
	}
	answer := &AgentRenderItem{
		ID:        "a1",
		TurnID:    "t1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "Done.",
	}
	turn := []AgentTurnSegment{
		{TurnID: "t1", UserItem: user},
		{TurnID: "t1", TraceItems: []*AgentRenderItem{trace}, AnswerItem: answer},
	}

	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected completed turn with no transient overlays or loading details to be settled")
	}

	answer.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{
		translationui.PluginID: {
			PluginID: translationui.PluginID,
			Kind:     "assistant_translation",
			Status:   "translating",
		},
	}
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with active translating overlay on answer to remain unsettled")
	}
	answer.ExtensionOverlays[translationui.PluginID].Status = "ready"
	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with ready translation overlay to be settled")
	}

	trace.ExtensionOverlays = map[string]*agentproto.TurnItemOverlay{
		translationui.PluginID: {
			PluginID: translationui.PluginID,
			Kind:     "reasoning_translation",
			Status:   "translating",
		},
	}
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with active translating overlay on trace item to remain unsettled")
	}
	trace.ExtensionOverlays = nil

	answer.DetailMeta.DetailLoading = true
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with answer DetailLoading to remain unsettled")
	}
	answer.DetailMeta.DetailLoading = false

	trace.DetailMeta.DetailLoading = true
	if agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn with trace item DetailLoading to remain unsettled")
	}
	trace.DetailMeta.DetailLoading = false
	if !agentDisplayTurnSettled(sv, turn) {
		t.Fatal("expected turn to settle again after DetailLoading clears")
	}
}

func TestAgentDisplayTurnSettledScopesCopyAndTraceGlint(t *testing.T) {
	sv := NewAgentSessionView()
	turn1 := []AgentTurnSegment{
		{
			TurnID:   "t1",
			UserItem: &AgentRenderItem{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "First prompt"},
		},
		{
			TurnID:     "t1",
			TraceItems: []*AgentRenderItem{{ID: "tr1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "pwd"}},
			AnswerItem: &AgentRenderItem{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "First answer"},
		},
	}
	turn2 := []AgentTurnSegment{
		{
			TurnID:   "t2",
			UserItem: &AgentRenderItem{ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed", Text: "Second prompt"},
		},
		{
			TurnID:     "t2",
			TraceItems: []*AgentRenderItem{{ID: "tr2", TurnID: "t2", Kind: "command", Completed: true, Status: "completed", Command: "ls"}},
			AnswerItem: &AgentRenderItem{ID: "a2", TurnID: "t2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Second answer"},
		},
	}

	if !agentDisplayTurnSettled(sv, turn1) || !agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("expected both turns initially settled")
	}

	sv.Disclosures.CopiedItemID = "a2"
	if !agentDisplayTurnSettled(sv, turn1) {
		t.Fatal("copy feedback on turn2 must not un-settle turn1")
	}
	if agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("copy feedback on a2 must keep turn2 unsettled")
	}

	sv.Disclosures.CopiedItemID = ""
	sv.Disclosures.TraceCompletedAt = map[string]time.Time{"t2-1": time.Now()}
	if !agentDisplayTurnSettled(sv, turn1) {
		t.Fatal("trace completion glint on turn2 must not un-settle turn1")
	}
	if agentDisplayTurnSettled(sv, turn2) {
		t.Fatal("trace completion glint on turn2 must keep turn2 unsettled")
	}

	// Long unmeasured user prompt settles when requireUserMsgMeasured=false (off-screen collapse pass).
	turn1[0].UserItem.Text = "A long unmeasured user prompt " + "more words to trigger measurement candidate check in trace segments"
	if !agentDisplayTurnSettledMode(sv, turn1, false) {
		t.Fatal("expected unmeasured turn to settle when requireUserMsgMeasured is false")
	}
}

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
