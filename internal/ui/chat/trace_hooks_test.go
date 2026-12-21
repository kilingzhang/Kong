package chat

import "testing"

func TestHooksStayOutOfSightUnlessTheyFail(t *testing.T) {
	user := &AgentRenderItem{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Fix it"}
	start := &AgentRenderItem{ID: "h1", TurnID: "t1", Kind: "hook", ToolName: "sessionStart", Completed: true, Status: "completed"}
	cmd := &AgentRenderItem{ID: "c1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./..."}
	answer := &AgentRenderItem{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Fixed."}
	stop := &AgentRenderItem{ID: "h2", TurnID: "t1", Kind: "hook", ToolName: "stop", Completed: true, Status: "failed", Output: "timed out"}

	segs := GroupAgentTurnSegments([]*AgentRenderItem{user, start, cmd, answer, stop}, "")
	var work *AgentTurnSegment
	for i := range segs {
		if segs[i].IsPostAnswerTail {
			t.Fatalf("a failed Stop hook stands under the answer: %+v", segs[i].TraceItems)
		}
		if segs[i].AnswerItem == answer {
			work = &segs[i]
		}
	}
	if work == nil {
		t.Fatalf("no segment holds the answer: %+v", segs)
	}
	var ids []string
	for _, it := range work.TraceItems {
		ids = append(ids, it.ID)
	}
	if len(ids) != 2 || ids[0] != "c1" || ids[1] != "h2" {
		t.Fatalf("the answer's work is %v, want the command and the failed hook only", ids)
	}
	sum := AnalyzeAgentTurnTrace(NewAgentSessionView(), *work)
	if sum.FailedHookCount != 1 {
		t.Fatalf("summary counts %d failed hooks", sum.FailedHookCount)
	}
}
