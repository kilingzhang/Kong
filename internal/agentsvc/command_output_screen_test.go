package agentsvc

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func (st *sessionStreamState) noteLiveEventLocked(ev agentproto.SessionEvent) {
	st.noteLiveEventWithOutputLocked(ev, nil)
}

func TestTerminalOutputScreenStateAndCommandOutputHub(t *testing.T) {
	hub := NewCommandOutputHub()

	// Normal output without \r or \x1b keeps lazy screen state unallocated.
	plain := hub.Append("s1", "item-1", "hello\n", "world\n")
	if plain != "hello\nworld\n" {
		t.Fatalf("plain = %q", plain)
	}
	hub.mu.Lock()
	if len(hub.states) != 0 {
		hub.mu.Unlock()
		t.Fatalf("expected lazy hub to avoid allocating state for plain output, got %d", len(hub.states))
	}
	hub.mu.Unlock()

	// Carriage-return overwrite and ANSI erase-line (\x1b[K) reduce in place.
	out := hub.Append("s1", "item-2", "Start\nDownloading 10%", "\rDownloading 50%\x1b[K\rDone!\x1b[K\n")
	if out != "Start\nDone!\n" {
		t.Fatalf("screen reduction = %q, want %q", out, "Start\nDone!\n")
	}

	// Cursor up (\x1b[1A) + \x1b[2K overwrites previous line cleanly.
	out = hub.Append("s1", "item-2", out, "line2\x1b[1A\x1b[2Kreplaced line1\n")
	if !strings.Contains(out, "replaced line1") || strings.Contains(out, "Done!") {
		t.Fatalf("cursor-up erase reduction = %q", out)
	}

	hub.ClearItem("s1", "item-2")
	hub.mu.Lock()
	if len(hub.states) != 0 {
		hub.mu.Unlock()
		t.Fatalf("expected ClearItem to release state, got %d", len(hub.states))
	}
	hub.mu.Unlock()
}

func TestPostTurnBackgroundCommandOutputDeltaAndDiscardItem(t *testing.T) {
	hub := NewCommandOutputHub()
	var emitted []agentproto.SessionEvent
	batcher := newDeltaBatcherWithConfig(time.Hour, time.Hour, 4096, func(ev agentproto.SessionEvent) {
		emitted = append(emitted, ev)
	})
	defer batcher.Close()

	// Post-turn settled stream (activeTurnID == "") should still update running bg command item.
	st := &sessionStreamState{
		liveItems:        make(map[string]*liveStreamItem),
		turnPlans:        make(map[string]agentproto.TurnItem),
		reasoningPartIdx: make(map[string]int64),
	}
	li := st.upsertLiveItemLocked("turn-old", "bg-cmd-1")
	li.item = agentproto.TurnItem{ID: "bg-cmd-1", Kind: "command", Status: "running"}
	st.noteLiveEventWithOutputLocked(agentproto.SessionEvent{
		Type:      "command_output_delta",
		SessionID: "s-bg",
		ItemID:    "bg-cmd-1",
		Delta:     "tick 1\rtick 2\n",
	}, hub)
	if li.item.Output != "tick 2\n" {
		t.Fatalf("expected post-turn bg command_output_delta reduced to 'tick 2\\n', got %q", li.item.Output)
	}

	// DiscardItem drops buffered deltas before flush.
	batcher.Add(agentproto.SessionEvent{Type: "agent_delta", SessionID: "s1", TurnID: "t1", ItemID: "drop-me", Delta: "discarded"})
	batcher.Add(agentproto.SessionEvent{Type: "agent_delta", SessionID: "s1", TurnID: "t1", ItemID: "keep-me", Delta: "kept"})
	batcher.DiscardItem("s1", "t1", "drop-me")
	batcher.FlushTurn("s1", "t1")
	if len(emitted) != 1 || emitted[0].ItemID != "keep-me" || emitted[0].Delta != "kept" {
		t.Fatalf("expected only keep-me emitted after DiscardItem, got %+v", emitted)
	}
}

func TestHandoffBudgetCommandTailCapSubagentCountAndChildWakeGuard(t *testing.T) {
	// 1. S8: 2000-rune command tail cap in handoff budget.
	longOut := strings.Repeat("A", 500) + strings.Repeat("Z", 2100)
	msg, ok := historicalMessageFromItem("s1", "t1", "completed", 0, agentproto.TurnItem{
		ID:      "cmd-long",
		Kind:    "command",
		Command: "make test",
		Output:  longOut,
	})
	if !ok {
		t.Fatal("expected normalized command message")
	}
	if !strings.Contains(msg.Text, "...[earlier output omitted]") || strings.Contains(msg.Text, strings.Repeat("A", 10)) || !strings.HasSuffix(msg.Text, strings.Repeat("Z", 2000)) {
		t.Fatalf("expected 2000-rune trailing cap on command output, len=%d", len(msg.Text))
	}

	// 2. S9 & S11: RunningSubagentCount enrichment + hasQueuedTurns child-wake guard.
	svc := newPropService(t, Options{})
	proj, _, err := svc.AddProject("sub-proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Parent",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		_, _, _, err := svc.store.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
			ParentSessionID: parent.ID,
			ThreadID:        fmt.Sprintf("sub-thr-%d", i),
			Origin:          agentproto.SubagentOriginAppOwned,
			Status:          agentproto.SubagentStatusRunning,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	snap := svc.Index()
	var foundParent *agentproto.Session
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == parent.ID {
			foundParent = &snap.Sessions[i]
			break
		}
	}
	if foundParent == nil || foundParent.RunningSubagentCount != 2 {
		t.Fatalf("expected parent RunningSubagentCount=2, got %+v", foundParent)
	}

	child, _, ok := svc.store.FindSessionByThreadID("sub-thr-1")
	if !ok {
		t.Fatal("expected sub-thr-1 session")
	}
	if _, err := svc.EnqueueTurn(t.Context(), agentproto.StartTurnOptions{SessionID: child.ID, Prompt: "next queued step"}); err != nil {
		t.Fatal(err)
	}
	// While child has queued turns, handleChildTurnCompleted must NOT mark it completed or wake parent.
	svc.handleChildTurnCompleted(child, "completed", []agentproto.TurnItem{{Kind: "assistant", Text: "intermediate"}}, "")
	afterChild, _, _ := svc.store.FindSession(child.ID)
	if afterChild.ProviderSubagent.Status != agentproto.SubagentStatusRunning {
		t.Fatalf("expected child subagent to remain running while queued turns exist, got %q", afterChild.ProviderSubagent.Status)
	}
}
