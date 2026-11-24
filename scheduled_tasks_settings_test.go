package main

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
)

func TestScheduledTasksSettingsFlowAndDeliveries(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := t.TempDir()

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		WebhookBaseURLFunc: func() string {
			return "https://kong.example.test"
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	proj, snap, err := svc.AddProject("DemoRepo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	_, snap, err = svc.CreateSession(proj.ID, "Digest Thread", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.agent.localSvc = svc
	a.recordLocalAgentIndex(snap)

	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	click(t, tt, "Scheduled tasks")
	if !tt.HasText("No scheduled tasks") {
		t.Fatal("expected empty state on Scheduled tasks page")
	}

	// 1. Open New task dialog and create a fixed-time task.
	click(t, tt, "New task")
	if !tt.HasText("Create task") {
		t.Fatal("expected editor dialog to open")
	}

	// Fill name and prompt via bound draft fields, scroll to schedule section, toggle Saturday on, submit via button.
	a.settings.schedTasks.draft.title = "Morning PR Audit"
	a.settings.schedTasks.draft.prompt = "Summarize open pull requests and CI failures."
	a.settings.schedTasks.editorScroll.Y = 300
	tt.Frame()
	click(t, tt, "Sa")
	if !a.settings.schedTasks.draft.weekdays[6] {
		t.Fatal("expected Saturday toggle to enable day 6")
	}
	click(t, tt, "Create task")
	tt.Frame()

	if a.settings.schedTasks.editorOpen {
		t.Fatalf("expected editor dialog to close after create, err=%q", a.settings.schedTasks.editorErr)
	}
	if !tt.HasText("Morning PR Audit") {
		t.Fatal("expected created task to appear in list")
	}
	if !tt.HasText("09:00") {
		t.Fatal("expected formatted schedule time in task row")
	}

	// 2. Toggle task disabled -> Paused.
	click(t, tt, "Enable Morning PR Audit")
	tt.Frame()
	if !tt.HasText("Paused") {
		t.Fatal("expected task status to switch to Paused after toggle")
	}

	// 3. Create a webhook task and trigger a delivery so we can inspect Deliveries dialog.
	whTask, err := svc.UpsertScheduledTask(context.Background(), agentsvc.ScheduledTaskUpsertInput{
		Title:      "Sentry Alerts",
		Prompt:     "Triage {{body.event}}",
		Enabled:    true,
		ProjectID:  proj.ID,
		ThreadMode: agentsvc.ScheduledThreadModeNewThread,
		Schedule: agentsvc.ScheduledTaskUpsertSchedule{
			Type: agentsvc.ScheduleTypeWebhook,
			Filters: []agentsvc.ScheduledTaskWebhookFilter{
				{Path: "body.env", Op: agentsvc.WebhookFilterOpEquals, Value: "prod"},
			},
			HasFilters: true,
		},
		WorkspaceStrategy: agentsvc.ScheduledTaskWorkspaceStrategy{Type: agentsvc.ScheduledWorkspaceRoot},
	})
	if err != nil {
		t.Fatalf("Upsert webhook task: %v", err)
	}
	// Extract token and deliver a filtered webhook request (synchronous, no external provider process).
	parts := splitSlash(whTask.Webhook.Path)
	token := parts[len(parts)-1]
	_, _ = svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(`{"env":"staging","event":"panic"}`),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "POST",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"content-type": "application/json"},
			BodyText: `{"env":"staging","event":"panic"}`,
		},
	})

	a.refreshAllScheduledTasksAsync()
	tt.Frame()
	if !tt.HasText("Sentry Alerts") || !tt.HasText("Listening") {
		t.Fatal("expected webhook task row with Listening state")
	}

	// Open Deliveries dialog and drill into the filtered delivery.
	click(t, tt, "Deliveries")
	tt.Frame()
	if !tt.HasText("Deliveries · Sentry Alerts") || !tt.HasText("Filtered") {
		t.Fatal("expected Deliveries dialog listing the Filtered delivery")
	}
	if len(a.settings.schedTasks.deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(a.settings.schedTasks.deliveries))
	}
	click(t, tt, a.settings.schedTasks.deliveries[0].ID)
	tt.Frame()
	if !tt.HasText(`{"env":"staging","event":"panic"}`) {
		t.Fatal("expected delivery detail view to show request body")
	}
	click(t, tt, "Done")
	tt.Frame()
	if a.settings.schedTasks.deliveriesOpen {
		t.Fatal("expected Deliveries dialog to close on Done")
	}

	// Render visual PNG snapshots if requested via KONG_RENDER_DIR.
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		savePNG := func(name string) {
			if f, err := os.Create(filepath.Join(renderDir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		savePNG("scheduled-tasks-list-en.png")

		a.openEditScheduledTaskEditor(localServerID, whTask)
		tt.Frame()
		savePNG("scheduled-tasks-editor-webhook-en.png")

		a.settings.schedTasks.editorScroll.Y = 360
		tt.Frame()
		savePNG("scheduled-tasks-editor-webhook-scrolled-en.png")

		a.settings.schedTasks.editorOpen = false
		a.openScheduledTaskDeliveries(localServerID, whTask)
		tt.Frame()
		if len(a.settings.schedTasks.deliveries) > 0 {
			click(t, tt, a.settings.schedTasks.deliveries[0].ID)
			tt.Frame()
		}
		savePNG("scheduled-tasks-delivery-detail-en.png")
		a.settings.schedTasks.deliveriesOpen = false

		a.prefs.Interface.Language = "zh-Hans"
		tt.Frame()
		savePNG("scheduled-tasks-list-zh.png")
		a.prefs.Interface.Language = "en"
		tt.Frame()
	}

	// 4. Switch language live to Chinese and verify labels update immediately.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("定时任务") || !tt.HasText("新建任务") || !tt.HasText("监听中") {
		t.Fatal("expected Chinese UI labels after live language switch")
	}

	// 5. Delete Morning PR Audit through confirmation dialog.
	a.prefs.Interface.Language = "en"
	tt.Frame()
	a.settings.schedTasks.deleteServerID = localServerID
	for _, task := range a.scheduledTasksStateForServer(localServerID).tasks {
		if task.Title == "Morning PR Audit" {
			a.settings.schedTasks.deleteTaskID = task.ID
			break
		}
	}
	a.settings.schedTasks.deleteTitle = "Morning PR Audit"
	a.settings.schedTasks.deleteOpen = true
	tt.Frame()
	if !tt.HasText(`Delete "Morning PR Audit"?`) {
		t.Fatal("expected delete confirmation dialog")
	}
	click(t, tt, "Delete")
	tt.Frame()
	if tt.HasText("Morning PR Audit") {
		t.Fatal("expected Morning PR Audit to be removed after confirmation")
	}

	// Keep unused imports clean in case of future extensions.
	_ = ui.KeyEscape
	_ = time.Second
}

func TestSidebarScheduledDrawerPlacementAndToggle(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt := env.a, env.tt
	m := a.msg()

	nowMs := tt.Now().UnixMilli()
	oldMs := tt.Now().Add(-36 * time.Hour).UnixMilli()

	olderSess, _, err := env.svc.CreateSession(env.proj1.ID, "两天前的普通会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	settledSess, _, err := env.svc.CreateSession(env.proj2.ID, "已完结会话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	schedIdle, _, err := env.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID:       env.proj1.ID,
		Title:           "每日 PR 巡检",
		ScheduledTaskID: "stask-pr",
	})
	if err != nil {
		t.Fatal(err)
	}
	schedRun, snap, err := env.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID:       env.proj1.ID,
		Title:           "告警 Webhook 处理",
		ScheduledTaskID: "stask-alert",
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := range snap.Sessions {
		s := &snap.Sessions[i]
		switch s.ID {
		case env.s1.ID:
			s.UpdatedAt = nowMs
			s.CreatedAt = nowMs
		case env.s2.ID:
			s.Status = "running"
			s.UpdatedAt = nowMs
		case olderSess.ID:
			s.UpdatedAt = oldMs
			s.CreatedAt = oldMs
		case settledSess.ID:
			s.SettledAt = &oldMs
			s.UpdatedAt = oldMs
		case schedIdle.ID:
			s.UpdatedAt = nowMs - 60_000
			s.CreatedAt = nowMs - 60_000
		case schedRun.ID:
			s.Status = "running"
			s.UpdatedAt = nowMs
			s.CreatedAt = nowMs
		}
	}
	a.recordLocalAgentIndex(snap)
	tt.Frame()

	// Verify bucket classification: both scheduled sessions go into scheduled, not recents/working/older.
	working, _, recents, scheduled, settled, anyRunning := a.agentSidebarShelfBucketsFull()
	if !anyRunning {
		t.Fatal("expected anyRunning=true")
	}
	if len(scheduled) != 2 {
		t.Fatalf("expected 2 scheduled sessions, got %d", len(scheduled))
	}
	if scheduled[0].ID != schedRun.ID {
		t.Fatalf("expected running scheduled session sorted first, got %q", scheduled[0].ID)
	}
	for _, s := range working {
		if s.ID == schedRun.ID || s.ID == schedIdle.ID {
			t.Fatalf("scheduled session %q must not appear in Working bucket", s.ID)
		}
	}
	for _, s := range recents {
		if s.ID == schedRun.ID || s.ID == schedIdle.ID {
			t.Fatalf("scheduled session %q must not appear in Recents bucket", s.ID)
		}
	}
	if len(settled) != 1 || settled[0].ID != settledSess.ID {
		t.Fatalf("unexpected settled bucket: %+v", settled)
	}

	// Verify drawer vertical order: 运行中 < 调度 < 超过 24h < 已完结.
	workHdr, okW := findSidebarButton(tt, m.SidebarWorkingShelf())
	schedHdr, okSc := findSidebarButton(tt, m.SidebarScheduledShelf())
	olderHdr, okO := findSidebarButton(tt, m.SidebarOlderShelf())
	settledHdr, okSe := findSidebarButton(tt, m.SidebarSettledShelf())
	if !okW || !okSc || !okO || !okSe {
		t.Fatalf("expected all 4 drawers visible (working=%v scheduled=%v older=%v settled=%v)", okW, okSc, okO, okSe)
	}
	if !(workHdr.Y < schedHdr.Y && schedHdr.Y < olderHdr.Y && olderHdr.Y < settledHdr.Y) {
		t.Fatalf("expected drawer order Working < Scheduled < Older < Settled, got Y=%.1f, %.1f, %.1f, %.1f",
			workHdr.Y, schedHdr.Y, olderHdr.Y, settledHdr.Y)
	}

	// Expand 调度 drawer and verify both scheduled sessions render inside.
	click(t, tt, m.SidebarScheduledShelf())
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("每日 PR 巡检") || !tt.HasText("告警 Webhook 处理") {
		t.Fatal("expected both scheduled sessions visible after expanding 调度 drawer")
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		if f, err := os.Create(filepath.Join(renderDir, "sidebar-scheduled-drawer-zh.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	// Once a scheduled session is settled (e.g. after 24h auto-settle), it moves into 已完结.
	settledAt := nowMs
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == schedIdle.ID {
			snap.Sessions[i].SettledAt = &settledAt
		}
	}
	a.recordLocalAgentIndex(snap)
	tt.Frame()
	_, _, _, scheduledAfter, settledAfter, _ := a.agentSidebarShelfBucketsFull()
	if len(scheduledAfter) != 1 || scheduledAfter[0].ID != schedRun.ID {
		t.Fatalf("expected only running scheduled session left in 调度, got %d", len(scheduledAfter))
	}
	if len(settledAfter) != 2 {
		t.Fatalf("expected settled count 2 after scheduled session auto-settled, got %d", len(settledAfter))
	}
}

func TestScheduledTaskThreadDetailsTimelineQueueAndMCPAlignment(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "zh-Hans")
	a, tt := env.a, env.tt
	tx := a.msg()

	// 1. Bind a scheduled task to env.s1 and verify Thread Details Automations section renders it.
	boundTask, err := env.svc.UpsertScheduledTask(context.Background(), agentsvc.ScheduledTaskUpsertInput{
		Title:             "每小时依赖巡检",
		Prompt:            "检查依赖漏洞并输出简洁报告\n第二行详细说明",
		Enabled:           true,
		ProjectID:         env.proj1.ID,
		SessionID:         env.s1.ID,
		ThreadMode:        agentsvc.ScheduledThreadModeFreshSession,
		Schedule:          agentsvc.ScheduledTaskUpsertSchedule{Type: agentsvc.ScheduleTypeInterval, EveryMs: 3600_000},
		WorkspaceStrategy: agentsvc.ScheduledTaskWorkspaceStrategy{Type: agentsvc.ScheduledWorkspaceRoot},
	})
	if err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}
	a.refreshAllScheduledTasksAsync()

	// 2. Verify all 5 scheduled-task MCP tool labels format cleanly in Chinese.
	for _, tc := range []struct {
		tool string
		want string
	}{
		{"schedule_task", tx.SchedTaskMcpScheduleDone()},
		{"mcp__kong-ctrlmcp__update_scheduled_task", tx.SchedTaskMcpUpdateDone()},
		{"kong-ctrlmcp:list_scheduled_tasks", tx.SchedTaskMcpListDone()},
		{"delete_scheduled_task", tx.SchedTaskMcpDeleteDone()},
		{"run_scheduled_task_now", tx.SchedTaskMcpRunDone()},
	} {
		got, ok := scheduledTaskMCPToolLabel(tx, tc.tool, false)
		if !ok || got != tc.want {
			t.Fatalf("scheduledTaskMCPToolLabel(%q) = (%q, %v), want (%q, true)", tc.tool, got, ok, tc.want)
		}
	}

	// 3. Populate timeline with a fresh-context scheduled prompt + MCP tool step + queued fresh-context turn.
	if a.agent.sessions == nil {
		a.agent.sessions = make(map[string]*agentSessionView)
	}
	sv := a.agent.sessions[env.s1.ID]
	if sv == nil {
		sv = &agentSessionView{}
		a.agent.sessions[env.s1.ID] = sv
	}
	sv.hydrated = true
	sv.status = "running"
	sv.items = []*agentRenderItem{
		{
			ID:                 "u-sched-1",
			uiKey:              "u-sched-1",
			TurnID:             "turn-sched-1",
			Kind:               "user",
			Text:               "检查依赖漏洞并输出简洁报告\n第二行详细说明",
			Status:             "completed",
			Completed:          true,
			ScheduledTaskID:    boundTask.ID,
			ScheduledTaskTitle: boundTask.Title,
			FreshContext:       true,
		},
		{
			ID:         "mcp-sched-1",
			uiKey:      "mcp-sched-1",
			TurnID:     "turn-sched-1",
			Kind:       "mcp_tool",
			ToolServer: "kong-ctrlmcp",
			ToolName:   "update_scheduled_task",
			Status:     "completed",
			Completed:  true,
		},
	}
	sv.queuedTurns = []agentsvc.QueuedTurn{
		{
			ID:              "qt-sched-1",
			Prompt:          "下一轮巡检提示词",
			ScheduledTaskID: boundTask.ID,
			FreshContext:    true,
		},
	}
	a.prefs.Interface.ThreadDetailsOpen = true
	tt.SetSize(1360, 760)
	tt.Frame()

	// Verify FreshSessionRow divider, collapsed Scheduled Prompt Card, queued badges, and Thread Details Automations.
	if !tt.HasText(tx.SchedTaskThreadFreshDivider()) {
		t.Fatalf("expected fresh session divider %q in timeline", tx.SchedTaskThreadFreshDivider())
	}
	if !tt.HasText(tx.SchedTaskPromptBadge()) {
		t.Fatalf("expected scheduled prompt badge %q in timeline", tx.SchedTaskPromptBadge())
	}
	if !tt.HasText(tx.SchedTaskFreshContextBadge()) {
		t.Fatalf("expected fresh context badge %q in queued turns deck", tx.SchedTaskFreshContextBadge())
	}
	if !tt.HasText(tx.TdItemAutomations()) {
		t.Fatalf("expected Thread Details Automations section %q visible", tx.TdItemAutomations())
	}
	if !tt.HasText("每小时依赖巡检") {
		t.Fatal("expected bound scheduled task title visible in Thread Details & timeline")
	}

	// Expand the folded scheduled prompt card and verify full body becomes visible.
	if sv.schedPromptExpanded["u-sched-1"] {
		t.Fatal("expected scheduled prompt card folded by default")
	}
	click(t, tt, "每小时依赖巡检")
	tt.Frame()
	if !sv.schedPromptExpanded["u-sched-1"] {
		t.Fatal("expected clicking scheduled prompt card header to expand it")
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		if f, err := os.Create(filepath.Join(renderDir, "timeline-scheduled-fresh-zh.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	// Toggle the bound task's switch directly inside Thread Details -> Automations.
	click(t, tt, tx.SchedTaskEnableLabelFmt("每小时依赖巡检"))
	tt.Frame()
	if !tt.HasText(tx.SchedTaskStatusPaused()) {
		t.Fatal("expected toggling Thread Details automation switch to pause the bound scheduled task")
	}

	// 4. Verify Command Palette exposes "打开定时任务".
	a.agent.paletteOpen = true
	a.agent.palettePreferCommands = true
	tt.Frame()
	if !tt.HasText(tx.PaletteCmdScheduledTasks()) {
		t.Fatalf("expected Command Palette entry %q", tx.PaletteCmdScheduledTasks())
	}
}

func splitSlash(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}
