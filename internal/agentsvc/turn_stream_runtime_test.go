//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"kong/internal/agentproto"
)

func TestLiveStreamTextTruncation(t *testing.T) {
	for _, tc := range []struct {
		event string
		text  func(agentproto.TurnItem) string
	}{
		{"agent_delta", func(it agentproto.TurnItem) string { return it.Text }},
		{"plan_delta", func(it agentproto.TurnItem) string { return it.Text }},
		{"reasoning_summary_delta", func(it agentproto.TurnItem) string { return it.ThoughtSummary }},
		{"reasoning_text_delta", func(it agentproto.TurnItem) string { return it.ThoughtText }},
	} {
		t.Run(tc.event, func(t *testing.T) {
			const limit = maxHydrateItemTextBytes
			var s Service
			st := s.ensureSessionStreamLocked("session")
			st.noteLiveEventLocked(agentproto.SessionEvent{Type: "turn_started", TurnID: "turn"})
			var want string
			for i, delta := range []string{
				strings.Repeat("小a", limit/8),
				strings.Repeat("小a", limit/8-1) + " \t",
				"中文",
				"继续",
				"再写",
				"",
			} {
				if i >= 3 && tc.event == "reasoning_summary_delta" && !strings.HasSuffix(want, "\n\n") {
					st.noteLiveEventLocked(agentproto.SessionEvent{Type: "reasoning_summary_part", ItemID: "item"})
					want += "\n\n"
				}
				st.noteLiveEventLocked(agentproto.SessionEvent{Type: tc.event, ItemID: "item", Delta: delta})
				want = truncateUTF8Bytes(want+delta, limit)
				got := tc.text(st.liveItems[streamItemMapKey("turn", "item")].item)
				if got != want || !utf8.ValidString(got) {
					t.Fatalf("batch %d: got %d bytes (valid UTF-8: %v), want exact %d-byte legacy text", i, len(got), utf8.ValidString(got), len(want))
				}
			}
		})
	}
}

func TestLiveStreamTextHydrateSnapshots(t *testing.T) {
	const sessionID, turnID = "session", "turn"
	var s Service
	emit := func(ev agentproto.SessionEvent) {
		ev.SessionID, ev.TurnID = sessionID, turnID
		s.deliverSessionEvent(ev)
	}
	delta := func(kind, id, text string) {
		emit(agentproto.SessionEvent{Type: kind, ItemID: id, Delta: text})
	}
	snapshot := func() []agentproto.TurnItem {
		t.Helper()
		turns, active, seq := s.overlayLiveStreamOnHydrateWithSeq(sessionID, "", nil, 1, turnID)
		if active != turnID || seq != s.SessionLastSeq(sessionID) || len(turns) != 1 || len(turns[0].Items) != 3 {
			t.Fatalf("unexpected hydrate snapshot: active=%q seq=%d turns=%+v", active, seq, turns)
		}
		return turns[0].Items
	}
	emit(agentproto.SessionEvent{Type: "turn_started"})
	delta("agent_delta", "answer", "答")
	delta("agent_delta", "answer", "案")
	delta("plan_delta", "plan", "计")
	delta("plan_delta", "plan", "划")
	delta("reasoning_summary_delta", "thought", "概览")
	delta("reasoning_summary_part", "thought", "")
	delta("reasoning_summary_part", "thought", "")
	delta("reasoning_summary_delta", "thought", "第二段")
	delta("reasoning_text_delta", "thought", "推")
	delta("reasoning_text_delta", "thought", "理")
	before := snapshot()

	emit(agentproto.SessionEvent{Type: "item_started", Item: &agentproto.TurnItem{ID: "answer", Kind: "assistant"}})
	delta("agent_delta", "answer", "。")
	emit(agentproto.SessionEvent{Type: "item_completed", Item: &agentproto.TurnItem{ID: "answer", Kind: "assistant", Status: "completed", Text: "答\n…"}})
	emit(agentproto.SessionEvent{Type: "turn_plan_updated", Item: &agentproto.TurnItem{ID: "plan", Kind: "plan", Text: "新"}})
	delta("plan_delta", "plan", "清单")
	emit(agentproto.SessionEvent{Type: "item_completed", Item: &agentproto.TurnItem{ID: "thought", Kind: "thought", Status: "completed", ThoughtSummary: "小结"}})
	delta("reasoning_summary_delta", "thought", "更新")
	after := snapshot()

	if before[0].Text != "答案" || before[1].Text != "计划" || before[2].ThoughtSummary != "概览\n\n第二段" || before[2].ThoughtText != "推理" {
		t.Fatalf("unexpected first snapshot: %+v", before)
	}
	if after[0].Text != "答案。" || after[0].Status != "completed" || after[1].Text != "新清单" || after[1].Source != "checklist" ||
		after[2].ThoughtSummary != "小结更新" || after[2].ThoughtText != "推理" || after[2].Status != "completed" {
		t.Fatalf("unexpected snapshot after settlement and replacement: %+v", after)
	}

	emit(agentproto.SessionEvent{Type: "item_completed", Item: &agentproto.TurnItem{ID: "thought", Kind: "thought", Status: "failed"}})
	failed := snapshot()[2]
	if failed.Status != "failed" || failed.ThoughtSummary != "" || failed.ThoughtText != "" {
		t.Fatalf("failed item kept superseded text: %+v", failed)
	}
}

func TestStreamReplaySessionLimits(t *testing.T) {
	const sessionID = "session"
	t.Run("event count and wraparound", func(t *testing.T) {
		var s Service
		for i := range maxReplayEvents + 4 {
			s.deliverSessionEvent(agentproto.SessionEvent{Type: "warning", SessionID: sessionID, Text: fmt.Sprint(i)})
		}
		if _, last, ok := s.ReplayCommittedEventsSince(sessionID, 3); ok || last != maxReplayEvents+4 {
			t.Fatalf("evicted cursor: last=%d ok=%v", last, ok)
		}
		events, last, ok := s.ReplayCommittedEventsSince(sessionID, 4)
		if !ok || last != maxReplayEvents+4 || len(events) != maxReplayEvents {
			t.Fatalf("retained suffix: count=%d last=%d ok=%v", len(events), last, ok)
		}
		for i, ev := range events {
			if ev.Seq != uint64(i+5) || ev.Text != fmt.Sprint(i+4) {
				t.Fatalf("event %d: seq=%d text=%q", i, ev.Seq, ev.Text)
			}
		}
	})

	t.Run("allocated slots and nested payload bytes", func(t *testing.T) {
		var s Service
		var deliveredSeq uint64
		s.callbacks.onSessionEvent = func(ev agentproto.SessionEvent) { deliveredSeq = ev.Seq }
		ev := agentproto.SessionEvent{
			Type: "request_created", SessionID: sessionID,
			Request: &agentproto.PendingRequest{ToolArguments: strings.Repeat("a", maxReplayBytes/4)},
		}
		for range 4 {
			s.deliverSessionEvent(ev)
		}
		ring := &s.streams.streamBySession[sessionID].replay
		if ring.sizeBytes() > maxReplayBytes || s.streams.replay.bytes <= ring.payloadBytes {
			t.Fatalf("replay charge %d with %d payload bytes", s.streams.replay.bytes, ring.payloadBytes)
		}
		if _, last, ok := s.ReplayCommittedEventsSince(sessionID, 0); ok || last != 4 {
			t.Fatalf("expected byte-limit miss: last=%d ok=%v", last, ok)
		}
		events, last, ok := s.ReplayCommittedEventsSince(sessionID, 1)
		if !ok || last != 4 || len(events) != 3 || events[0].Request.ToolArguments != ev.Request.ToolArguments {
			t.Fatalf("expected nested payload intact after eviction: count=%d last=%d ok=%v", len(events), last, ok)
		}

		ev.Request = &agentproto.PendingRequest{ToolArguments: strings.Repeat("b", maxReplayBytes)}
		s.deliverSessionEvent(ev)
		if deliveredSeq != 5 || s.streams.replay.bytes != 0 || len(ring.slots) != 0 {
			t.Fatalf("oversized event: delivered seq=%d, replay bytes=%d, slots=%d", deliveredSeq, s.streams.replay.bytes, len(ring.slots))
		}
		s.deliverSessionEvent(agentproto.SessionEvent{Type: "request_resolved", SessionID: sessionID})
		if _, last, ok := s.ReplayCommittedEventsSince(sessionID, 4); ok || last != 6 {
			t.Fatalf("expected miss across oversized event: last=%d ok=%v", last, ok)
		}
		events, last, ok = s.ReplayCommittedEventsSince(sessionID, 5)
		if !ok || last != 6 || len(events) != 1 || events[0].Seq != 6 {
			t.Fatalf("expected replay to resume: count=%d last=%d ok=%v", len(events), last, ok)
		}
	})
}

func TestStreamReplayGlobalEvictionKeepsActiveTurn(t *testing.T) {
	const sessionID, turnID = "active", "turn"
	var s Service
	s.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sessionID, TurnID: turnID})
	s.deliverSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sessionID, TurnID: turnID, ItemID: "answer", Delta: "进行中"})

	const payloadSize = 512 << 10
	payload := strings.Repeat("x", payloadSize)
	var recentID string
	for i := range maxReplayCacheBytes / payloadSize {
		recentID = fmt.Sprintf("session-%d", i)
		s.deliverSessionEvent(agentproto.SessionEvent{Type: "warning", SessionID: recentID, Title: payload})
		if s.streams.replay.bytes > maxReplayCacheBytes {
			t.Fatalf("global replay charge %d exceeds %d", s.streams.replay.bytes, maxReplayCacheBytes)
		}
	}
	if _, last, ok := s.ReplayCommittedEventsSince(sessionID, 0); ok || last != 2 {
		t.Fatalf("stale cursor after eviction: last=%d ok=%v", last, ok)
	}
	if events, last, ok := s.ReplayCommittedEventsSince(sessionID, 2); !ok || last != 2 || len(events) != 0 {
		t.Fatalf("current cursor after eviction: count=%d last=%d ok=%v", len(events), last, ok)
	}
	if events, _, ok := s.ReplayCommittedEventsSince(recentID, 0); !ok || len(events) != 1 || events[0].Title != payload {
		t.Fatal("recent replay was lost")
	}

	s.deliverSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sessionID, TurnID: turnID, ItemID: "answer", Delta: "，继续"})
	events, last, ok := s.ReplayCommittedEventsSince(sessionID, 2)
	if !ok || last != 3 || len(events) != 1 || events[0].Seq != 3 || events[0].Delta != "，继续" {
		t.Fatalf("new replay after eviction: events=%+v last=%d ok=%v", events, last, ok)
	}
	turns, active, seq := s.overlayLiveStreamOnHydrateWithSeq(sessionID, turnID, nil, 2, turnID)
	if active != turnID || seq != 3 || len(turns) != 1 || len(turns[0].Items) != 1 || turns[0].Items[0].Text != "进行中，继续" {
		t.Fatalf("eviction changed active hydrate: turns=%+v active=%q seq=%d", turns, active, seq)
	}
	if _, last, ok := s.ReplayCommittedEventsSince(sessionID, 4); ok || last != 3 {
		t.Fatalf("future cursor: last=%d ok=%v", last, ok)
	}
}

func TestStreamReplayReleasedOnArchiveAndDelete(t *testing.T) {
	s, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	proj, _, err := s.AddProject("Replay", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	create := func(title string) string {
		t.Helper()
		sess, _, err := s.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID, Title: title, Engine: agentproto.EngineFake,
		})
		if err != nil {
			t.Fatal(err)
		}
		s.emitEvent(agentproto.SessionEvent{Type: "warning", SessionID: sess.ID, Text: title})
		return sess.ID
	}
	checkCache := func(wantRings int) {
		t.Helper()
		s.streams.streamMu.Lock()
		defer s.streams.streamMu.Unlock()
		if c := &s.streams.replay; c.recent.Len() != wantRings || (c.bytes == 0) != (wantRings == 0) {
			t.Fatalf("replay retains %d rings (%d bytes), want %d rings", c.recent.Len(), c.bytes, wantRings)
		}
	}
	archiveID, deleteID := create("archive"), create("delete")
	checkCache(2)
	if _, err := s.ArchiveSession(t.Context(), archiveID); err != nil {
		t.Fatal(err)
	}
	checkCache(1)
	if _, last, ok := s.ReplayCommittedEventsSince(archiveID, 1); ok || last != 0 {
		t.Fatalf("archived cursor: last=%d ok=%v", last, ok)
	}
	if _, err := s.DeleteSession(t.Context(), deleteID); err != nil {
		t.Fatal(err)
	}
	checkCache(0)
}

func TestCommandOutputDeltaRequiresStartedItem(t *testing.T) {
	var s Service
	st := s.ensureSessionStreamLocked("cmd-sess")
	st.noteLiveEventLocked(agentproto.SessionEvent{Type: "turn_started", TurnID: "turn-1"})

	// Orphan delta with unknown ItemID must not create a synthetic command item.
	st.noteLiveEventLocked(agentproto.SessionEvent{
		Type:   "command_output_delta",
		TurnID: "turn-1",
		ItemID: "ghost-subagent-cmd",
		Delta:  "leaked chunk\n",
	})
	if len(st.liveItems) != 0 {
		t.Fatalf("expected orphan command_output_delta to create 0 liveItems, got %+v", st.liveItems)
	}

	// Started command item receives subsequent deltas normally.
	st.noteLiveEventLocked(agentproto.SessionEvent{
		Type:   "item_started",
		TurnID: "turn-1",
		ItemID: "real-cmd",
		Item:   &agentproto.TurnItem{ID: "real-cmd", Kind: "command", Command: "echo ok", Status: "running"},
	})
	st.noteLiveEventLocked(agentproto.SessionEvent{
		Type:   "command_output_delta",
		TurnID: "turn-1",
		ItemID: "real-cmd",
		Delta:  "ok\n",
	})
	li := st.liveItems[streamItemMapKey("turn-1", "real-cmd")]
	if li == nil || li.item.Output != "ok\n" || li.item.Kind != "command" {
		t.Fatalf("expected real-cmd output appended cleanly, got %+v", li)
	}
}

func TestDeliverSessionEventTruncatesItemFields(t *testing.T) {
	var s Service
	var captured []agentproto.SessionEvent
	s.callbacks.onSessionEvent = func(ev agentproto.SessionEvent) {
		captured = append(captured, ev)
	}

	rawOutput := "HEAD_" + strings.Repeat("x", maxItemOutputBytes+2048) + "_TAIL"
	rawThought := strings.Repeat("思", maxHydrateItemTextBytes/2+256)
	origItem := &agentproto.TurnItem{
		ID:          "cmd-1",
		Kind:        "command",
		Output:      rawOutput,
		ThoughtText: rawThought,
	}

	s.deliverSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: "trunc-sess",
		TurnID:    "turn-1",
		ItemID:    "cmd-1",
		Item:      origItem,
	})

	if len(captured) != 1 || captured[0].Item == nil {
		t.Fatalf("expected 1 delivered event with item, got %+v", captured)
	}
	got := captured[0].Item
	if len(got.Output) > maxItemOutputBytes || !utf8.ValidString(got.Output) {
		t.Fatalf("output bytes = %d (valid UTF-8=%v), want <= %d", len(got.Output), utf8.ValidString(got.Output), maxItemOutputBytes)
	}
	if !strings.HasPrefix(got.Output, "HEAD_") || !strings.HasSuffix(got.Output, "_TAIL") {
		t.Fatalf("expected head+tail truncation to preserve prefix/suffix, got %q...%q", got.Output[:16], got.Output[len(got.Output)-16:])
	}
	wantThought := truncateUTF8Bytes(rawThought, maxHydrateItemTextBytes)
	if got.ThoughtText != wantThought || !utf8.ValidString(got.ThoughtText) {
		t.Fatalf("thoughtText bytes = %d (valid UTF-8=%v), want exact truncated %d-byte text", len(got.ThoughtText), utf8.ValidString(got.ThoughtText), len(wantThought))
	}
	if origItem.Output != rawOutput || origItem.ThoughtText != rawThought {
		t.Fatal("deliverSessionEvent mutated caller TurnItem in place")
	}
}

func TestTransientRetryErrorClearedOnCompletedTurnAndPreservedOnFailedTurn(t *testing.T) {
	svc, _, sess := newTurnStartWatchdogService(t, t.TempDir())
	svc.sched.schedMu.Lock()
	svc.sched.turnTrackBySess[sess.ID] = &activeTurnTracking{turnID: "turn-retry-ok"}
	svc.sched.schedMu.Unlock()

	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:      "error",
		SessionID: sess.ID,
		TurnID:    "turn-retry-ok",
		Error:     "Reconnecting... 1/5",
		WillRetry: true,
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sess.ID,
		TurnID:    "turn-retry-ok",
		Status:    "completed",
	})
	got, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session missing after completed turn")
	}
	if got.Status != "idle" || got.LastError != "" {
		t.Fatalf("expected clean idle session after retry recovery, got status=%q lastError=%q", got.Status, got.LastError)
	}

	svc.sched.schedMu.Lock()
	svc.sched.turnTrackBySess[sess.ID] = &activeTurnTracking{turnID: "turn-retry-fail"}
	svc.sched.schedMu.Unlock()
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:      "error",
		SessionID: sess.ID,
		TurnID:    "turn-retry-fail",
		Error:     "Reconnecting... 5/5",
		WillRetry: true,
	})
	svc.handleDriverSessionEvent(sess.ID, agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sess.ID,
		TurnID:    "turn-retry-fail",
		Status:    "failed",
	})
	gotFail, _, ok := svc.store.FindSession(sess.ID)
	if !ok {
		t.Fatal("session missing after failed turn")
	}
	if gotFail.Status != "error" || gotFail.LastError != "Reconnecting... 5/5" {
		t.Fatalf("expected failed turn to retain retry error, got status=%q lastError=%q", gotFail.Status, gotFail.LastError)
	}
}
