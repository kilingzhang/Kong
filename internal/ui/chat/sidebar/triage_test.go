package sidebar

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func clickRoleAtCenter(t *testing.T, tt *ui.Tester, role ui.Role, label string) ui.Rect {
	t.Helper()
	info, ok := tt.AccessByRole(role, label)
	if !ok || info.Bounds.H <= 0 {
		t.Fatalf("missing role=%v label=%q; texts=%v", role, label, tt.Texts())
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
	return info.Bounds
}

func TestSidebarDesktopTriageAttentionOrderingAndShelves(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	t2 := now.Add(-2 * time.Minute).UnixMilli()
	t3 := now.Add(-3 * time.Minute).UnixMilli()
	t4 := now.Add(-4 * time.Minute).UnixMilli()
	pinTs := now.Add(-10 * time.Minute).UnixMilli()

	host := &testHost{
		motion:   int(kit.MotionOff),
		pending:  map[string]int{"sess-pending": 1},
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		shortcutDisplays: map[string]string{
			"session.settle":         "⌥⌘E",
			"session.next_attention": "⌥⌘N",
		},
		sessions: []agentproto.Session{
			{ID: "sess-unread-ok", ProjectID: "proj-1", Title: "Unread Completed Task", Status: "idle", HasUnread: true, UpdatedAt: t1},
			{ID: "sess-unread-err", ProjectID: "proj-1", Title: "Unread Failed Task", Status: "error", HasUnread: true, UpdatedAt: t2},
			{ID: "sess-stalled", ProjectID: "proj-1", Title: "Stalled Approval Task", Status: "running", TurnStartedAt: &t3, BackgroundTaskCount: 1, BackgroundTaskStalledSinceMs: t3, UpdatedAt: t3},
			{ID: "sess-pending", ProjectID: "proj-1", Title: "Pending Question Task", Status: "running", TurnStartedAt: &t4, PendingCount: 1, UpdatedAt: t4},

			{ID: "sess-running", ProjectID: "proj-1", Title: "Steady Running Turn", Status: "running", TurnStartedAt: &t1, UpdatedAt: t1},

			{ID: "sess-pin-1", ProjectID: "proj-1", Title: "Pinned Focus One", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "1", UpdatedAt: t1},
			{ID: "sess-pin-2", ProjectID: "proj-1", Title: "Pinned Focus Two", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "2", UpdatedAt: t2},
			{ID: "sess-pin-3", ProjectID: "proj-1", Title: "Pinned Focus Three", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "3", UpdatedAt: t3},
			{ID: "sess-pin-4", ProjectID: "proj-1", Title: "Pinned Focus Four", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "4", UpdatedAt: t4},

			{ID: "sess-read-1", ProjectID: "proj-1", Title: "Idle Read One", Status: "idle", UpdatedAt: t2},
			{ID: "sess-read-2", ProjectID: "proj-1", Title: "Idle Read Two", Status: "idle", UpdatedAt: t3},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	tx := locales.In("zh-Hans")
	var paletteEntries []PaletteEntry
	capturePalette := false
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
		if capturePalette {
			paletteEntries = ctrl.QuickPaletteEntries(c, tTheme, tx, ">")
		}
	}, 288, 1200)
	tt.Frame()

	// Verify Attention shelf order: pending > stalled > unread error > unread result.
	bPending, ok1 := tt.AccessByRole(ui.RoleButton, "Pending Question Task")
	bStalled, ok2 := tt.AccessByRole(ui.RoleButton, "Stalled Approval Task")
	bErr, ok3 := tt.AccessByRole(ui.RoleButton, "Unread Failed Task")
	bOK, ok4 := tt.AccessByRole(ui.RoleButton, "Unread Completed Task")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("expected all 4 attention items rendered; ok=%v,%v,%v,%v texts=%v", ok1, ok2, ok3, ok4, tt.Texts())
	}
	if !(bPending.Bounds.Y < bStalled.Bounds.Y && bStalled.Bounds.Y < bErr.Bounds.Y && bErr.Bounds.Y < bOK.Bounds.Y) {
		t.Fatalf("expected Attention priority order Y, got pending=%.1f stalled=%.1f err=%.1f ok=%.1f",
			bPending.Bounds.Y, bStalled.Bounds.Y, bErr.Bounds.Y, bOK.Bounds.Y)
	}

	// Verify Working is collapsed by default at the bottom below Attention -> Pinned -> Recents.
	if _, ok := tt.AccessByRole(ui.RoleButton, "Steady Running Turn"); ok {
		t.Fatal("expected Steady Running Turn collapsed by default at bottom")
	}
	bPin1, okPin := tt.AccessByRole(ui.RoleButton, "Pinned Focus One")
	bRec1, okRec := tt.AccessByRole(ui.RoleButton, "Idle Read One")
	bWorkHdr, okWork := tt.AccessByRole(ui.RoleButton, tx.SidebarWorkingShelf())
	if !okPin || !okRec || !okWork {
		t.Fatalf("expected Pinned, Recents, and Working header rendered; ok=%v,%v,%v", okPin, okRec, okWork)
	}
	if !(bOK.Bounds.Y < bPin1.Bounds.Y && bPin1.Bounds.Y < bRec1.Bounds.Y && bRec1.Bounds.Y < bWorkHdr.Bounds.Y) {
		t.Fatalf("expected Attention < Pinned < Recents < Working header order, got %.1f < %.1f < %.1f < %.1f",
			bOK.Bounds.Y, bPin1.Bounds.Y, bRec1.Bounds.Y, bWorkHdr.Bounds.Y)
	}

	// Verify expanding Working shows Steady Running Turn below Recents, and collapsing hides it again.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	bRun, okRun := tt.AccessByRole(ui.RoleButton, "Steady Running Turn")
	if !okRun || bRun.Bounds.Y <= bRec1.Bounds.Y {
		t.Fatalf("expected Steady Running Turn expanded below Recents (%.1f), ok=%v y=%.1f", bRec1.Bounds.Y, okRun, bRun.Bounds.Y)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	if _, stillVisible := tt.AccessByRole(ui.RoleButton, "Steady Running Turn"); stillVisible {
		t.Fatal("expected Steady Running Turn hidden when Working drawer collapsed")
	}
	if !tt.HasText("1") {
		t.Fatalf("expected collapsed Working alert summary count, texts=%v", tt.Texts())
	}

	// Verify Pinned auto-compacts with >=4 items and density toggle expands row height.
	compactH := bPin1.Bounds.H
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarPinnedComfortable())
	bPin1Comf, okComf := tt.AccessByRole(ui.RoleButton, "Pinned Focus One")
	if !okComf || bPin1Comf.Bounds.H <= compactH {
		t.Fatalf("expected comfortable pinned height > compact height %.1f, got %.1f", compactH, bPin1Comf.Bounds.H)
	}

	// Verify collapsing Pinned hides pinned rows.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarPinnedShelf())
	if _, stillVisible := tt.AccessByRole(ui.RoleButton, "Pinned Focus One"); stillVisible {
		t.Fatal("expected Pinned Focus One hidden when Pinned drawer collapsed")
	}

	// Verify Recents Settle Read only settles idle read recents.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSettleRead())
	if len(host.batchSettled) != 1 {
		t.Fatalf("expected 1 BatchSettleSessions call, got %+v", host.batchSettled)
	}
	gotIDs := append([]string(nil), host.batchSettled[0]...)
	slices.Sort(gotIDs)
	if !slices.Equal(gotIDs, []string{"sess-read-1", "sess-read-2"}) {
		t.Fatalf("expected only idle read recents settled, got %v", gotIDs)
	}

	// Verify Quick Palette includes desktop triage commands with shortcuts.
	host.activeID = "sess-read-1"
	capturePalette = true
	tt.Frame()
	capturePalette = false
	var cmdIDs []string
	var nextAttnShortcut, settleShortcut string
	for _, e := range paletteEntries {
		cmdIDs = append(cmdIDs, e.Key)
		if e.Key == "cmd-next-attention" {
			nextAttnShortcut = e.badge
			e.Run()
		}
		if e.Key == "cmd-settle" {
			settleShortcut = e.badge
		}
	}
	for _, wantKey := range []string{"cmd-decision-deck", "cmd-next-attention", "cmd-toggle-group-mode", "cmd-settle-read", "cmd-settle"} {
		if !slices.Contains(cmdIDs, wantKey) {
			t.Fatalf("expected palette command %q in %v", wantKey, cmdIDs)
		}
	}
	if nextAttnShortcut != "⌥⌘N" || settleShortcut != "⌥⌘E" {
		t.Fatalf("unexpected palette shortcuts next=%q settle=%q", nextAttnShortcut, settleShortcut)
	}
	if !slices.Equal(host.executedShortcuts, []string{"session.next_attention"}) {
		t.Fatalf("expected cmd-next-attention to trigger shortcut, got %v", host.executedShortcuts)
	}

	// Verify filter pills (Attention, Running, and empty-state reset).
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterRunning())
	if ctrl.shelves.Triage.Filter != DesktopFilterRunning {
		t.Fatalf("expected Running filter active, got %v", ctrl.shelves.Triage.Filter)
	}
	// Remove active work to assert Running empty state + reset CTA.
	for i := range host.sessions {
		host.sessions[i].Status = "idle"
		host.sessions[i].TurnStartedAt = nil
		host.sessions[i].PendingCount = 0
		host.sessions[i].BackgroundTaskCount = 0
		host.sessions[i].BackgroundTaskStalledSinceMs = 0
	}
	host.pending = nil
	tt.Frame()
	if !tt.HasText(tx.SidebarFilterRunningEmpty()) {
		t.Fatalf("expected running filter empty message, texts=%v", tt.Texts())
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarShowAllSessions())
	if ctrl.shelves.Triage.Filter != DesktopFilterAll {
		t.Fatalf("expected reset CTA to restore DesktopFilterAll, got %v", ctrl.shelves.Triage.Filter)
	}
}

func TestSidebarDesktopProjectGroupingQuietFoldAndPreview(t *testing.T) {
	now := time.Now()
	baseMs := now.Add(-5 * time.Minute).UnixMilli()
	runMs := now.Add(-1 * time.Minute).UnixMilli()
	pinTs := now.Add(-20 * time.Minute).UnixMilli()

	sessions := []agentproto.Session{
		{ID: "sess-beta-idle", ProjectID: "proj-beta", Title: "Beta Routine Cleanup", Status: "idle", UpdatedAt: baseMs},
		{ID: "parent-omega", ProjectID: "proj-alpha", Title: "代号：样例", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "1", UpdatedAt: baseMs},
		{ID: "child-run", ProjectID: "proj-alpha", Title: "Child Active Runner", Status: "running", TurnStartedAt: &runMs, UpdatedAt: runMs, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
	}
	for i := 1; i <= 8; i++ {
		sessions = append(sessions, agentproto.Session{
			ID:        fmt.Sprintf("child-quiet-%d", i),
			ProjectID: "proj-alpha",
			Title:     fmt.Sprintf("Quiet Child %d", i),
			Status:    "idle",
			UpdatedAt: baseMs - int64(i*60_000),
			Lineage:   agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"},
		})
	}

	host := &testHost{
		motion: int(kit.MotionOff),
		projects: []agentproto.Project{
			{ID: "proj-alpha", Name: "AlphaCore"},
			{ID: "proj-beta", Name: "BetaTools"},
		},
		sessions: sessions,
		previews: map[string]SessionPreview{
			"child-run": {
				StatusKind:   "running",
				StatusTitle:  locales.In("zh-Hans").SidebarPreviewRunning(),
				Snippet:      "$ go test ./internal/ui/chat/sidebar",
				ChangedFiles: 3,
			},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 680, 900)
	tt.Frame()

	tx := locales.In("zh-Hans")

	// Verify quiet-tail folding on 9-child family: 1 running child shown + 8 quiet folded.
	if !tt.HasText("Child Active Runner") {
		t.Fatalf("expected active child visible in expanded 9-child family; texts=%v", tt.Texts())
	}
	if tt.HasText("Quiet Child 1") {
		t.Fatalf("expected quiet children folded initially; texts=%v", tt.Texts())
	}
	foldLabel := tx.SidebarFamilyQuietFolded(8)
	if !tt.HasText(foldLabel) {
		t.Fatalf("expected quiet fold label %q; texts=%v", foldLabel, tt.Texts())
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, foldLabel)
	if !tt.HasText("Quiet Child 1") || !tt.HasText("Quiet Child 8") {
		t.Fatalf("expected clicking quiet fold bar to reveal all 8 quiet children; texts=%v", tt.Texts())
	}

	// Verify Rich Hover Card renders in-memory live progress, command snippet, and changed files badge.
	runBtn, ok := tt.AccessByRole(ui.RoleButton, "Child Active Runner")
	if !ok {
		t.Fatalf("missing Child Active Runner button; texts=%v", tt.Texts())
	}
	tt.Move(runBtn.Bounds.X+runBtn.Bounds.W/2, runBtn.Bounds.Y+runBtn.Bounds.H/2)
	tt.Frame()
	shelves.HoverCard.Since = time.Now().Add(-time.Second)
	tt.Frame()
	for _, want := range []string{
		tx.SidebarPreviewRunning(),
		"$ go test ./internal/ui/chat/sidebar",
		tx.SidebarPreviewChangedFiles(3),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected hover preview text %q; got texts=%v", want, tt.Texts())
		}
	}

	// Move pointer away and switch to Group by Project mode.
	tt.Move(2, 2)
	tt.Frame()
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByProject())
	if ctrl.shelves.Triage.GroupMode != SidebarGroupByProject {
		t.Fatalf("expected SidebarGroupByProject after toggle")
	}
	bAlpha, okA := tt.AccessByRole(ui.RoleButton, "AlphaCore")
	bBeta, okB := tt.AccessByRole(ui.RoleButton, "BetaTools")
	if !okA || !okB {
		t.Fatalf("expected project group headers AlphaCore & BetaTools; texts=%v", tt.Texts())
	}
	if bAlpha.Bounds.Y >= bBeta.Bounds.Y {
		t.Fatalf("expected AlphaCore (running) sorted above BetaTools (idle): %.1f >= %.1f", bAlpha.Bounds.Y, bBeta.Bounds.Y)
	}
	// Clicking BetaTools header collapses its sessions.
	clickRoleAtCenter(t, tt, ui.RoleButton, "BetaTools")
	if _, stillVisible := tt.AccessByRole(ui.RoleButton, "Beta Routine Cleanup"); stillVisible {
		t.Fatal("expected BetaTools session hidden after collapsing BetaTools project header")
	}
}

func TestSidebarHighScaleTriageSnapshots(t *testing.T) {
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))

	now := time.Now()
	m1 := now.Add(-45 * time.Second).UnixMilli()
	m3 := now.Add(-3 * time.Minute).UnixMilli()
	m15 := now.Add(-15 * time.Minute).UnixMilli()
	m33 := now.Add(-33 * time.Minute).UnixMilli()
	m46 := now.Add(-46 * time.Minute).UnixMilli()
	h1 := now.Add(-65 * time.Minute).UnixMilli()
	h3 := now.Add(-3 * time.Hour).UnixMilli()
	h8 := now.Add(-8 * time.Hour).UnixMilli()
	d1 := now.Add(-24 * time.Hour).UnixMilli()
	d2 := now.Add(-48 * time.Hour).UnixMilli()
	d3 := now.Add(-72 * time.Hour).UnixMilli()
	d5 := now.Add(-120 * time.Hour).UnixMilli()

	eng := func(e string) agentproto.ExecutionProfile { return agentproto.ExecutionProfile{Driver: e} }
	sessions := []agentproto.Session{
		// Needs Attention: pending + loop alert + error + unread decision + unread review
		{ID: "sess-pending-dev", ProjectID: "proj-kong", Title: "Remote Desktop Performance Optimization", Branch: "perf/rd-hud", UserSelection: eng("claude"), Status: "running", TurnStartedAt: &m33, PendingCount: 1, TopPending: &agentproto.PendingRequestSummary{ID: "req-codesign", Kind: agentproto.PendingRequestCommandExecution, RiskLevel: agentproto.ApprovalRiskHigh}, UpdatedAt: m1},
		{ID: "sess-loop-fix", ProjectID: "proj-kong", Title: "修复调度队列卡顿测试回归", Branch: "fix/triage-loop", UserSelection: eng("codex"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision, LoopAlert: &agentproto.SessionLoopAlert{Kind: agentproto.LoopAlertRepeatCommandFail, Count: 4, Target: "go test ./internal/agentsvc", Reason: "同一检查命令连续 4 次未通过"}}, UpdatedAt: m15 + 30_000},
		{ID: "@build-pc/sess-err-07", ProjectID: "@build-pc/proj-07", Title: "本地部署小模型的参数建议", UserSelection: eng("codex"), Status: "error", HasUnread: true, UpdatedAt: m15},
		{ID: "sess-unread-done", ProjectID: "proj-kong", Title: "Check Dev Remote Connection", Branch: "main", UserSelection: eng("claude"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision, Summary: "远程设备已恢复握手，但是否保留旧端口转发策略需要确认。"}, UpdatedAt: m3},
		{ID: "sess-review-pr", ProjectID: "proj-kong", Title: "重构侧边栏拍板流与悬浮操作卡", Branch: "feat/triage-deck", UserSelection: eng("claude"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierReview, ChangedFiles: 6, AddedLines: 142, DeletedLines: 38, TestStatus: "passed", Summary: "完成拍板流弹窗、可交互悬浮预览卡与菜单栏迷你审批条，全部单元测试通过。"}, UpdatedAt: m15 + 15_000},

		// Working (collapsed by default)
		{ID: "sess-run-metrics", ProjectID: "proj-kong", Title: "Device Connection Status and Metrics", Branch: "main", UserSelection: eng("claude"), Status: "running", TurnStartedAt: &m15, UpdatedAt: m15},
		{ID: "sess-run-audit", ProjectID: "proj-kong", Title: "Agent-Facing Text Audit And Ablation", Branch: "main", UserSelection: eng("claude"), Status: "running", TurnStartedAt: &m46, UpdatedAt: m46},
		{ID: "sess-run-keel", ProjectID: "proj-keelkit", Title: "Keel 扩展管理读取失败与去重修复", Branch: "main", UserSelection: eng("codex"), Status: "running", TurnStartedAt: &h1, UpdatedAt: h1},

		// Pinned (6 total => auto-compact pinned drawer + 9-child family with 1 running)
		{ID: "pin-global-docs", ProjectID: "proj-kong", Title: "查找全局文档与产品目标", Branch: "main", UserSelection: eng("claude"), Status: "idle", PinnedAt: &d5, PinOrderKey: "1", UpdatedAt: d5},
		{ID: "pin-publish", ProjectID: "proj-kong", Title: "Publish New Version", Branch: "main", UserSelection: eng("antigravity"), Status: "idle", PinnedAt: &h8, PinOrderKey: "2", UpdatedAt: h8},
		{ID: "pin-omega", ProjectID: "proj-p1", Title: "代号：样例", Branch: "main", UserSelection: eng("claude"), Status: "idle", PinnedAt: &d2, PinOrderKey: "3", UpdatedAt: d2},
		{ID: "omega-child-run", ProjectID: "proj-p1", Title: "订单结算状态同步核对", Branch: "feat/sync", UserSelection: eng("claude"), Status: "running", TurnStartedAt: &m15, UpdatedAt: m15, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "pin-omega"}},
		{ID: "pin-line", ProjectID: "proj-line", Title: "一口气做完", Branch: "main", UserSelection: eng("codex"), Status: "idle", PinnedAt: &h3, PinOrderKey: "4", UpdatedAt: h3},
		{ID: "@game/pin-utility-x", ProjectID: "@game/proj-utility-x", Title: "示例模板整理、命令行对齐与依赖版本适配", UserSelection: eng("codex"), Status: "idle", PinnedAt: &d3, PinOrderKey: "5", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "pin-line"}, UpdatedAt: d3},
		{ID: "@dev-remote/pin-mmo", ProjectID: "@dev-remote/proj-game", Title: "Single-player MMO design", UserSelection: eng("antigravity"), Status: "idle", PinnedAt: &d1, PinOrderKey: "6", UpdatedAt: d1},

		// Recents (idle read + quiet FYI unread staying out of Attention)
		{ID: "rec-rollback", ProjectID: "proj-kong", Title: "回滚首句后切换 agent 新建会话", Branch: "main", UserSelection: eng("codex"), Status: "idle", UpdatedAt: h1},
		{ID: "rec-appeal", ProjectID: "proj-lab-local", Title: "示例账户设置迁移与确认推进", UserSelection: eng("codex"), Status: "idle", UpdatedAt: h3},
		{ID: "@game/rec-sdk", ProjectID: "@game/proj-sdk", Title: "依赖库升级的兼容性与发布检查", UserSelection: eng("antigravity"), Status: "idle", UpdatedAt: h8},
		{ID: "@game/rec-mono", ProjectID: "@game/proj-mono", Title: "核对仓库上下文是否仅含 Go", UserSelection: eng("codex"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI, Summary: "仓库包含 Go 主程序与少量 Swift 原生模块。"}, UpdatedAt: h8 - 3_600_000},

		// Scheduled
		{ID: "sched-daily", ProjectID: "proj-kong", Title: "夜间架构巡检与死代码报告", Branch: "main", UserSelection: eng("claude"), Status: "idle", ScheduledTaskID: "task-nightly", UpdatedAt: d1},
	}
	for i := 1; i <= 8; i++ {
		sessions = append(sessions, agentproto.Session{
			ID:            fmt.Sprintf("omega-quiet-%d", i),
			ProjectID:     "proj-p1",
			Title:         fmt.Sprintf("样例历史子任务 #%d", i),
			Branch:        "main",
			UserSelection: eng("claude"),
			Status:        "idle",
			UpdatedAt:     d2 - int64(i*60_000),
			Lineage:       agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "pin-omega"},
		})
	}

	host := &testHost{
		motion:         int(kit.MotionOff),
		hasRemoteHosts: true,
		activeID:       "rec-rollback",
		pending:        map[string]int{"sess-pending-dev": 1},
		serverLabels: map[string]string{
			"game":       "game",
			"dev-remote": "dev-remote",
			"build-pc":   "build-pc",
		},
		projects: []agentproto.Project{
			{
				ID:   "proj-kong",
				Name: "Kong",
				ApprovalRules: []agentproto.ProjectApprovalRule{
					{ID: "rule-test", Kind: agentproto.PendingRequestCommandExecution, Pattern: "prefix:go test", CreatedAt: h1},
				},
			},
			{ID: "proj-keelkit", Name: "keelkit"},
			{ID: "proj-p1", Name: "P1"},
			{ID: "proj-line", Name: "sample-string"},
			{ID: "proj-lab-local", Name: "07"},
			{ID: "@build-pc/proj-07", Name: "07"},
			{ID: "@game/proj-utility-x", Name: "utility-x-cli"},
			{ID: "@dev-remote/proj-game", Name: "Game"},
			{ID: "@game/proj-sdk", Name: "demo-client-sdk"},
			{ID: "@game/proj-mono", Name: "utility-x-mono"},
		},
		sessions: sessions,
		altModels: map[string][]RetryModelOption{
			"sess-loop-fix": {
				{Engine: agentproto.EngineClaude, Model: "claude-opus-4-6", Label: "Claude · Opus 4.6"},
				{Engine: agentproto.EngineCodex, Model: "gpt-5.4", Label: "Codex · GPT-5.4"},
			},
		},
		previews: map[string]SessionPreview{
			"sess-pending-dev": {
				StatusKind:         "pending",
				StatusTitle:        locales.In("zh-Hans").SidebarPreviewPending(),
				Snippet:            "$ codesign --force --deep --options runtime build/Kong.app",
				ChangedFiles:       4,
				RiskLevel:          agentproto.ApprovalRiskMedium,
				RiskReason:         agentproto.RiskReasonLocalCommand,
				PendingRequestID:   "req-codesign",
				PendingRulePattern: "prefix:codesign --force",
				CanQuickApprove:    true,
				CanRememberRule:    true,
			},
			"sess-loop-fix": {
				StatusKind:   "loop",
				StatusTitle:  locales.In("zh-Hans").SidebarLoopPausedTitle(),
				Snippet:      "同一检查命令连续 4 次未通过: go test ./internal/agentsvc",
				ChangedFiles: 2,
				AddedLines:   24,
				DeletedLines: 19,
				TestStatus:   "failed",
				CanRetry:     true,
				CanSettle:    true,
			},
			"sess-review-pr": {
				StatusKind:   "review",
				StatusTitle:  locales.In("zh-Hans").SidebarStatusReview(),
				Snippet:      "完成拍板流弹窗、可交互悬浮预览卡与菜单栏迷你审批条，全部单元测试通过。",
				ChangedFiles: 6,
				AddedLines:   142,
				DeletedLines: 38,
				TestStatus:   "passed",
				CanSettle:    true,
			},
		},
	}

	savePNG := func(name string, imgHost *testHost, shelves ShelfState, dark bool, w, h int, beforeSave func(*ui.Tester, *Controller)) {
		ctrl := New(imgHost, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
		tt := ui.NewTester(func(c *ui.Context) {
			tTheme := &ui.Theme{Dark: dark}
			p := kit.Colors(dark)
			m := kit.Metrics(false)
			if w <= 300 {
				ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
					ctrl.RenderBody(c, tTheme, p, m, 10)
				})
				return
			}
			ui.Box(c).Fill().Background(p.Canvas).Children(func() {
				ui.Row(c).Fill().Children(func() {
					ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
						ctrl.RenderBody(c, tTheme, p, m, 10)
					})
					ui.Box(c).Width(0.5).FillHeight().Background(p.Border.Alpha(0.75))
					ui.Box(c).Grow(1).FillHeight().Background(p.Canvas)
				})
				ctrl.RenderDecisionDeckOverlay(c, tTheme, p, m)
			})
		}, w, h)
		tt.Frame()
		if beforeSave != nil {
			beforeSave(tt, ctrl)
		}
		if renderDir == "" {
			return
		}
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	savePNG("sidebar-triage-status-light.png", host, ShelfState{}, false, 288, 780, nil)
	savePNG("sidebar-triage-status-dark.png", host, ShelfState{}, true, 288, 780, nil)
	savePNG("sidebar-triage-project-light.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject}}, false, 288, 780, nil)
	savePNG("sidebar-triage-project-dark.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject}}, true, 288, 780, nil)
	savePNG("sidebar-triage-attention-hover-light.png", host, ShelfState{}, false, 680, 780, func(tt *ui.Tester, ctrl *Controller) {
		btn, ok := tt.AccessByRole(ui.RoleButton, "Remote Desktop Performance Optimization")
		if !ok {
			t.Fatalf("missing attention target button; texts=%v", tt.Texts())
		}
		tt.Move(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.Frame()
		ctrl.shelves.HoverCard.Since = time.Now().Add(-time.Second)
		tt.Frame()
		if !tt.HasText(locales.In("zh-Hans").SidebarPreviewChangedFiles(4)) {
			t.Fatalf("expected hover preview card in snapshot; texts=%v", tt.Texts())
		}
	})
	savePNG("decision-deck-approval-light.png", host, ShelfState{}, false, 860, 680, func(tt *ui.Tester, ctrl *Controller) {
		ctrl.OpenDecisionDeck()
		ctrl.palette.DecisionDeck.RulesExpanded = true
		tt.Frame()
	})
	savePNG("decision-deck-approval-dark.png", host, ShelfState{}, true, 860, 680, func(tt *ui.Tester, ctrl *Controller) {
		ctrl.OpenDecisionDeck()
		tt.Frame()
	})
	savePNG("decision-deck-loop-light.png", host, ShelfState{}, false, 860, 680, func(tt *ui.Tester, ctrl *Controller) {
		ctrl.OpenDecisionDeck()
		ctrl.palette.DecisionDeck.SelectedID = "sess-loop-fix"
		ctrl.palette.DecisionDeck.ModelPickerOpen = true
		tt.Frame()
	})
	savePNG("decision-deck-review-light.png", host, ShelfState{}, false, 860, 680, func(tt *ui.Tester, ctrl *Controller) {
		ctrl.OpenDecisionDeck()
		ctrl.palette.DecisionDeck.SelectedID = "sess-review-pr"
		tt.Frame()
	})
}

func TestSemanticTriageHoverActionsAndGraceBridge(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	t2 := now.Add(-2 * time.Minute).UnixMilli()
	t3 := now.Add(-3 * time.Minute).UnixMilli()

	host := &testHost{
		motion:   int(kit.MotionOff),
		activeID: "sess-read-active",
		pending:  map[string]int{"sess-pend": 1},
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "sess-pend", ProjectID: "proj-1", Title: "Approve Test Run", Status: "running", TurnStartedAt: &t1, PendingCount: 1, UpdatedAt: t1},
			{ID: "sess-loop", ProjectID: "proj-1", Title: "Looping Build Fix", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision, LoopAlert: &agentproto.SessionLoopAlert{Kind: agentproto.LoopAlertRepeatCommandFail, Count: 3, Reason: "go test failed 3 times"}}, UpdatedAt: t2},
			{ID: "sess-err", ProjectID: "proj-1", Title: "Compile Failure", Status: "error", HasUnread: true, UpdatedAt: t1},
			{ID: "sess-review", ProjectID: "proj-1", Title: "Review Triage Spec", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierReview, ChangedFiles: 2, AddedLines: 50, DeletedLines: 10, TestStatus: "passed"}, UpdatedAt: t3},
			{ID: "sess-fyi", ProjectID: "proj-1", Title: "Quiet FYI Query", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI, Summary: "Contains Go and Swift files."}, UpdatedAt: t1},
			{ID: "sess-read-active", ProjectID: "proj-1", Title: "Active Primary Work", Status: "idle", UpdatedAt: t3},
		},
		previews: map[string]SessionPreview{
			"sess-pend": {
				StatusKind:         "pending",
				StatusTitle:        locales.In("zh-Hans").SidebarPreviewPending(),
				Snippet:            "$ go test ./internal/agentsvc",
				ChangedFiles:       2,
				RiskLevel:          agentproto.ApprovalRiskLow,
				RiskReason:         agentproto.RiskReasonLocalBuildTest,
				PendingRequestID:   "req-1",
				PendingRulePattern: "prefix:go test",
				CanQuickApprove:    true,
				CanRememberRule:    true,
			},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	tx := locales.In("zh-Hans")
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Row(c).Fill().Background(p.Canvas).Children(func() {
			ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
				ctrl.RenderBody(c, tTheme, p, m, 10)
			})
			ui.Box(c).Grow(1).FillHeight().Background(p.Canvas)
		})
	}, 720, 760)
	tt.Frame()

	// 1. Semantic ordering: Loop ranks above Error and Review; FYI stays inside Recents below Active Work.
	bLoop, okL := tt.AccessByRole(ui.RoleButton, "Looping Build Fix")
	bErr, okE := tt.AccessByRole(ui.RoleButton, "Compile Failure")
	bRev, okR := tt.AccessByRole(ui.RoleButton, "Review Triage Spec")
	bActive, okA := tt.AccessByRole(ui.RoleButton, "Active Primary Work")
	bFYI, okF := tt.AccessByRole(ui.RoleButton, "Quiet FYI Query")
	if !okL || !okE || !okR || !okA || !okF {
		t.Fatalf("missing session buttons; ok=%v,%v,%v,%v,%v texts=%v", okL, okE, okR, okA, okF, tt.Texts())
	}
	if !(bLoop.Bounds.Y < bErr.Bounds.Y && bErr.Bounds.Y < bRev.Bounds.Y && bRev.Bounds.Y < bFYI.Bounds.Y && bFYI.Bounds.Y < bActive.Bounds.Y) {
		t.Fatalf("unexpected semantic Y order loop=%.1f err=%.1f rev=%.1f fyi=%.1f active=%.1f",
			bLoop.Bounds.Y, bErr.Bounds.Y, bRev.Bounds.Y, bFYI.Bounds.Y, bActive.Bounds.Y)
	}
	if !tt.HasText(tx.SidebarStatusFyi()) {
		t.Fatalf("expected calm FYI status pill in Recents; texts=%v", tt.Texts())
	}

	// 2. Hover pending row -> card shows Risk Pill + inline action buttons.
	bPend, _ := tt.AccessByRole(ui.RoleButton, "Approve Test Run")
	tt.Move(bPend.Bounds.X+bPend.Bounds.W/2, bPend.Bounds.Y+bPend.Bounds.H/2)
	tt.Frame()
	shelves.HoverCard.Since = time.Now().Add(-time.Second)
	tt.Frame()
	for _, want := range []string{tx.DecisionDeckRiskLow() + " · " + tx.DecisionDeckRiskLocalBuild(), tx.SidebarHoverAllow(), tx.SidebarHoverAllowRemember(), tx.SidebarHoverDeny()} {
		if !tt.HasText(want) {
			t.Fatalf("expected hover card text %q; texts=%v", want, tt.Texts())
		}
	}

	// 3. Move pointer into the 4pt bridge gap -> card remains open within 180ms grace.
	tt.Move(bPend.Bounds.X+bPend.Bounds.W+2, bPend.Bounds.Y+10)
	tt.Advance(80 * time.Millisecond)
	if !tt.HasText(tx.SidebarHoverAllowRemember()) {
		t.Fatalf("hover card closed prematurely inside 4pt gap grace period; texts=%v", tt.Texts())
	}

	// 4. Move onto the "Allow & remember" button on the card -> stays open past 180ms, clicks without switching activeID!
	allowRememberBtn, okBtn := tt.AccessByRole(ui.RoleButton, tx.SidebarHoverAllowRemember())
	if !okBtn {
		t.Fatalf("missing interactive hover button %q", tx.SidebarHoverAllowRemember())
	}
	tt.Move(allowRememberBtn.Bounds.X+allowRememberBtn.Bounds.W/2, allowRememberBtn.Bounds.Y+allowRememberBtn.Bounds.H/2)
	tt.Advance(220 * time.Millisecond)
	if !tt.HasText(tx.SidebarHoverAllowRemember()) {
		t.Fatalf("hover card closed while pointer hovered inline button; texts=%v", tt.Texts())
	}
	tt.ClickAt(allowRememberBtn.Bounds.X+allowRememberBtn.Bounds.W/2, allowRememberBtn.Bounds.Y+allowRememberBtn.Bounds.H/2)
	tt.Frame()
	if len(host.quickResponds) != 1 || !host.quickResponds[0].RememberForProject || host.quickResponds[0].RulePattern != "prefix:go test" {
		t.Fatalf("unexpected RespondPendingQuick call: %+v", host.quickResponds)
	}
	if host.activeID != "sess-read-active" {
		t.Fatalf("hover card action must not switch active session, got %q", host.activeID)
	}
}

func TestStandaloneDecisionDeckFlowsAndShortcuts(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	t2 := now.Add(-2 * time.Minute).UnixMilli()
	t3 := now.Add(-3 * time.Minute).UnixMilli()

	host := &testHost{
		motion:  int(kit.MotionOff),
		pending: map[string]int{"sess-1": 1},
		projects: []agentproto.Project{{
			ID:            "proj-1",
			Name:          "Kong",
			ApprovalRules: []agentproto.ProjectApprovalRule{{ID: "rule-1", Kind: agentproto.PendingRequestCommandExecution, Pattern: "prefix:go vet", CreatedAt: t1}},
		}},
		sessions: []agentproto.Session{
			{ID: "sess-1", ProjectID: "proj-1", Title: "Approval Card Task", Status: "running", TurnStartedAt: &t1, PendingCount: 1, UpdatedAt: t1},
			{ID: "sess-2", ProjectID: "proj-1", Title: "Loop Recovery Task", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision, LoopAlert: &agentproto.SessionLoopAlert{Kind: agentproto.LoopAlertRepeatCommandFail, Count: 3, Reason: "go test failed 3 times"}}, UpdatedAt: t2},
			{ID: "sess-3", ProjectID: "proj-1", Title: "Review Deliverable Task", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierReview, ChangedFiles: 3, AddedLines: 96, DeletedLines: 18, TestStatus: "passed", Summary: "Ready for final check"}, UpdatedAt: t3},
		},
		altModels: map[string][]RetryModelOption{
			"sess-2": {{Engine: agentproto.EngineClaude, Model: "claude-opus-4-6", Label: "Claude · Opus 4.6"}},
		},
		previews: map[string]SessionPreview{
			"sess-1": {
				StatusKind:         "pending",
				StatusTitle:        locales.In("zh-Hans").SidebarPreviewPending(),
				Snippet:            "$ go build ./...",
				RiskLevel:          agentproto.ApprovalRiskLow,
				RiskReason:         agentproto.RiskReasonLocalBuildTest,
				PendingRequestID:   "req-1",
				PendingRulePattern: "prefix:go build",
				CanQuickApprove:    true,
				CanRememberRule:    true,
			},
			"sess-2": {
				StatusKind: "loop",
				StatusTitle: locales.In("zh-Hans").SidebarLoopPausedTitle(),
				Snippet:    "go test failed 3 times",
				CanRetry:   true,
				CanSettle:  true,
			},
			"sess-3": {
				StatusKind:   "review",
				StatusTitle:  locales.In("zh-Hans").SidebarStatusReview(),
				Snippet:      "Ready for final check",
				ChangedFiles: 3,
				AddedLines:   96,
				DeletedLines: 18,
				TestStatus:   "passed",
				CanSettle:    true,
			},
		},
	}
	host.onRespondPending = func(req QuickRespondRequest) {
		delete(host.pending, req.SessionID)
		for i := range host.sessions {
			if host.sessions[i].ID == req.SessionID {
				host.sessions[i].PendingCount = 0
				host.sessions[i].Status = "idle"
			}
		}
		if pv, ok := host.previews[req.SessionID]; ok {
			pv.StatusKind = "idle"
			pv.CanQuickApprove = false
			host.previews[req.SessionID] = pv
		}
	}

	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))
	tx := locales.In("zh-Hans")
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
				ctrl.RenderBody(c, tTheme, p, m, 10)
			})
			ctrl.RenderDecisionDeckOverlay(c, tTheme, p, m)
		})
	}, 920, 720)
	tt.Frame()

	// 1. Open Decision Deck from Attention shelf header button.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarOpenDecisionDeck())
	if !ctrl.DecisionDeckOpen() {
		t.Fatal("expected Decision Deck open after clicking shelf button")
	}
	if !tt.HasText("Approval Card Task") || !tt.HasText("1 / 3") {
		t.Fatalf("expected card 1 / 3 Approval Card Task; texts=%v", tt.Texts())
	}

	// 2. Expand project rules strip and revoke stored rule.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.DecisionDeckRulesCount(1))
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.DecisionDeckRuleRevoke())
	if len(host.removedRules) != 1 || host.removedRules[0].ruleID != "rule-1" {
		t.Fatalf("expected rule-1 removed, got %+v", host.removedRules)
	}

	// 3. Keyboard Right / Left switches between cards.
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if !tt.HasText("Loop Recovery Task") || !tt.HasText("2 / 3") {
		t.Fatalf("expected Right to move to 2 / 3 Loop Recovery Task; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !tt.HasText("Approval Card Task") || !tt.HasText("1 / 3") {
		t.Fatalf("expected Left to return to 1 / 3 Approval Card Task; texts=%v", tt.Texts())
	}

	// 4. Steer note + N declines & redirects and auto-advances to Loop Recovery Task (1 / 2).
	ctrl.palette.DecisionDeck.SteerDraft = "skip integration tag"
	tt.Frame()
	tt.Key(0, ui.KeyN)
	tt.Frame()
	if len(host.quickResponds) != 1 || host.quickResponds[0].Action != "decline" || host.quickResponds[0].SteerNote != "skip integration tag" {
		t.Fatalf("expected N to deny & steer, got %+v", host.quickResponds)
	}
	if !tt.HasText("Loop Recovery Task") || !tt.HasText("1 / 2") {
		t.Fatalf("expected auto-advance to 1 / 2 Loop Recovery Task; texts=%v", tt.Texts())
	}

	// 5. Switch model & retry on Loop card, then advance with J to Review card.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.DecisionDeckSwitchModelRetry())
	clickRoleAtCenter(t, tt, ui.RoleButton, "Claude · Opus 4.6")
	if len(host.quickRetries) != 1 || host.quickRetries[0].engine != agentproto.EngineClaude || host.quickRetries[0].model != "claude-opus-4-6" {
		t.Fatalf("unexpected alternate-model retry: %+v", host.quickRetries)
	}
	tt.Key(0, ui.KeyJ)
	tt.Frame()
	if !tt.HasText("Review Deliverable Task") || !tt.HasText("+96 / -18") {
		t.Fatalf("expected Review Deliverable Task with +96 / -18; texts=%v", tt.Texts())
	}

	// 6. Send inline reply, then settle both remaining cards with E until All-Clear shows, then Esc closes.
	ctrl.palette.DecisionDeck.ReplyDraft = "Ship it"
	tt.Frame()
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.DecisionDeckSendReply())
	if len(host.quickReplies) != 1 || host.quickReplies[0].prompt != "Ship it" {
		t.Fatalf("expected inline reply sent, got %+v", host.quickReplies)
	}
	tt.Key(0, ui.KeyE) // settles sess-3
	tt.Frame()
	tt.Key(0, ui.KeyE) // settles sess-2
	tt.Frame()
	if !tt.HasText(tx.DecisionDeckAllClear()) {
		t.Fatalf("expected All-Clear view after settling queue; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ctrl.DecisionDeckOpen() {
		t.Fatal("expected Escape to close Decision Deck")
	}
}
