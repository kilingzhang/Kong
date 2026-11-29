package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func saveNotificationTestPNG(t *testing.T, dir, name string, tt *testpreview.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSubagentNotificationTimelineAndClick(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("NotifyUIProj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "示例应用通知接入与保存流程梳理", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()

	subPopo, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-1",
		ThreadID:        "th-sync",
		SubagentID:      "codex:th-sync",
		Title:           "Sync Reliability2",
		Origin:          agentproto.SubagentOriginProviderNative,
		Model:           "gpt-5.4-mini",
		ReasoningEffort: "low",
		Status:          agentproto.SubagentStatusCompleted,
		Prompt:          "确认迁移完成后示例应用是否还能补齐离线期间的通知记录。",
		Result:          "结论 不能。迁移全部完成后，当前示例应用无法补齐离线中断、程序重启、保存失败期间的通知。",
		StartedAtMs:     now - 165000,
		CompletedAtMs:   now - 14000,
	})
	if err != nil {
		t.Fatal(err)
	}
	subAudit, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-1",
		ThreadID:        "th-audit",
		SubagentID:      "codex:th-audit",
		AgentPath:       "/root/audit_check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Model:           "gpt-5.4",
		ReasoningEffort: "medium",
		Status:          agentproto.SubagentStatusFailed,
		Result:          "Upstream gateway timed out while verifying historical backfill endpoints.",
		StartedAtMs:     now - 40000,
		CompletedAtMs:   now - 8000,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{
			ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed",
			SentAtMs: now - 180000,
			Text:     "整理示例应用通知接入的迁移影响范围和建议顺序。",
		},
		{
			ID: "a1", TurnID: "turn-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			SentAtMs: now - 170000,
			Text:     "当前 OpenSpec 里的 D5、D10、D11 还需要等异步子代理复核完再最终落盘。",
		},
		{
			ID: "n-sync", TurnID: "turn-wake-1", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceSubagentWake,
			Completed: true, Status: agentproto.SubagentStatusCompleted,
			StartedAtMs: now - 14000, CompletedAtMs: now - 14000,
			Text: "结论 不能。迁移全部完成后，当前示例应用无法补齐离线中断、程序重启、保存失败期间的通知。",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:th-sync", SessionID: subPopo.ID, ThreadID: "th-sync",
				Title: "Sync Reliability2", Origin: agentproto.SubagentOriginProviderNative,
				Model: "gpt-5.4-mini", ReasoningEffort: "low",
				Status:      agentproto.SubagentStatusCompleted,
				Result:      "结论 不能。迁移全部完成后，当前示例应用无法补齐离线中断、程序重启、保存失败期间的通知。",
				StartedAtMs: now - 165000, CompletedAtMs: now - 14000,
			}},
		},
		{
			ID: "cmd-wake", TurnID: "turn-wake-1", Kind: "command", Completed: true, Status: "completed",
			Command: "grep -rn 'at-most-once' docs/openspec", DurationMs: 420,
		},
		{
			ID: "a-wake", TurnID: "turn-wake-1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			SentAtMs: now - 10000,
			Text:     "子代理结论和现有证据一致：示例通知通道没有 ACK、NACK 和重投，当前只能按 **at-most-once** 处理。方案已经按这个事实改完。",
		},
		{
			ID: "n-audit", TurnID: "turn-wake-2", Kind: agentproto.TurnItemKindNotification, Source: agentproto.TurnItemSourceSubagentWake,
			Completed: true, Status: agentproto.SubagentStatusFailed,
			StartedAtMs: now - 8000, CompletedAtMs: now - 8000,
			Text: "Upstream gateway timed out while verifying historical backfill endpoints.",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "codex:th-audit", SessionID: subAudit.ID, ThreadID: "th-audit",
				AgentPath: "/root/audit_check", Title: "Audit Check", Origin: agentproto.SubagentOriginProviderNative,
				Model: "gpt-5.4", ReasoningEffort: "medium",
				Status:      agentproto.SubagentStatusFailed,
				Result:      "Upstream gateway timed out while verifying historical backfill endpoints.",
				StartedAtMs: now - 40000, CompletedAtMs: now - 8000,
			}},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	subPopoView := a.chatCtrl().State.EnsureSessionView(subPopo.ID)
	subPopoView.Hydration.Hydrated = true
	subPopoView.Status = "idle"
	subPopoView.Items = []*chat.AgentRenderItem{
		{ID: "sp-u1", TurnID: "t-sp", Kind: "user", Completed: true, Status: "completed", Text: "确认迁移完成后示例应用是否还能补齐离线期间的通知记录。"},
		{ID: "sp-a1", TurnID: "t-sp", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "结论 不能。迁移全部完成后，当前示例应用无法补齐离线中断、程序重启、保存失败期间的通知。"},
	}
	for _, it := range subPopoView.Items {
		subPopoView.IndexRenderItem(it)
	}
	subPopoView.ContentSeq++

	// Notification turns must not count as real user turns in turn metadata or rollback preview.
	if chat.AgentTurnHasRealUser(sv, "turn-wake-1") || chat.AgentTurnHasRealUser(sv, "turn-wake-2") {
		t.Fatal("notification wake turns must not be treated as real user turns")
	}
	if !chat.AgentTurnHasRealUser(sv, "turn-1") {
		t.Fatal("expected turn-1 to count as a real user turn")
	}
	parentBlkID := ""
	tt := testpreview.NewTester(t, a.view, 1360, 860)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	parentBlkID = a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.chatCtrl().AgentOpenRollbackConfirm(parentBlkID, sv, sv.Items[0])
	if got := a.chatCtrl().State.MediaModals.RollbackConfirm.TurnCount; got != 1 {
		t.Fatalf("expected rollback turnCount=1 ignoring notification wakes, got %d", got)
	}
	a.chatCtrl().State.MediaModals.RollbackConfirm.Open = false
	tt.Frame()

	renderDir := os.Getenv("KONG_RENDER_DIR")
	saveNotificationTestPNG(t, renderDir, "subagent-notif-01-light.png", tt)

	// Verify neither wrapper text nor right-aligned user bubble exists for the wake notification.
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "completed while idle") {
			t.Fatalf("wake wrapper leaked into UI: %q", txt)
		}
	}

	popoLoc, ok := tt.Find("Sync Reliability2 · 已完成")
	if !ok {
		t.Fatalf("expected clickable Sync Reliability2 notification row, texts=%v", tt.Texts())
	}
	auditLoc, okAudit := tt.Find("Audit Check · 已失败")
	if !okAudit {
		t.Fatalf("expected clickable Audit Check failed notification row, texts=%v", tt.Texts())
	}
	if userLoc, okU := tt.Find("整理示例应用通知接入的迁移影响范围和建议顺序。"); okU {
		if popoLoc.X >= userLoc.X {
			t.Fatalf("expected notification row left-aligned relative to user bubble, notif=%+v user=%+v", popoLoc, userLoc)
		}
	}
	if auditLoc.Y <= popoLoc.Y {
		t.Fatalf("expected second notification below first, popo=%+v audit=%+v", popoLoc, auditLoc)
	}

	// Render dark theme snapshot as well.
	tt.SetDark(true)
	tt.Frame()
	saveNotificationTestPNG(t, renderDir, "subagent-notif-02-dark.png", tt)

	// Restore light theme and click notification row to verify companion pane opens subPopo.
	tt.SetDark(false)
	tt.Frame()
	tt.ClickAt(popoLoc.X+popoLoc.W/2, popoLoc.Y+popoLoc.H/2)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	saveNotificationTestPNG(t, renderDir, "subagent-notif-03-clicked-split.png", tt)

	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	compBlkID := a.companion().FindCompanionSplitInWindow(win.ID, parentBlkID, parent.ID)
	compBlk := a.wsCtrl().EnsureLayout().Blocks[compBlkID]
	if compBlk == nil || compBlk.SessionID != subPopo.ID {
		t.Fatalf("expected clicking notification row to open subSync companion pane (%q), got %+v", subPopo.ID, compBlk)
	}
}
