package agentsvc

import (
	"kong/internal/agentproto"
	"testing"
)

func TestDiagEventForwardsToSink(t *testing.T) {
	type record struct {
		category string
		event    string
		fields   map[string]any
	}
	var got []record
	svc, err := New(Options{Diag: func(category, event string, fields map[string]any) {
		got = append(got, record{category: category, event: event, fields: fields})
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	svc.diagEvent("agent", "turn.completed", map[string]any{"has_answer": false})
	if len(got) != 1 || got[0].category != "agent" || got[0].event != "turn.completed" {
		t.Fatalf("diag sink did not receive the record: %+v", got)
	}
	if got[0].fields["has_answer"] != false {
		t.Fatalf("diag fields not forwarded: %+v", got[0].fields)
	}
}

func TestDiagTurnItemStatsDetectsMissingAnswer(t *testing.T) {
	items := []agentproto.TurnItem{
		{Kind: "user", Text: "hi"},
		{Kind: "thought", ThoughtSummary: "thinking"},
		{Kind: "command", Command: "ls"},
		{Kind: "assistant", Phase: "commentary", Text: "working"},
	}
	kinds, hasAnswer, answerLen, lastKind := diagTurnItemStats(items)
	if hasAnswer {
		t.Fatal("commentary must not count as a final answer")
	}
	if answerLen != -1 {
		t.Fatalf("answerLen = %d, want -1 when no answer exists", answerLen)
	}
	if kinds["command"] != 1 || kinds["thought"] != 1 || kinds["assistant"] != 1 || kinds["user"] != 1 {
		t.Fatalf("unexpected kind counts: %+v", kinds)
	}
	if lastKind != "assistant" {
		t.Fatalf("lastKind = %q, want assistant", lastKind)
	}

	items = append(items, agentproto.TurnItem{Kind: "assistant", Text: "done"})
	_, hasAnswer, answerLen, lastKind = diagTurnItemStats(items)
	if !hasAnswer || answerLen != len("done") || lastKind != "assistant" {
		t.Fatalf("final answer not detected: has=%v len=%d last=%q", hasAnswer, answerLen, lastKind)
	}
}
