package main

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
)

func TestAgentCompactionNoticeCenteredRunningAndCompleted(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.material = 1

	sessID := "sess-compact-ui"
	projID := "proj-compact-ui"
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: projID, Name: "demo", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{{ID: sessID, ProjectID: projID, Title: "Compaction UI", Status: "running"}},
		Revision: 1,
	})
	a.chatCtrl().BindActivePaneToSession(sessID)
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.ActiveTurnID = "turn-1"

	tt := newTester(t, a)
	tt.SetSize(1080, 760)
	a.setLanguage("zh-Hans")
	tx := a.msg()

	// 1. Pre-compaction context size arrives (242,300 tokens -> 242K).
	win := int64(258400)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sessID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			LastTurnTotalTokens: 242300,
			LastInputTokens:     241800,
			LastOutputTokens:    500,
			ModelContextWindow:  &win,
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "turn-1",
		ItemID:    "u-1",
		Status:    "user",
		Text:      "继续深度看看全部页面",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    "turn-1",
		ItemID:    "a-1",
		Status:    "assistant",
		Phase:     "final_answer",
		Text:      "已逐页验收完成。",
		Item: &agentproto.TurnItem{
			ID:     "a-1",
			Kind:   "assistant",
			Phase:  "final_answer",
			Text:   "已逐页验收完成。",
			Status: "completed",
		},
	})

	// 2. Context compaction starts: must show centered active notice, NOT past-tense "已压缩上下文".
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "turn-1",
		ItemID:    "cmp-1",
		Status:    "compaction",
		Item: &agentproto.TurnItem{
			ID:     "cmp-1",
			Kind:   "compaction",
			Status: "running",
		},
	})

	// Synthetic CompactStart acknowledgement (TurnID == "") must NOT prematurely complete turn-scoped item.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "compacted",
		SessionID: sessID,
		TurnID:    "",
		Status:    "completed",
	})

	tt.Frame()
	wantRunning := "正在压缩上下文… · 242K"
	runNode, ok := tt.Find(wantRunning)
	if !ok {
		t.Fatalf("expected active centered compaction notice %q, texts=%v", wantRunning, tt.Texts())
	}
	if tt.HasText(tx.AgentToolCompacted()) {
		t.Fatalf("did not expect completed label %q while compaction is still running", tx.AgentToolCompacted())
	}

	// Verify the running compaction notice is horizontally centered in the chat column (not left-aligned).
	ansNode, ok := tt.Find("已逐页验收完成。")
	if !ok {
		t.Fatalf("expected assistant reply node, texts=%v", tt.Texts())
	}
	if runNode.X <= ansNode.X+40 {
		t.Fatalf("expected compaction notice to be centered rather than left-aligned with assistant text: runX=%.1f ansX=%.1f", runNode.X, ansNode.X)
	}

	// 3. Post-compaction token usage (42.7K) arrives right before item_completed (26s).
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sessID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			LastTurnTotalTokens: 42700,
			LastInputTokens:     0,
			LastOutputTokens:    0,
			ModelContextWindow:  &win,
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  sessID,
		TurnID:     "turn-1",
		ItemID:     "cmp-1",
		Status:     "compaction",
		DurationMs: 26000,
		Item: &agentproto.TurnItem{
			ID:         "cmp-1",
			Kind:       "compaction",
			Status:     "completed",
			DurationMs: 26000,
		},
	})
	sv.ActiveTurnID = ""
	sv.Status = "idle"
	sv.ContentSeq++

	tt.Frame()
	wantDone := "已压缩上下文 · 242K → 42.7K · 26s"
	doneNode, ok := tt.Find(wantDone)
	if !ok {
		t.Fatalf("expected completed compaction system notice %q, texts=%v", wantDone, tt.Texts())
	}
	// Check horizontal centering: notice should sit well inward from the left-aligned assistant column.
	if doneNode.X <= ansNode.X+40 {
		t.Fatalf("expected completed compaction notice to be centered: doneX=%.1f ansX=%.1f", doneNode.X, ansNode.X)
	}

	// Also verify English locale formatting.
	a.setLanguage("en")
	tt.Frame()
	wantDoneEN := "Compacted context · 242K → 42.7K · 26s"
	doneEN, ok := tt.Find(wantDoneEN)
	if !ok {
		t.Fatalf("expected English completed compaction notice %q, texts=%v", wantDoneEN, tt.Texts())
	}
	if math.Abs(float64((doneNode.X+doneNode.W/2)-(doneEN.X+doneEN.W/2))) > 8 {
		t.Fatalf("expected zh-Hans and en notices to share the same midline center: zhCenter=%.1f enCenter=%.1f",
			doneNode.X+doneNode.W/2, doneEN.X+doneEN.W/2)
	}
}

func TestAgentCompactionDismissesStalePrompt(t *testing.T) {
	a := newApp()
	gw := newFakeGateway("host:compaction")
	gw.Handle("agent.session.compact", func(context.Context, string, json.RawMessage) (any, error) {
		return nil, nil
	})
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "en"

	const model = "claude-sonnet-4-6"
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed: true,
		Probed:    true,
		Models:    []agentproto.ModelOption{{ID: model}},
	})
	project := agentproto.Project{ID: "proj-stale-compact", Name: "demo", RootPath: t.TempDir()}
	sess := agentproto.Session{
		ID: "sess-stale-compact", ProjectID: project.ID, Title: "Stale compaction", Status: "idle",
		UpdatedAt:     time.Now().Add(-2 * time.Hour).UnixMilli(),
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineClaude, model, "", ""),
	}
	ctrl := a.chatCtrl()
	ctrl.ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{project}, Sessions: []agentproto.Session{sess}, Revision: 1})
	ctrl.State.EnsureSessionView(sess.ID).Hydration.Hydrated = true
	ctrl.BindActivePaneToSession(sess.ID)
	emit := func(ev agentproto.SessionEvent) {
		ev.SessionID = sess.ID
		ctrl.ApplyAgentSessionEvent(ev)
	}
	updateTokens := func(current, lastInput int64) {
		emit(agentproto.SessionEvent{Type: "token_usage_updated", TokenUsage: &agentproto.TokenUsageSnapshot{
			InputTokens: 53_700_000, LastTurnTotalTokens: current, LastInputTokens: lastInput,
		}})
	}
	updateTokens(204_000, 203_000)

	tt := newTester(t, a)
	tx := a.msg()
	assertPrompt := func(stage string, visible bool) {
		t.Helper()
		tt.Frame()
		if got := tt.HasText(tx.ClaudeBannerCompactAction()); got != visible {
			t.Fatalf("%s: stale compaction prompt visible = %v, want %v; texts=%v", stage, got, visible, tt.Texts())
		}
	}
	assertPrompt("stale large context", true)

	emit(agentproto.SessionEvent{
		Type: "item_started", TurnID: "auto-turn", ItemID: "auto-compact", Status: "running",
		Item: &agentproto.TurnItem{ID: "auto-compact", Kind: "compaction", Status: "running"},
	})
	assertPrompt("automatic compaction started", false)
	emit(agentproto.SessionEvent{
		Type: "item_completed", TurnID: "auto-turn", ItemID: "auto-compact", Status: "completed",
		Item: &agentproto.TurnItem{ID: "auto-compact", Kind: "compaction", Status: "completed", CompactedFromTokens: 204_000, CompactedToTokens: 21_700},
	})
	assertPrompt("automatic compaction completed before token update", false)
	updateTokens(21_700, 0)

	emit(agentproto.SessionEvent{Type: "item_completed", TurnID: "next-turn", ItemID: "next-prompt", Status: "user", Text: "Continue"})
	assertPrompt("small context with large cumulative usage", false)
	updateTokens(210_000, 0)
	assertPrompt("new turn with stale large context", true)

	click(t, tt, tx.AgentComposerPlaceholder())
	tt.Type("/compact")
	tt.Key(0, ui.KeyEnter)
	if got := gw.CallCount("agent.session.compact"); got != 1 {
		t.Fatalf("/compact sent %d compaction requests, want 1; texts=%v", got, tt.Texts())
	}
	assertPrompt("manual compaction requested before provider events", false)

	ctrl.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session:    sess,
		TokenUsage: &agentproto.TokenUsageSnapshot{LastTurnTotalTokens: 210_000, LastInputTokens: 210_000},
		Turns: []agentproto.HydrateTurn{{TurnID: "manual-turn", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "manual-prompt", Kind: "user", Text: "/compact"},
		}}},
	}, true, false)
	assertPrompt("reopened session with a recorded compact command", false)
}

func TestGroupAgentTurnSegmentsPreservesCommentaryPromotionBeforeCompaction(t *testing.T) {
	items := []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "verify pages"},
		{ID: "th1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", ThoughtText: "checking layout"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "All pages verified."},
		{
			ID:         "c1",
			TurnID:     "t1",
			Kind:       "compaction",
			Completed:  true,
			Status:     "completed",
			DurationMs: 26000,
			DetailMeta: chat.AgentRenderDetailMeta{
				CompactedFromTokens: 240000,
				CompactedToTokens:   40000,
			},
		},
	}
	segs := chat.GroupAgentTurnSegments(items, "")
	if len(segs) != 3 {
		t.Fatalf("len(segs) = %d, want 3 (user, reply, compaction)", len(segs))
	}
	if segs[1].AnswerItem == nil || segs[1].AnswerItem.ID != "a1" {
		t.Fatalf("expected commentary reply before trailing compaction to promote to answerItem, got %+v", segs[1].AnswerItem)
	}
	if segs[2].CompactionItem == nil || segs[2].CompactionItem.ID != "c1" {
		t.Fatalf("expected trailing compaction segment c1, got %+v", segs[2].CompactionItem)
	}
}

func TestAgentCompactionFailedAndInterruptedNotices(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.material = 1

	sessID := "sess-compact-abort-ui"
	projID := "proj-compact-abort-ui"
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: projID, Name: "demo", RootPath: t.TempDir()}},
		Sessions: []agentproto.Session{{ID: sessID, ProjectID: projID, Title: "Compaction Abort UI", Status: "running"}},
		Revision: 1,
	})
	a.chatCtrl().BindActivePaneToSession(sessID)
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true

	tt := newTester(t, a)
	tt.SetSize(1080, 760)
	a.setLanguage("zh-Hans")
	tx := a.msg()

	win := int64(258400)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "token_usage_updated",
		SessionID: sessID,
		TokenUsage: &agentproto.TokenUsageSnapshot{
			LastTurnTotalTokens: 242300,
			LastInputTokens:     241800,
			LastOutputTokens:    500,
			ModelContextWindow:  &win,
		},
	})

	// 1. Manual compaction enqueue event sets sv.IsCompacting() == true before item_started arrives.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "compacted",
		SessionID: sessID,
		Status:    "running",
	})
	if !sv.IsCompacting() || !sv.Compacting {
		t.Fatalf("expected sv.IsCompacting() == true after running compacted enqueue event")
	}

	// 2. Compaction turn starts and fails WITHOUT item_completed; turn_completed(failed) must settle as failed, not completed!
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sessID,
		TurnID:    "turn-fail-1",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "turn-fail-1",
		ItemID:    "cmp-fail-1",
		Status:    "compaction",
		Item: &agentproto.TurnItem{
			ID:     "cmp-fail-1",
			Kind:   "compaction",
			Status: "running",
		},
	})
	if !sv.IsCompacting() || sv.Compacting {
		t.Fatalf("expected inline running compaction item to take over from sv.Compacting flag (isCompacting=%v compacting=%v)", sv.IsCompacting(), sv.Compacting)
	}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sessID,
		TurnID:    "turn-fail-1",
		Status:    "failed",
		Error:     "context compaction upstream error",
	})
	if sv.IsCompacting() {
		t.Fatalf("expected sv.IsCompacting() == false after failed compaction turn_completed")
	}

	// 3. Interrupted compaction turn also renders stopped state cleanly.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sessID,
		TurnID:    "turn-stop-1",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    "turn-stop-1",
		ItemID:    "cmp-stop-1",
		Status:    "compaction",
		Item: &agentproto.TurnItem{
			ID:                  "cmp-stop-1",
			Kind:                "compaction",
			Status:              "running",
			CompactedFromTokens: 242300,
		},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: sessID,
		TurnID:    "turn-stop-1",
		Status:    "interrupted",
	})

	tt.Frame()
	if !tt.HasText("压缩上下文失败 · 242K") {
		t.Fatalf("expected failed compaction notice %q, texts=%v", "压缩上下文失败 · 242K", tt.Texts())
	}
	if !tt.HasText("已停止压缩上下文 · 242K") {
		t.Fatalf("expected interrupted compaction notice %q, texts=%v", "已停止压缩上下文 · 242K", tt.Texts())
	}
	if tt.HasText(tx.AgentToolCompacted()) {
		t.Fatalf("did not expect completed label %q for failed/interrupted compactions, texts=%v", tx.AgentToolCompacted(), tt.Texts())
	}

	a.setLanguage("en")
	tt.Frame()
	if !tt.HasText("Context compaction failed · 242K") {
		t.Fatalf("expected English failed compaction notice, texts=%v", tt.Texts())
	}
	if !tt.HasText("Context compaction stopped · 242K") {
		t.Fatalf("expected English interrupted compaction notice, texts=%v", tt.Texts())
	}
}
