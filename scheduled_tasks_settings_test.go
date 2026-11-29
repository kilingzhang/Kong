package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/locales"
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
	a.setTestAgentService(svc)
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
	a.settingsDeferred.schedTasks.editorUI.draft.title = "Morning PR Audit"
	a.settingsDeferred.schedTasks.editorUI.draft.prompt = "Summarize open pull requests and CI failures."
	a.settingsDeferred.schedTasks.editorUI.editorScroll.Y = 300
	tt.Frame()
	click(t, tt, "Sa")
	if !a.settingsDeferred.schedTasks.editorUI.draft.weekdays[6] {
		t.Fatal("expected Saturday toggle to enable day 6")
	}
	click(t, tt, "Create task")
	tt.Frame()

	if a.settingsDeferred.schedTasks.editorUI.editorOpen {
		t.Fatalf("expected editor dialog to close after create, err=%q", a.settingsDeferred.schedTasks.editorUI.editorErr)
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
	whTask, err := svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		Title:      "Sentry Alerts",
		Prompt:     "Triage {{body.event}}",
		Enabled:    true,
		ProjectID:  proj.ID,
		ThreadMode: agentproto.ScheduledThreadModeNewThread,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{
			Type: agentproto.ScheduleTypeWebhook,
			Filters: []agentproto.ScheduledTaskWebhookFilter{
				{Path: "body.env", Op: agentproto.WebhookFilterOpEquals, Value: "prod"},
			},
			HasFilters: true,
		},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot},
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
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}
	click(t, tt, a.settingsDeferred.schedTasks.delivUI.deliveries[0].ID)
	tt.Frame()
	if !tt.HasText(`{"env":"staging","event":"panic"}`) {
		t.Fatal("expected delivery detail view to show request body")
	}
	click(t, tt, "Done")
	tt.Frame()
	if a.settingsDeferred.schedTasks.delivUI.deliveriesOpen {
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

		a.settingsDeferred.schedTasks.editorUI.editorScroll.Y = 360
		tt.Frame()
		savePNG("scheduled-tasks-editor-webhook-scrolled-en.png")

		a.settingsDeferred.schedTasks.editorUI.editorOpen = false
		a.openScheduledTaskDeliveries(localServerID, whTask)
		tt.Frame()
		if len(a.settingsDeferred.schedTasks.delivUI.deliveries) > 0 {
			click(t, tt, a.settingsDeferred.schedTasks.delivUI.deliveries[0].ID)
			tt.Frame()
		}
		savePNG("scheduled-tasks-delivery-detail-en.png")
		a.settingsDeferred.schedTasks.delivUI.deliveriesOpen = false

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
	a.settingsDeferred.schedTasks.deleteServerID = localServerID
	for _, task := range a.scheduledTasksStateForServer(localServerID).tasks {
		if task.Title == "Morning PR Audit" {
			a.settingsDeferred.schedTasks.deleteTaskID = task.ID
			break
		}
	}
	a.settingsDeferred.schedTasks.deleteTitle = "Morning PR Audit"
	a.settingsDeferred.schedTasks.deleteOpen = true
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
	schedIdle, _, err := env.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       env.proj1.ID,
		Title:           "每日 PR 巡检",
		ScheduledTaskID: "stask-pr",
	})
	if err != nil {
		t.Fatal(err)
	}
	schedRun, snap, err := env.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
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
	boundTask, err := env.svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		Title:             "每小时依赖巡检",
		Prompt:            "检查依赖漏洞并输出简洁报告\n第二行详细说明",
		Enabled:           true,
		ProjectID:         env.proj1.ID,
		SessionID:         env.s1.ID,
		ThreadMode:        agentproto.ScheduledThreadModeFreshSession,
		Schedule:          agentproto.ScheduledTaskUpsertSchedule{Type: agentproto.ScheduleTypeInterval, EveryMs: 3600_000},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot},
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
	sv.hydration.hydrated = true
	sv.status = "running"
	sv.items = []*agentRenderItem{
		{
			ID:        "u-sched-1",
			uiKey:     "u-sched-1",
			TurnID:    "turn-sched-1",
			Kind:      "user",
			Text:      "检查依赖漏洞并输出简洁报告\n第二行详细说明",
			Status:    "completed",
			Completed: true,
			detailMeta: agentRenderDetailMeta{
				ScheduledTaskID:    boundTask.ID,
				ScheduledTaskTitle: boundTask.Title,
				FreshContext:       true,
			},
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
	sv.schedUI.queuedTurns = []agentproto.QueuedTurn{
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
	if sv.disclosures.schedPromptExpanded["u-sched-1"] {
		t.Fatal("expected scheduled prompt card folded by default")
	}
	click(t, tt, "每小时依赖巡检")
	tt.Frame()
	if !sv.disclosures.schedPromptExpanded["u-sched-1"] {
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
	a.agent.paletteNav.paletteOpen = true
	a.agent.paletteNav.palettePreferCommands = true
	tt.Frame()
	if !tt.HasText(tx.PaletteCmdScheduledTasks()) {
		t.Fatalf("expected Command Palette entry %q", tx.PaletteCmdScheduledTasks())
	}
}

func TestScheduledTasksModelSelectPopupScrollsWithinWindow(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Seed 28 projects to exercise settingsSelect popup scrolling/clipping inside the modal.
	var snap agentproto.IndexSnapshot
	for i := 0; i < 28; i++ {
		repoDir := t.TempDir()
		_, s, addErr := svc.AddProject(fmt.Sprintf("project-%02d-long-name", i), repoDir)
		if addErr != nil {
			t.Fatalf("AddProject %d: %v", i, addErr)
		}
		snap = s
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(svc)
	a.recordLocalAgentIndex(snap)

	models := make([]agentproto.ModelOption, 0, 12)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("Model %02d · routing group", i)
		if i == 5 {
			name = "DeepSeek V4.1 Flash Fast (latest) · Command Code Plan"
		}
		models = append(models, agentproto.ModelOption{
			ID:                     fmt.Sprintf("model-%02d", i),
			Model:                  fmt.Sprintf("model-%02d", i),
			DisplayName:            name,
			SupportedEfforts:       []string{"low", "medium", "high"},
			DefaultReasoningEffort: "medium",
		})
	}
	a.agent.providerStat.daemon.Models = models
	lastProjLabel := "project-27-long-name"

	const winW, winH = 900, 580
	tt := testpreview.NewTester(t, a.settingsView, winW, winH)
	click(t, tt, "Scheduled tasks")
	click(t, tt, "New task")
	if !tt.HasText("Create task") {
		t.Fatal("expected New task dialog to open")
	}

	// 1. Verify settingsSelect (Project selector with 28 entries) caps height and scrolls cleanly.
	projTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().SchedTaskFieldProject())
	if !ok {
		t.Fatal("expected Project settingsSelect trigger")
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()

	var listBox ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleListBox {
			listBox = info.Bounds
			break
		}
	}
	if listBox.W <= 0 || listBox.H <= 0 || listBox.H > 320.5 {
		t.Fatalf("popup RoleListBox bounds = %+v, want 0 < H <= 320", listBox)
	}
	if listBox.Y < 4 || listBox.Y+listBox.H > float32(winH)-4 {
		t.Fatalf("popup RoleListBox %+v escapes window bounds (%dx%d)", listBox, winW, winH)
	}
	if lastOpt, ok := tt.AccessByRole(ui.RoleOption, lastProjLabel); ok {
		if lastOpt.Bounds.W > 0 && lastOpt.Bounds.H > 0 && lastOpt.Bounds.Y+lastOpt.Bounds.H > listBox.Y+listBox.H+0.5 {
			t.Fatalf("last option %+v overflows below RoleListBox %+v", lastOpt.Bounds, listBox)
		}
	}
	tt.Wheel(listBox.X+listBox.W/2, listBox.Y+listBox.H/2, 0, -180)
	tt.Frame()
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	lastRect, ok := tt.Find(lastProjLabel)
	if !ok || lastRect.Y < listBox.Y-0.5 || lastRect.Y+lastRect.H > listBox.Y+listBox.H+0.5 {
		t.Fatalf("after KeyEnd, last project at %+v (found=%v), outside RoleListBox %+v", lastRect, ok, listBox)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	// 2. Verify reused global Agent·Model·Effort picker + Permissions (agentSandboxSelect) in New task dialog.
	meLabel := a.msg().AgentModelDefault() + " · " + a.msg().AgentEffortMedium()
	mePill, ok := tt.AccessByRole(ui.RoleButton, meLabel)
	if !ok {
		t.Fatalf("expected shared Model·Effort pill %q", meLabel)
	}
	tt.ClickAt(mePill.Bounds.X+mePill.Bounds.W/2, mePill.Bounds.Y+mePill.Bounds.H/2)
	tt.Frame()

	// Drill into the full Agent/Model list via "Default Model" and expand if collapsed.
	drillBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelDefault())
	if !ok {
		t.Fatal("expected drill button inside shared Effort popover")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()
	if !a.settingsDeferred.schedTasks.editorUI.pickerListOpen {
		t.Fatal("expected shared model list stage to open")
	}

	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		_ = os.MkdirAll(renderDir, 0o755)
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		if f, err := os.Create(filepath.Join(renderDir, "scheduled-tasks-reused-model-picker-en.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	if moreBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentModelShowMore()+" ›"); ok {
		tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
		tt.Frame()
	}
	// Select a model, switch effort to High on the shared RoleSlider, and verify draft updates.
	click(t, tt, "DeepSeek V4.1 Flash Fast (latest) · Command Code Plan")
	tt.Frame()
	if a.settingsDeferred.schedTasks.editorUI.draft.model != "model-05" {
		t.Fatalf("draft.model = %q, want %q", a.settingsDeferred.schedTasks.editorUI.draft.model, "model-05")
	}
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("expected RoleSlider inside Effort popover")
	}
	highX := sliderInfo.Bounds.X + sliderInfo.Bounds.W - effortStopInset
	tt.ClickAt(highX, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if a.settingsDeferred.schedTasks.editorUI.draft.effort != "high" {
		t.Fatalf("draft.effort = %q, want %q", a.settingsDeferred.schedTasks.editorUI.draft.effort, "high")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settingsDeferred.schedTasks.editorUI.pickerOpen || !a.settingsDeferred.schedTasks.editorUI.editorOpen {
		t.Fatalf("expected Escape to close picker only (pickerOpen=%v editorOpen=%v)", a.settingsDeferred.schedTasks.editorUI.pickerOpen, a.settingsDeferred.schedTasks.editorUI.editorOpen)
	}

	// Verify Permissions uses shared agentSandboxSelect.
	permBtn, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess())
	if !ok {
		t.Fatalf("expected shared sandbox Permissions button %q", a.msg().AgentSandboxFullAccess())
	}
	tt.ClickAt(permBtn.Bounds.X+permBtn.Bounds.W/2, permBtn.Bounds.Y+permBtn.Bounds.H/2)
	tt.Frame()
	click(t, tt, a.msg().AgentSandboxReadOnly())
	tt.Frame()
	if a.settingsDeferred.schedTasks.editorUI.draft.runtimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("draft.runtimeMode = %q, want %q", a.settingsDeferred.schedTasks.editorUI.draft.runtimeMode, agentproto.RuntimeModeReadOnly)
	}
}

func TestScheduledTaskDeliveriesFilterAndDelete(t *testing.T) {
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

	proj, snap, err := svc.AddProject("HookRepo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	const hookSecret = "test-webhook-secret"
	signBody := func(body string) string {
		mac := hmac.New(sha256.New, []byte(hookSecret))
		_, _ = mac.Write([]byte(body))
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	whTask, err := svc.UpsertScheduledTask(context.Background(), agentproto.ScheduledTaskUpsertInput{
		Title:      "Feedback Auto-Fix",
		Prompt:     "Handle {{body.event}}",
		Enabled:    true,
		ProjectID:  proj.ID,
		ThreadMode: agentproto.ScheduledThreadModeNewThread,
		Schedule: agentproto.ScheduledTaskUpsertSchedule{
			Type: agentproto.ScheduleTypeWebhook,
			Signature: &agentproto.ScheduledTaskWebhookSignatureInput{
				Header:   "x-hub-signature-256",
				Encoding: "hex",
				Prefix:   "sha256=",
				Secret:   hookSecret,
			},
			Dedupe: &agentproto.ScheduledTaskWebhookDedupe{
				ReplayKey:             "{{headers.x-delivery-id}}",
				CoalesceKey:           "{{body.group}}",
				CoalesceWindowSeconds: 120,
			},
			Filters: []agentproto.ScheduledTaskWebhookFilter{
				{Path: "body.env", Op: agentproto.WebhookFilterOpEquals, Value: "prod"},
			},
			HasFilters: true,
		},
		WorkspaceStrategy: agentproto.ScheduledTaskWorkspaceStrategy{Type: agentproto.ScheduledWorkspaceRoot},
	})
	if err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}

	parts := splitSlash(whTask.Webhook.Path)
	token := parts[len(parts)-1]

	// Seed 4 diverse deliveries:
	// 1. Invalid signature (GET)
	if res, _ := svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(`{"env":"prod","event":"ping"}`),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "GET",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"x-hub-signature-256": "sha256=bad"},
			BodyText: `{"env":"prod","event":"ping"}`,
		},
	}); res.Tag != "rejected_signature" {
		t.Fatalf("expected rejected_signature, got %+v", res)
	}
	// 2. Filtered (POST)
	filtBody := `{"env":"staging","event":"noise"}`
	if res, _ := svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(filtBody),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "POST",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"x-hub-signature-256": signBody(filtBody), "x-delivery-id": "d-filt"},
			BodyText: filtBody,
		},
	}); res.Outcome != agentproto.WebhookOutcomeFiltered {
		t.Fatalf("expected filtered, got %+v", res)
	}
	// 3. Pending coalescing window (POST)
	pendBody := `{"env":"prod","group":"g-1","event":"issue-1"}`
	resPend, _ := svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(pendBody),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "POST",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"x-hub-signature-256": signBody(pendBody), "x-delivery-id": "d-pend"},
			BodyText: pendBody,
		},
	})
	if resPend.Outcome != agentproto.WebhookOutcomeAccepted {
		t.Fatalf("expected accepted pending, got %+v", resPend)
	}
	// 4. Coalesced follower (POST)
	coalBody := `{"env":"prod","group":"g-1","event":"issue-2"}`
	if res, _ := svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(coalBody),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "POST",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"x-hub-signature-256": signBody(coalBody), "x-delivery-id": "d-coal"},
			BodyText: coalBody,
		},
	}); res.Outcome != agentproto.WebhookOutcomeCoalesced {
		t.Fatalf("expected coalesced, got %+v", res)
	}
	// 5. Second Invalid signature (POST)
	if res, _ := svc.TriggerScheduledTaskWebhook(context.Background(), agentsvc.WebhookTriggerRequest{
		HookID: whTask.ID,
		Token:  token,
		Body:   []byte(`{"env":"prod"}`),
		WebhookRequest: agentsvc.WebhookRequest{
			Method:   "POST",
			Path:     "/api/hooks/" + whTask.ID,
			Headers:  map[string]string{"x-hub-signature-256": "sha256=deadbeef"},
			BodyText: `{"env":"prod"}`,
		},
	}); res.Tag != "rejected_signature" {
		t.Fatalf("expected second rejected_signature, got %+v", res)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(svc)
	a.recordLocalAgentIndex(snap)

	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	click(t, tt, "Scheduled tasks")
	click(t, tt, "Deliveries")
	tt.Frame()

	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 5 {
		t.Fatalf("expected 5 deliveries, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}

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
		savePNG("scheduled-tasks-deliveries-list-en.png")

		a.prefs.Interface.Language = "zh-Hans"
		tt.Frame()
		savePNG("scheduled-tasks-deliveries-list-zh.png")
		a.prefs.Interface.Language = "en"
		tt.Frame()
	}

	// 1. Outcome chip filter: click "Invalid signature" -> shows 2 rows (GET + POST), hides Filtered/Coalesced.
	txEn := locales.In("en")
	invChip, ok := tt.AccessByRole(ui.RoleButton, txEn.SchedTaskOutcomeRejectedSig())
	if !ok {
		t.Fatalf("expected outcome filter chip %q", txEn.SchedTaskOutcomeRejectedSig())
	}
	tt.ClickAt(invChip.Bounds.X+invChip.Bounds.W/2, invChip.Bounds.Y+invChip.Bounds.H/2)
	tt.Frame()
	if a.settingsDeferred.schedTasks.delivUI.deliveriesFilterOutcome != agentproto.WebhookOutcomeRejectedSignature {
		t.Fatalf("deliveriesFilterOutcome = %q, want %q", a.settingsDeferred.schedTasks.delivUI.deliveriesFilterOutcome, agentproto.WebhookOutcomeRejectedSignature)
	}
	if !tt.HasText("GET") || tt.HasText("staging") {
		t.Fatalf("expected Invalid signature filter to show GET row and hide Filtered staging row")
	}
	if !tt.HasText("Delete filtered (2)") {
		t.Fatalf("expected 'Delete filtered (2)' footer action, texts=%v", tt.Texts())
	}

	// 2. Method filter: select GET -> shows only 1 of 5.
	methTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, txEn.SchedTaskDeliveriesMethodLabel())
	if !ok {
		t.Fatalf("expected Method filter popup button")
	}
	tt.ClickAt(methTrigger.Bounds.X+methTrigger.Bounds.W/2, methTrigger.Bounds.Y+methTrigger.Bounds.H/2)
	tt.Frame()
	click(t, tt, "GET")
	tt.Frame()
	if !tt.HasText("1 of 5") {
		t.Fatalf("expected '1 of 5' counter after Method=GET + Invalid signature, texts=%v", tt.Texts())
	}

	// 3. Delete filtered (1) with inline confirm -> removes only the GET Invalid signature record!
	click(t, tt, "Delete filtered (1)")
	tt.Frame()
	if !tt.HasText("Permanently delete this matching delivery record?") {
		t.Fatalf("expected inline delete filtered confirmation")
	}
	click(t, tt, "Confirm delete")
	tt.Frame()
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 4 {
		t.Fatalf("expected 4 deliveries remaining after deleting GET Invalid signature, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}
	if !tt.HasText(txEn.SchedTaskDeliveriesFilteredEmpty()) {
		t.Fatalf("expected filtered empty state after deleting only GET row")
	}
	click(t, tt, txEn.SchedTaskDeliveriesResetFilters())
	tt.Frame()
	if a.settingsDeferred.schedTasks.deliveriesFilterActive() {
		t.Fatal("expected Reset filters to clear all active filters")
	}

	// 4. Search filter (including cross-locale query) -> search "签名无效" matches the remaining POST Invalid signature record.
	a.settingsDeferred.schedTasks.delivUI.deliveriesQuery = "签名无效"
	tt.Frame()
	if !tt.HasText("1 of 4") || !tt.HasText("Delete filtered (1)") {
		t.Fatalf("expected cross-locale search '签名无效' to match 1 of 4, texts=%v", tt.Texts())
	}
	a.settingsDeferred.schedTasks.delivUI.deliveriesQuery = ""
	tt.Frame()

	// 5. Single-row delete on the Filtered record directly from list.
	var filtID string
	for _, d := range a.settingsDeferred.schedTasks.delivUI.deliveries {
		if d.Outcome == agentproto.WebhookOutcomeFiltered {
			filtID = d.ID
			break
		}
	}
	if filtID == "" {
		t.Fatal("expected a Filtered delivery to remain")
	}
	delRowBtn, ok := tt.AccessByRole(ui.RoleButton, txEn.SchedTaskDeliveryDeleteRowLabelFmt(txEn.SchedTaskOutcomeFiltered(), "POST"))
	if !ok {
		t.Fatalf("expected row delete button for Filtered POST delivery")
	}
	tt.ClickAt(delRowBtn.Bounds.X+delRowBtn.Bounds.W/2, delRowBtn.Bounds.Y+delRowBtn.Bounds.H/2)
	tt.Frame()
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 3 {
		t.Fatalf("expected 3 deliveries after deleting Filtered row, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}
	for _, d := range a.settingsDeferred.schedTasks.delivUI.deliveries {
		if d.ID == filtID {
			t.Fatalf("deleted Filtered delivery %s still present", filtID)
		}
	}

	// 6. PendingWindow row delete asks inline confirmation and cancels pending run.
	pendBtn, ok := tt.AccessByRole(ui.RoleButton, txEn.SchedTaskDeliveryDeleteRowLabelFmt(txEn.SchedTaskOutcomePendingWindow(), "POST"))
	if !ok {
		t.Fatal("expected row delete button for PendingWindow delivery")
	}
	tt.ClickAt(pendBtn.Bounds.X+pendBtn.Bounds.W/2, pendBtn.Bounds.Y+pendBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(txEn.SchedTaskDeliveryPendingDeleteConfirm()) {
		t.Fatal("expected inline confirmation when deleting PendingWindow delivery")
	}
	click(t, tt, txEn.SchedTaskDeliveryPendingDeleteBtn())
	tt.Frame()
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 2 {
		t.Fatalf("expected 2 deliveries after deleting PendingWindow row, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}

	// 7. Drill into detail view for one delivery and delete from detail view -> returns to list with 1 remaining.
	targetID := a.settingsDeferred.schedTasks.delivUI.deliveries[0].ID
	click(t, tt, targetID)
	tt.Frame()
	if a.settingsDeferred.schedTasks.delivUI.selectedDeliveryID != targetID {
		t.Fatalf("expected selectedDeliveryID=%q, got %q", targetID, a.settingsDeferred.schedTasks.delivUI.selectedDeliveryID)
	}
	click(t, tt, txEn.SchedTaskDeliveryDeleteBtn())
	tt.Frame()
	if a.settingsDeferred.schedTasks.delivUI.selectedDeliveryID != "" {
		t.Fatalf("expected detail delete to return to list, selectedDeliveryID=%q", a.settingsDeferred.schedTasks.delivUI.selectedDeliveryID)
	}
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 1 {
		t.Fatalf("expected 1 delivery remaining after detail delete, got %d", len(a.settingsDeferred.schedTasks.delivUI.deliveries))
	}

	// 8. Live Chinese language switch while Deliveries dialog is open + Clear all confirmation.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	txZh := locales.In("zh-Hans")
	if !tt.HasText(txZh.SchedTaskDeliveriesClearAll()) || !tt.HasText(txZh.SchedTaskDeliveriesFilterAll()) {
		t.Fatalf("expected live Chinese re-translation inside Deliveries dialog, texts=%v", tt.Texts())
	}
	click(t, tt, txZh.SchedTaskDeliveriesClearAll())
	tt.Frame()
	if !tt.HasText("确定永久删除全部 1 条投递记录吗？") {
		t.Fatalf("expected Chinese clear all confirm prompt, texts=%v", tt.Texts())
	}
	click(t, tt, txZh.SchedTaskDeliveriesConfirmDeleteBtn())
	tt.Frame()
	if len(a.settingsDeferred.schedTasks.delivUI.deliveries) != 0 || !tt.HasText(txZh.SchedTaskDeliveriesEmpty()) {
		t.Fatalf("expected 0 deliveries and empty text after Clear all, count=%d texts=%v", len(a.settingsDeferred.schedTasks.delivUI.deliveries), tt.Texts())
	}
	_ = strings.TrimSpace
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
