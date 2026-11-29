package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"strings"
	"testing"
	"time"
)

// A thought item followed by a later step can never still be streaming: the
// model already moved on. When its item_completed notification is lost the row
// would otherwise keep a spinner and a growing timer in the middle of an
// otherwise finished step list.
func TestSettleAgentOvertakenThoughtsCompletesEarlierThinking(t *testing.T) {
	now := time.Now()
	start := now.Add(-17 * time.Minute).UnixMilli()
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", SentAtMs: start - 1000},
				{ID: "th1", TurnID: "turn-1", Kind: "thought", Status: "running", SentAtMs: start, ThoughtText: "measuring"},
				{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Completed: true, Status: "completed", SentAtMs: start + 3000},
				{ID: "th2", TurnID: "turn-1", Kind: "thought", Status: "running", SentAtMs: start + 4000, ThoughtText: "still live"},
			},
		},
	}

	settled := chat.SettleAgentOvertakenThoughts(sv, now)
	if len(settled) != 1 || settled[0].ItemID != "th1" {
		t.Fatalf("settled = %+v, want only th1", settled)
	}
	th1 := sv.Items[1]
	if !th1.Completed || th1.Status != "completed" {
		t.Fatalf("th1 = completed:%v status:%q, want completed", th1.Completed, th1.Status)
	}
	if th1.DurationMs != 3000 {
		t.Fatalf("th1 duration = %d, want 3000 (next item start)", th1.DurationMs)
	}
	if settled[0].NextKind != "command" {
		t.Fatalf("next kind = %q, want command", settled[0].NextKind)
	}
	// The trailing thought is the live one; it must keep running.
	if th2 := sv.Items[3]; th2.Completed || th2.Status != "running" {
		t.Fatalf("trailing th2 = completed:%v status:%q, want still running", th2.Completed, th2.Status)
	}
}

// A mid-turn steer message can land while the model is still thinking, so a
// trailing user item must not settle the live thought.
func TestSettleAgentOvertakenThoughtsIgnoresTrailingSteer(t *testing.T) {
	now := time.Now()
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "th1", TurnID: "turn-1", Kind: "thought", Status: "running", SentAtMs: now.UnixMilli() - 5000},
				{ID: "u-steer", TurnID: "turn-1", Kind: "user", Phase: "steer", Completed: true, Status: "completed"},
			},
		},
	}

	if settled := chat.SettleAgentOvertakenThoughts(sv, now); len(settled) != 0 {
		t.Fatalf("settled = %+v, want none for a trailing steer", settled)
	}
	if sv.Items[0].Completed {
		t.Fatal("live thought before a steer must stay running")
	}
}

// A newer step that has merely started is not enough to prove a thought is
// over, so the live row must survive until that step completes.
func TestAgentItemStartDoesNotSettleLiveThought(t *testing.T) {
	now := time.Now()
	sv := &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Items: []*chat.AgentRenderItem{
				{ID: "th1", TurnID: "turn-1", Kind: "thought", Status: "running", SentAtMs: now.UnixMilli() - 5000},
				{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Status: "running", SentAtMs: now.UnixMilli() - 1000},
			},
		},
	}

	if settled := chat.SettleAgentOvertakenThoughts(sv, now); len(settled) != 0 {
		t.Fatalf("settled = %+v, want none while the newer step is still running", settled)
	}
	if sv.Items[0].Completed {
		t.Fatal("thought must stay running until a newer step completes")
	}
}

// The event path must repair the state once the newer step completes, and log
// that it happened so a later bundle shows how often completions go missing.
func TestAgentItemCompleteSettlesOvertakenThought(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)
	sv := a.chatCtrl().State.EnsureSessionView("sess-overtaken")

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "turn_started", SessionID: "sess-overtaken", ThreadID: "thr-overtaken", TurnID: "turn-1",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_started", SessionID: "sess-overtaken", ThreadID: "thr-overtaken",
		TurnID: "turn-1", ItemID: "th1", Status: "thought",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "reasoning_text_delta", SessionID: "sess-overtaken", ThreadID: "thr-overtaken",
		TurnID: "turn-1", ItemID: "th1", Delta: "measuring the toolbar",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_started", SessionID: "sess-overtaken", ThreadID: "thr-overtaken",
		TurnID: "turn-1", ItemID: "cmd-1", Status: "command",
	})
	if th := sv.ItemByID["th1"]; th == nil || th.Completed {
		t.Fatalf("thought settled too early, item=%+v", th)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: "sess-overtaken", ThreadID: "thr-overtaken",
		TurnID: "turn-1", ItemID: "cmd-1", Status: "command", DurationMs: 800,
	})

	th := sv.ItemByID["th1"]
	if th == nil {
		t.Fatal("thought item missing")
	}
	if !th.Completed || th.Status != "completed" {
		t.Fatalf("thought = completed:%v status:%q, want settled once the command completed", th.Completed, th.Status)
	}
	if th.ThoughtText == "" {
		t.Fatal("settling must keep the streamed thought text")
	}

	logText := readAgentDiagLog(t, logPath)
	for _, want := range []string{
		`"event":"overtaken_thought_settled"`,
		`"item_id":"th1"`,
		`"next_kind":"command"`,
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("diagnostics log missing %s: %s", want, logText)
		}
	}
}

// A thought completion that does reach the client must be recorded with its
// prior state, so the next bundle can be paired against the server log.
func TestAgentThoughtCompletionRecordsArrival(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	logPath := enableAgentDiagForTest(t, a)
	a.chatCtrl().State.EnsureSessionView("sess-thought-log")

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "turn_started", SessionID: "sess-thought-log", ThreadID: "thr-log", TurnID: "turn-1",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_started", SessionID: "sess-thought-log", ThreadID: "thr-log",
		TurnID: "turn-1", ItemID: "th1", Status: "thought",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "reasoning_text_delta", SessionID: "sess-thought-log", ThreadID: "thr-log",
		TurnID: "turn-1", ItemID: "th1", Delta: "reasoning",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: "sess-thought-log", ThreadID: "thr-log",
		TurnID: "turn-1", ItemID: "th1", Status: "thought", DurationMs: 1200,
	})

	logText := readAgentDiagLog(t, logPath)
	for _, want := range []string{
		`"event":"thought_completed"`,
		`"item_id":"th1"`,
		`"was_running":true`,
		`"duration_ms":1200`,
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("diagnostics log missing %s: %s", want, logText)
		}
	}
}

// Even without the state repair, rendering must never leave a live thinking
// block in the middle of the timeline.
func TestTimelineThinkingGroupNotRunningBeforeLaterGroup(t *testing.T) {
	groups := chat.BuildAgentTimelineGroups([]*chat.AgentRenderItem{
		{ID: "th1", Kind: "thought", ThoughtText: "done but lost its completion", Status: "running"},
		{ID: "a1", Kind: "assistant", Text: "final answer", Status: "completed", Completed: true},
	})
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	if groups[0].Kind != chat.AgentTimelineThinking {
		t.Fatalf("first group kind = %v, want thinking", groups[0].Kind)
	}
	if groups[0].Running {
		t.Fatal("a thinking block followed by a later group must not report running")
	}
}

// A later group that is itself still streaming does not prove the thought is
// over, so the thinking block stays live.
func TestTimelineThinkingGroupStaysLiveBeforeUnfinishedGroup(t *testing.T) {
	groups := chat.BuildAgentTimelineGroups([]*chat.AgentRenderItem{
		{ID: "th1", Kind: "thought", ThoughtText: "still thinking", Status: "running"},
		{ID: "a1", Kind: "assistant", Text: "streaming answer", Status: "running"},
	})
	if len(groups) != 2 || groups[0].Kind != chat.AgentTimelineThinking {
		t.Fatalf("groups = %+v, want thinking then text", groups)
	}
	if !groups[0].Running {
		t.Fatal("a thinking block before an unfinished group must stay live")
	}
}

// A work span that mixes thoughts and tools is only live while one of its tools
// is running; an unterminated thought inside it must not keep the span live.
func TestTimelineMixedSpanNotRunningForOvertakenThought(t *testing.T) {
	groups := chat.BuildAgentTimelineGroups([]*chat.AgentRenderItem{
		{ID: "th1", Kind: "thought", ThoughtText: "stale", Status: "running"},
		{ID: "cmd-1", Kind: "command", Command: "rg toolbar", Completed: true, Status: "completed"},
		{ID: "a1", Kind: "assistant", Text: "done", Completed: true, Status: "completed"},
	})
	if len(groups) != 2 || groups[0].Kind != chat.AgentTimelineTools {
		t.Fatalf("groups = %+v, want a tools span then text", groups)
	}
	if groups[0].Running {
		t.Fatal("a tools span whose only unfinished item is a thought must not report running")
	}
}

// The rendered chat must show the overtaken thought as finished instead of a
// live "Thinking for 17m" row above steps that already completed.
func TestAgentChatRendersOvertakenThoughtAsSettled(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Overtaken-Thought", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Overtaken thought", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	now := tt.Now()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Text: "check the toolbar", Completed: true, Status: "completed", SentAtMs: now.Add(-time.Minute).UnixMilli()},
		{ID: "th1", TurnID: "t1", Kind: "thought", ThoughtText: "Measuring the toolbar buttons.", Status: "running", SentAtMs: now.Add(-30 * time.Second).UnixMilli()},
		{ID: "c1", TurnID: "t1", Kind: "commentary", Text: "Checking the overflow rule now.", Completed: true, Status: "completed"},
	}
	sv.ItemByID = make(map[string]*chat.AgentRenderItem, len(sv.Items))
	for _, it := range sv.Items {
		sv.ItemByID[it.ID] = it
	}
	sv.ContentSeq++
	tt.Frame()

	if tt.HasText("Thinking for") {
		t.Fatalf("overtaken thought still renders as live, texts=%v", tt.Texts())
	}
	if !tt.HasText("Thought") {
		t.Fatalf("expected a settled thought row, texts=%v", tt.Texts())
	}
}
