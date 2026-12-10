package chat

import (
	"testing"

	"kong/internal/agentproto"
)

const restrictedSessionID = "sess-restricted-answer"

// restrictedAnswerWireItem is what a server that does not strip the raw answer still
// sends for an answer that provider safety moderation restricted.
func restrictedAnswerWireItem() agentproto.TurnItem {
	return agentproto.TurnItem{
		ID:            "ans-1",
		Kind:          agentproto.TurnItemKindNotification,
		Source:        agentproto.TurnItemSourceAnswerBlocked,
		Phase:         "final_answer",
		Text:          "raw answer the provider restricted",
		Citations:     &agentproto.MemoryCitationMeta{Entries: []agentproto.MemoryCitationEntryMeta{{Path: "secret.txt", LineStart: 3}}},
		Status:        "completed",
		StartedAtMs:   1000,
		CompletedAtMs: 2500,
		DurationMs:    1500,
	}
}

func assertRestrictedAnswerTextless(t *testing.T, sv *SessionView, wantSource string) {
	t.Helper()
	ri := sv.LookupRenderItem("t1", "ans-1")
	if ri == nil {
		t.Fatal("restricted answer item missing")
	}
	if ri.Kind != agentproto.TurnItemKindNotification || ri.Source != wantSource {
		t.Fatalf("kind/source = %q/%q, want notification/%s", ri.Kind, ri.Source, wantSource)
	}
	if ri.Text != "" || ri.Phase != "" || ri.ThoughtSummary != "" || ri.ThoughtText != "" || ri.Citations != nil {
		t.Fatalf("restricted answer still carries content: %+v", ri)
	}
	if !ri.Completed || ri.Status != "completed" {
		t.Fatalf("restricted answer not settled: completed=%v status=%q", ri.Completed, ri.Status)
	}
	if ri.StartedAtMs != 1000 || ri.CompletedAtMs != 2500 || ri.DurationMs != 1500 {
		t.Fatalf("timing not kept: %+v", ri)
	}
}

func restrictedAnswerHydrateResult(status string, items []agentproto.TurnItem) agentproto.HydrateResult {
	return agentproto.HydrateResult{
		Session: agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: status},
		Turns:   []agentproto.HydrateTurn{{TurnID: "t1", Status: status, Items: items}},
	}
}

// The provider keeps the raw answer on the wire, so every way an item can reach the view
// must leave a restricted answer as a text-less notification.
func TestRestrictedAnswerStaysTextlessAcrossHydrate(t *testing.T) {
	t.Run("cold hydrate", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("completed", []agentproto.TurnItem{restrictedAnswerWireItem()}))
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], agentproto.TurnItemSourceAnswerBlocked)
	})

	t.Run("warm hydrate over a streamed answer", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("running", []agentproto.TurnItem{
			{ID: "ans-1", Kind: "assistant", Phase: "final_answer", Text: "streamed answer before moderation", Status: "running", StartedAtMs: 1000},
		}))
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("completed", []agentproto.TurnItem{restrictedAnswerWireItem()}))
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], agentproto.TurnItemSourceAnswerBlocked)
	})

	t.Run("older history pull", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "idle"})
		a.ApplyAgentOlderTurns(restrictedSessionID, agentproto.OlderTurnsResult{
			Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{restrictedAnswerWireItem()}}},
		})
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], agentproto.TurnItemSourceAnswerBlocked)
	})
}

// Live completion and the turn reconciliation that follows it must both replace the answer
// that streamed before the restriction arrived.
func TestRestrictedAnswerStaysTextlessAcrossLiveEvents(t *testing.T) {
	a, _, _ := newHistoryTestController(t)
	a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "running"})
	const turnID = "t1"
	send := func(seq uint64, typ string, mutate func(*agentproto.SessionEvent)) {
		t.Helper()
		ev := agentproto.SessionEvent{Seq: seq, Type: typ, SessionID: restrictedSessionID, TurnID: turnID, ItemID: "ans-1", Status: "assistant"}
		mutate(&ev)
		a.ApplyAgentSessionEvent(ev)
	}

	send(1, "turn_started", func(ev *agentproto.SessionEvent) {
		ev.ItemID, ev.Status = "", "running"
	})
	send(2, "item_started", func(ev *agentproto.SessionEvent) {
		ev.Item = &agentproto.TurnItem{ID: "ans-1", Kind: "assistant", Phase: "final_answer", Status: "running", StartedAtMs: 1000}
	})
	send(3, "agent_delta", func(ev *agentproto.SessionEvent) {
		ev.Delta = "streamed answer before moderation"
	})
	sv := a.State.Sessions[restrictedSessionID]
	if ri := sv.LookupRenderItem(turnID, "ans-1"); ri == nil || ri.Text != "streamed answer before moderation" {
		t.Fatalf("expected the answer to stream before the restriction arrives, got %+v", ri)
	}

	completed := restrictedAnswerWireItem()
	send(4, "item_completed", func(ev *agentproto.SessionEvent) {
		ev.Status, ev.Text, ev.Phase = "completed", completed.Text, completed.Phase
		ev.Item = &completed
	})
	assertRestrictedAnswerTextless(t, sv, agentproto.TurnItemSourceAnswerBlocked)

	send(5, "agent_delta", func(ev *agentproto.SessionEvent) {
		ev.Delta = "late delta after the restriction"
	})
	assertRestrictedAnswerTextless(t, sv, agentproto.TurnItemSourceAnswerBlocked)
	send(5, "agent_delta", func(ev *agentproto.SessionEvent) {
		// A late commentary delta must not re-type the item around the restriction.
		ev.Status, ev.Phase = "commentary", "commentary"
		ev.Delta = "late commentary delta after the restriction"
	})
	assertRestrictedAnswerTextless(t, sv, agentproto.TurnItemSourceAnswerBlocked)

	send(6, "turn_completed", func(ev *agentproto.SessionEvent) {
		ev.Status = "completed"
		ev.TurnItems = []agentproto.TurnItem{restrictedAnswerWireItem()}
	})
	assertRestrictedAnswerTextless(t, sv, agentproto.TurnItemSourceAnswerBlocked)
}

func wellbeingReplacedAnswerWireItem() agentproto.TurnItem {
	item := restrictedAnswerWireItem()
	item.Source = agentproto.TurnItemSourceAnswerWellbeing
	return item
}

// A hidden answer that the provider replaces with a wellbeing helpline note is
// restricted the same way on every path. The note is the client's own copy, so the
// item still carries none of the answer text.
func TestWellbeingReplacedAnswerStaysTextless(t *testing.T) {
	const want = agentproto.TurnItemSourceAnswerWellbeing

	t.Run("cold hydrate", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("completed", []agentproto.TurnItem{wellbeingReplacedAnswerWireItem()}))
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], want)
	})

	t.Run("warm hydrate over a streamed answer", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("running", []agentproto.TurnItem{
			{ID: "ans-1", Kind: "assistant", Phase: "final_answer", Text: "streamed answer before moderation", Status: "running", StartedAtMs: 1000},
		}))
		a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("completed", []agentproto.TurnItem{wellbeingReplacedAnswerWireItem()}))
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], want)
	})

	t.Run("older history pull", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "idle"})
		a.ApplyAgentOlderTurns(restrictedSessionID, agentproto.OlderTurnsResult{
			Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{wellbeingReplacedAnswerWireItem()}}},
		})
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], want)
	})

	t.Run("live completion", func(t *testing.T) {
		a, _, _ := newHistoryTestController(t)
		a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "running"})
		a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, Type: "turn_started", SessionID: restrictedSessionID, TurnID: "t1", Status: "running"})
		a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 2, Type: "item_started", SessionID: restrictedSessionID, TurnID: "t1", ItemID: "ans-1", Status: "assistant",
			Item: &agentproto.TurnItem{ID: "ans-1", Kind: "assistant", Phase: "final_answer", Status: "running", StartedAtMs: 1000}})
		replaced := wellbeingReplacedAnswerWireItem()
		a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 3, Type: "item_completed", SessionID: restrictedSessionID, TurnID: "t1", ItemID: "ans-1", Status: "completed", Item: &replaced})
		assertRestrictedAnswerTextless(t, a.State.Sessions[restrictedSessionID], want)
	})
}

// A presented answer keeps its text and its wellbeing note through every path.
func TestWellbeingAnnotatedAnswerKeepsTextAndNote(t *testing.T) {
	const answer = "the answer the provider presents with a wellbeing note"
	annotated := func(source string) agentproto.TurnItem {
		return agentproto.TurnItem{
			ID: "ans-1", Kind: "assistant", Phase: "final_answer", Source: source,
			Text: answer, Status: "completed", StartedAtMs: 1000, CompletedAtMs: 2500,
		}
	}
	assertAnnotated := func(t *testing.T, sv *SessionView, source string) {
		t.Helper()
		ri := sv.LookupRenderItem("t1", "ans-1")
		if ri == nil {
			t.Fatal("annotated answer missing")
		}
		restricted := agentproto.IsRestrictedAnswer(agentproto.TurnItem{Kind: ri.Kind, Source: ri.Source})
		if restricted || ri.Kind != "assistant" || ri.Text != answer {
			t.Fatalf("the answer must stay presented with its text: %+v", ri)
		}
		if ri.Source != source {
			t.Fatalf("note source = %q, want %q", ri.Source, source)
		}
	}

	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "note about the prompt", source: agentproto.TurnItemSourceWellbeingPrompt},
		{name: "note about the answer", source: agentproto.TurnItemSourceWellbeingAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("cold hydrate", func(t *testing.T) {
				a, _, _ := newHistoryTestController(t)
				a.ApplyAgentHydrateResult(restrictedAnswerHydrateResult("completed", []agentproto.TurnItem{annotated(tc.source)}))
				assertAnnotated(t, a.State.Sessions[restrictedSessionID], tc.source)
			})
			t.Run("older history pull", func(t *testing.T) {
				a, _, _ := newHistoryTestController(t)
				a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "idle"})
				a.ApplyAgentOlderTurns(restrictedSessionID, agentproto.OlderTurnsResult{
					Turns: []agentproto.HydrateTurn{{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{annotated(tc.source)}}},
				})
				assertAnnotated(t, a.State.Sessions[restrictedSessionID], tc.source)
			})
			t.Run("live completion after streaming", func(t *testing.T) {
				a, _, _ := newHistoryTestController(t)
				a.State.Index.Sessions = append(a.State.Index.Sessions, agentproto.Session{ID: restrictedSessionID, ProjectID: "proj-1", Status: "running"})
				a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 1, Type: "turn_started", SessionID: restrictedSessionID, TurnID: "t1", Status: "running"})
				a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 2, Type: "item_started", SessionID: restrictedSessionID, TurnID: "t1", ItemID: "ans-1", Status: "assistant",
					Item: &agentproto.TurnItem{ID: "ans-1", Kind: "assistant", Phase: "final_answer", Status: "running", StartedAtMs: 1000}})
				a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 3, Type: "agent_delta", SessionID: restrictedSessionID, TurnID: "t1", ItemID: "ans-1", Status: "assistant", Delta: answer})
				completed := annotated(tc.source)
				a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 4, Type: "item_completed", SessionID: restrictedSessionID, TurnID: "t1", ItemID: "ans-1", Status: "completed", Item: &completed})
				assertAnnotated(t, a.State.Sessions[restrictedSessionID], tc.source)
				a.ApplyAgentSessionEvent(agentproto.SessionEvent{Seq: 5, Type: "turn_completed", SessionID: restrictedSessionID, TurnID: "t1", Status: "completed", TurnItems: []agentproto.TurnItem{completed}})
				assertAnnotated(t, a.State.Sessions[restrictedSessionID], tc.source)
			})
		})
	}
}
