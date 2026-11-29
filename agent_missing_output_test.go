package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/ui/kit"
)

func TestAgentSettledTurnRendersAnswerBeforeTrailingCompactionOrEmptyThought(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("align-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Trailing Compaction", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Disclosures.TurnDurationMs = map[string]int64{
		"turn-1": 191_000,
		"turn-2": 12_000,
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Align spacing"},
		{ID: "th1", TurnID: "turn-1", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "Checking layout spacing"},
		{ID: "cmd1", TurnID: "turn-1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", DurationMs: 191_000},
		{ID: "ans1", TurnID: "turn-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Final answer before auto-compaction."},
		{ID: "cmp1", TurnID: "turn-1", Kind: "compaction", Completed: true, Status: "completed", DurationMs: 26_000},
		{ID: "u2", TurnID: "turn-2", Kind: "user", Completed: true, Status: "completed", Text: "Check empty trailing thought"},
		{ID: "th2", TurnID: "turn-2", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "Inspecting second turn"},
		{ID: "cmd2", TurnID: "turn-2", Kind: "command", Completed: true, Status: "completed", Command: "git status", DurationMs: 12_000},
		{ID: "ans2", TurnID: "turn-2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Second answer stays visible outside Worked for."},
		{ID: "th2-empty", TurnID: "turn-2", Kind: "thought", Completed: true, Status: "completed"},
	}
	for _, it := range sv.Items {
		sv.ItemByID[it.ID] = it
	}
	sv.ContentSeq++
	tt.Frame()

	for _, want := range []string{
		"Worked for 3m 11s",
		"Final answer before auto-compaction.",
		"Compacted context · 26s",
		"Worked for 12s",
		"Second answer stays visible outside Worked for.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected timeline text %q; texts=%v", want, tt.Texts())
		}
	}
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !hasCopy {
		t.Fatalf("expected Copy footer button on latest settled turn; texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected settled Codex timeline to rest with zero pending frames")
	}
}

func TestAgentSettledTurnPromotesTrailingCommentaryWhenFinalAnswerPhaseOmitted(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("codesandbox-releasetools", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "DeepSeek Phase Commentary", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Disclosures.TurnDurationMs = map[string]int64{
		"turn-std": 5_000,
		"turn-ds":  191_000,
	}

	// While activeTurnID == "turn-ds", the turn is still running so interim commentary
	// remains part of the active trace rather than a settled final answer.
	sv.Status = "running"
	sv.ActiveTurnID = "turn-ds"
	sv.Items = []*chat.AgentRenderItem{
		// Earlier standard turn that DOES emit final_answer: interim commentary must stay collapsed.
		{ID: "u-std", TurnID: "turn-std", Kind: "user", Completed: true, Status: "completed", Text: "检查上一轮"},
		{ID: "th-std", TurnID: "turn-std", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "分析中"},
		{ID: "cm-std", TurnID: "turn-std", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: "中间进度说明不应外露"},
		{ID: "cmd-std", TurnID: "turn-std", Kind: "command", Completed: true, Status: "completed", Command: "ls", DurationMs: 5_000},
		{ID: "ans-std", TurnID: "turn-std", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "标准轮次最终回复"},
		// Latest turn (DeepSeek / OpenAI-compatible adapter tagging its final reply as commentary):
		{ID: "u-ds", TurnID: "turn-ds", Kind: "user", Completed: true, Status: "completed", Text: "实现和设计不一致"},
		{ID: "th-ds", TurnID: "turn-ds", Kind: "thought", Completed: true, Status: "completed", ThoughtSummary: "对比截图差异"},
		{ID: "cmd-ds", TurnID: "turn-ds", Kind: "command", Completed: true, Status: "completed", Command: "git diff", DurationMs: 120_000},
		{ID: "fc-ds", TurnID: "turn-ds", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 71_000, Changes: []agentproto.FileChangeMeta{{Path: "list.go", Kind: "update"}}},
		{ID: "cm-ds", TurnID: "turn-ds", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: "已按设计统一列表间距与溢出截断逻辑。"},
	}
	for _, it := range sv.Items {
		sv.ItemByID[it.ID] = it
	}
	sv.ContentSeq++
	tt.Frame()

	activeSegs := chat.GroupAgentTurnSegments(sv.Items, sv.ActiveTurnID)
	for _, seg := range activeSegs {
		if seg.TurnID == "turn-ds" && seg.AnswerItem != nil {
			t.Fatalf("did not expect commentary promotion while turn-ds is still active")
		}
	}

	// Settle turn-ds without any final_answer item.
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	tt.Frame()

	if tt.HasText("中间进度说明不应外露") {
		t.Fatalf("interim commentary in a turn that has final_answer must stay collapsed; texts=%v", tt.Texts())
	}
	for _, want := range []string{
		"标准轮次最终回复",
		"实现和设计不一致",
		"工作了 3m 11s",
		"已按设计统一列表间距与溢出截断逻辑。",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected zh-Hans settled turn text %q; texts=%v", want, tt.Texts())
		}
	}
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !hasCopy {
		t.Fatalf("expected Copy footer button below promoted commentary answer; texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected settled zh-Hans timeline to rest with zero pending frames")
	}
}

func TestAgentTurnCompletedBackfillsMissedFinalAnswerItem(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("backfill-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Missed Stream Item", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-bf",
		Type:      "turn_started",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-bf",
		ItemID:    "u-bf",
		Type:      "item_completed",
		Item: &agentproto.TurnItem{
			ID:     "u-bf",
			Kind:   "user",
			Status: "completed",
			Text:   "Fix missing output",
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		TurnID:    "turn-bf",
		ItemID:    "cmd-bf",
		Type:      "item_completed",
		Item: &agentproto.TurnItem{
			ID:         "cmd-bf",
			Kind:       "command",
			Status:     "completed",
			Command:    "go vet ./...",
			DurationMs: 4_000,
		},
	})
	// Simulate missed item_started / agent_delta / item_completed for ans-bf,
	// with turn_completed carrying the authoritative TurnItems snapshot.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID:  sess.ID,
		TurnID:     "turn-bf",
		Type:       "turn_completed",
		Status:     "completed",
		DurationMs: 4_000,
		TurnItems: []agentproto.TurnItem{
			{ID: "u-bf", Kind: "user", Status: "completed", Text: "Fix missing output"},
			{ID: "th-bf", Kind: "thought", Status: "completed", ThoughtSummary: "Verified package types"},
			{ID: "cmd-bf", Kind: "command", Status: "completed", Command: "go vet ./...", DurationMs: 4_000},
			{ID: "ans-bf", Kind: "assistant", Phase: "final_answer", Status: "completed", Text: "Recovered final answer from turn_completed."},
		},
	})
	tt.Frame()

	if !tt.HasText("Worked for 4s") {
		t.Fatalf("expected settled Worked for 4s header; texts=%v", tt.Texts())
	}
	if !tt.HasText("Recovered final answer from turn_completed.") {
		t.Fatalf("expected backfilled final answer text; texts=%v", tt.Texts())
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	if len(sv.Items) != 4 || sv.Items[1].ID != "th-bf" || sv.Items[2].ID != "cmd-bf" || sv.Items[3].ID != "ans-bf" {
		t.Fatalf("unexpected chronological item order after backfill: %+v", sv.Items)
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestAgentDetachedSessionRehydratesCompletedTurnOnReselect(t *testing.T) {
	turn2Completed := false
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/list":
			thrA := mockThreadPayload("thr-a", h.repoDir)
			thrA["name"] = "Session A"
			thrB := mockThreadPayload("thr-b", h.repoDir)
			thrB["name"] = "Session B"
			b, _ := json.Marshal(map[string]any{"data": []any{thrA, thrB}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			var p struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			thr := mockThreadPayload(p.ThreadID, h.repoDir)
			if p.ThreadID == "thr-a" {
				turns := []any{
					map[string]any{
						"id":     "t1",
						"status": "completed",
						"items": []any{
							map[string]any{
								"type":    "userMessage",
								"id":      "u1",
								"content": []any{map[string]any{"type": "text", "text": "First prompt"}},
							},
							map[string]any{
								"type":  "agentMessage",
								"id":    "a1",
								"phase": "final_answer",
								"text":  "First turn answer.",
							},
						},
					},
				}
				if turn2Completed {
					turns = append(turns, map[string]any{
						"id":         "t2",
						"status":     "completed",
						"durationMs": 191000,
						"items": []any{
							map[string]any{
								"type":    "userMessage",
								"id":      "u2",
								"content": []any{map[string]any{"type": "text", "text": "Second prompt"}},
							},
							map[string]any{
								"type":    "reasoning",
								"id":      "th2",
								"summary": []string{"Checked implementation"},
							},
							map[string]any{
								"type":  "agentMessage",
								"id":    "a2",
								"phase": "final_answer",
								"text":  "Background completed answer after re-attach.",
							},
						},
					})
				}
				thr["turns"] = turns
			}
			b, _ := json.Marshal(map[string]any{"thread": thr})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("reselect-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.SyncExternalThreads(context.Background(), proj.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	var sessA, sessB agentproto.Session
	for _, s := range snap.Sessions {
		switch s.ActiveNativeThreadID() {
		case "thr-a":
			sessA = s
		case "thr-b":
			sessB = s
		}
	}
	if sessA.ID == "" || sessB.ID == "" {
		t.Fatalf("expected synced sessions thr-a and thr-b, got %+v", snap.Sessions)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()
	if !tt.HasText("First turn answer.") {
		t.Fatalf("expected Session A initial hydrate answer; texts=%v", tt.Texts())
	}

	// Simulate switching away from Session A when connected-style attachment tracking marks needsHydrate,
	// or disconnect/reconnect while Session A finishes Turn 2 in the background.
	a.chatCtrl().BindActivePaneToSession(sessB.ID)
	a.chatCtrl().OnAgentServerDisconnected()
	turn2Completed = true

	// Reselect Session A: localSvc / attach path must re-hydrate because sv.needsHydrate is true.
	a.chatCtrl().BindActivePaneToSession(sessA.ID)
	tt.Frame()
	if !tt.HasText("Background completed answer after re-attach.") {
		t.Fatalf("expected Session A to re-hydrate Turn 2 answer after reselection; texts=%v", tt.Texts())
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames at rest")
	}
}

func TestHydratePaginatedTurnsFetchesNewestTurnBeyond4000Items(t *testing.T) {
	const totalTurns = 42
	latestTurnID := fmt.Sprintf("turn-%02d", totalTurns)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/list":
			thr := mockThreadPayload("thr-long", h.repoDir)
			thr["name"] = "Long Thread"
			b, _ := json.Marshal(map[string]any{"data": []any{thr}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/read":
			thr := mockThreadPayload("thr-long", h.repoDir)
			thr["historyMode"] = "paginated"
			thr["turns"] = []any{}
			b, _ := json.Marshal(map[string]any{"thread": thr})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/turns/list":
			var in struct {
				SortDirection *string `json:"sortDirection"`
			}
			_ = json.Unmarshal(req.Params, &in)
			desc := in.SortDirection != nil && *in.SortDirection == "desc"
			turns := make([]any, 0, totalTurns)
			for idx := 1; idx <= totalTurns; idx++ {
				turnNum := idx
				if desc {
					turnNum = totalTurns - idx + 1
				}
				turns = append(turns, map[string]any{
					"id":         fmt.Sprintf("turn-%02d", turnNum),
					"status":     "completed",
					"itemsView":  "summary",
					"durationMs": 1000,
					"items":      []any{},
				})
			}
			b, _ := json.Marshal(map[string]any{"data": turns})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "thread/items/list":
			var p struct {
				TurnID *string `json:"turnId"`
				Cursor *string `json:"cursor"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.TurnID != nil && *p.TurnID != "" {
				tid := *p.TurnID
				ansText := "Historical answer"
				if tid == latestTurnID {
					ansText = "Newest turn answer beyond 4000 items."
				}
				b, _ := json.Marshal(map[string]any{
					"data": []any{
						map[string]any{
							"turnId": tid,
							"item": map[string]any{
								"type":    "userMessage",
								"id":      "u-" + tid,
								"content": []any{map[string]any{"type": "text", "text": "Prompt " + tid}},
							},
						},
						map[string]any{
							"turnId": tid,
							"item": map[string]any{
								"type":  "agentMessage",
								"id":    "a-" + tid,
								"phase": "final_answer",
								"text":  ansText,
							},
						},
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			}
			// Unfiltered ascending scan: 45 pages of 100 items across early turns (exceeding the 40-page cap).
			page := 0
			if p.Cursor != nil && *p.Cursor != "" {
				_, _ = fmt.Sscanf(*p.Cursor, "p-%d", &page)
			}
			turnOwner := fmt.Sprintf("turn-%02d", (page%20)+1)
			entries := make([]any, 0, 100)
			for j := 0; j < 100; j++ {
				entries = append(entries, map[string]any{
					"turnId": turnOwner,
					"item": map[string]any{
						"type":    "reasoning",
						"id":      fmt.Sprintf("hist-%d-%d", page, j),
						"summary": []string{"step"},
					},
				})
			}
			var nextCursor any
			if page+1 < 45 {
				nextCursor = fmt.Sprintf("p-%d", page+1)
			}
			b, _ := json.Marshal(map[string]any{
				"data":       entries,
				"nextCursor": nextCursor,
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})

	proj, _, err := h.svc.AddProject("long-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.SyncExternalThreads(context.Background(), proj.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Sessions) == 0 {
		t.Fatal("expected synced thr-long session")
	}
	sess := snap.Sessions[0]

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hyd, err := h.svc.HydrateSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession failed: %v", err)
	}
	if len(hyd.Turns) == 0 {
		t.Fatal("expected non-empty hydrated turns")
	}
	lastTurn := hyd.Turns[len(hyd.Turns)-1]
	if lastTurn.TurnID != latestTurnID {
		t.Fatalf("lastTurn.TurnID = %q, want %q", lastTurn.TurnID, latestTurnID)
	}
	foundAnswer := false
	for _, it := range lastTurn.Items {
		if it.Kind == "assistant" && it.Text == "Newest turn answer beyond 4000 items." {
			foundAnswer = true
			break
		}
	}
	if !foundAnswer {
		t.Fatalf("expected latest turn items to include final answer beyond 4000-item page cap, got %+v", lastTurn.Items)
	}
}
