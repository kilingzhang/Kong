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
		ctrl.RenderSettleReadConfirmOverlay(c, tTheme, p, m)
	}, 288, 1200)
	tt.Frame()

	// Verify default All view keeps sessions in their stable buckets: no Attention shelf above Pinned,
	// running pending/stalled sessions stay inside collapsed Working drawer, and no sidebar Decision Deck button exists.
	if _, ok := tt.AccessByRole(ui.RoleTab, tx.SidebarFilterAttention()); !ok {
		t.Fatalf("expected top Attention filter tab; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DecisionDeckTitle()); ok {
		t.Fatal("expected no Decision Deck button in sidebar All view")
	}
	for _, hiddenTitle := range []string{"Pending Question Task", "Stalled Approval Task", "Steady Running Turn"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, hiddenTitle); ok {
			t.Fatalf("expected %q to remain inside collapsed Working drawer in All view", hiddenTitle)
		}
	}
	bPin1, okPin := tt.AccessByRole(ui.RoleButton, "Pinned Focus One")
	bErr, okErr := tt.AccessByRole(ui.RoleButton, "Unread Failed Task")
	bOK, okOK := tt.AccessByRole(ui.RoleButton, "Unread Completed Task")
	bRec1, okRec := tt.AccessByRole(ui.RoleButton, "Idle Read One")
	bWorkHdr, okWork := tt.AccessByRole(ui.RoleButton, tx.SidebarWorkingShelf())
	if !okPin || !okErr || !okOK || !okRec || !okWork {
		t.Fatalf("expected Pinned, Recents, and Working header rendered; ok=%v,%v,%v,%v,%v texts=%v",
			okPin, okErr, okOK, okRec, okWork, tt.Texts())
	}
	if !(bPin1.Bounds.Y < bOK.Bounds.Y && bPin1.Bounds.Y < bErr.Bounds.Y && bPin1.Bounds.Y < bRec1.Bounds.Y && bOK.Bounds.Y < bWorkHdr.Bounds.Y && bRec1.Bounds.Y < bWorkHdr.Bounds.Y) {
		t.Fatalf("expected Pinned < Recents < Working header order, got pin=%.1f ok=%.1f err=%.1f rec=%.1f work=%.1f",
			bPin1.Bounds.Y, bOK.Bounds.Y, bErr.Bounds.Y, bRec1.Bounds.Y, bWorkHdr.Bounds.Y)
	}

	// Verify Attention filter tab shows pending > stalled > unread error > unread result, without a Decision Deck button.
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	if ctrl.shelves.Triage.Filter != DesktopFilterAttention {
		t.Fatalf("expected Attention filter active, got %v", ctrl.shelves.Triage.Filter)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DecisionDeckTitle()); ok {
		t.Fatal("expected no Decision Deck button in sidebar Attention tab")
	}
	bPending, ok1 := tt.AccessByRole(ui.RoleButton, "Pending Question Task")
	bStalled, ok2 := tt.AccessByRole(ui.RoleButton, "Stalled Approval Task")
	bTabErr, ok3 := tt.AccessByRole(ui.RoleButton, "Unread Failed Task")
	bTabOK, ok4 := tt.AccessByRole(ui.RoleButton, "Unread Completed Task")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("expected all 4 attention items in Attention tab; ok=%v,%v,%v,%v texts=%v", ok1, ok2, ok3, ok4, tt.Texts())
	}
	if !(bPending.Bounds.Y < bStalled.Bounds.Y && bStalled.Bounds.Y < bTabErr.Bounds.Y && bTabErr.Bounds.Y < bTabOK.Bounds.Y) {
		t.Fatalf("expected Attention priority order Y, got pending=%.1f stalled=%.1f err=%.1f ok=%.1f",
			bPending.Bounds.Y, bStalled.Bounds.Y, bTabErr.Bounds.Y, bTabOK.Bounds.Y)
	}

	// Switch back to All view and verify expanding Working shows all 3 active turns below Recents.
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAll())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	for _, runTitle := range []string{"Pending Question Task", "Stalled Approval Task", "Steady Running Turn"} {
		bRun, okRun := tt.AccessByRole(ui.RoleButton, runTitle)
		if !okRun || bRun.Bounds.Y <= bRec1.Bounds.Y {
			t.Fatalf("expected %q expanded below Recents (%.1f), ok=%v y=%.1f", runTitle, bRec1.Bounds.Y, okRun, bRun.Bounds.Y)
		}
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarWorkingShelf())
	for _, runTitle := range []string{"Pending Question Task", "Stalled Approval Task", "Steady Running Turn"} {
		if _, stillVisible := tt.AccessByRole(ui.RoleButton, runTitle); stillVisible {
			t.Fatalf("expected %q hidden when Working drawer collapsed", runTitle)
		}
	}
	if !tt.HasText("2") || !tt.HasText("3") {
		t.Fatalf("expected collapsed Working alert (2) and total count (3), texts=%v", tt.Texts())
	}

	// Verify global density toggle compacts and expands across Pinned, Recents, Attention tab, and Project groups.
	fullPinH := bPin1.Bounds.H
	fullRecH := bRec1.Bounds.H
	bDensity, okDens := tt.AccessByRole(ui.RoleButton, tx.SidebarRowsCompact())
	if !okDens || bDensity.Bounds.Y >= bPin1.Bounds.Y {
		t.Fatalf("expected global density toggle in header above Pinned (%.1f), ok=%v y=%.1f", bPin1.Bounds.Y, okDens, bDensity.Bounds.Y)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarRowsCompact())
	bPinCompact, okPC := tt.AccessByRole(ui.RoleButton, "Pinned Focus One")
	bRecCompact, okRC := tt.AccessByRole(ui.RoleButton, "Idle Read One")
	if !okPC || !okRC || bPinCompact.Bounds.H >= fullPinH || bRecCompact.Bounds.H >= fullRecH {
		t.Fatalf("expected compact height < full across Pinned (%.1f -> %.1f) and Recents (%.1f -> %.1f), ok=%v,%v",
			fullPinH, bPinCompact.Bounds.H, fullRecH, bRecCompact.Bounds.H, okPC, okRC)
	}
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	bAttnCompact, okAC := tt.AccessByRole(ui.RoleButton, "Pending Question Task")
	if !okAC || bAttnCompact.Bounds.H >= fullRecH {
		t.Fatalf("expected Attention tab row compact (%.1f < %.1f), ok=%v", bAttnCompact.Bounds.H, fullRecH, okAC)
	}
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAll())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByProject())
	bProjCompact, okPrC := tt.AccessByRole(ui.RoleButton, "Idle Read One")
	if !okPrC || bProjCompact.Bounds.H >= fullRecH {
		t.Fatalf("expected project-grouped row compact (%.1f < %.1f), ok=%v", bProjCompact.Bounds.H, fullRecH, okPrC)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByStatus())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarRowsComfortable())
	bPinExpanded, _ := tt.AccessByRole(ui.RoleButton, "Pinned Focus One")
	bRecExpanded, _ := tt.AccessByRole(ui.RoleButton, "Idle Read One")
	if bPinExpanded.Bounds.H != fullPinH || bRecExpanded.Bounds.H != fullRecH {
		t.Fatalf("expected comfortable toggle to restore full heights pin=%.1f/%.1f rec=%.1f/%.1f",
			bPinExpanded.Bounds.H, fullPinH, bRecExpanded.Bounds.H, fullRecH)
	}

	// Verify collapsing Pinned hides pinned rows.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarPinnedShelf())
	if _, stillVisible := tt.AccessByRole(ui.RoleButton, "Pinned Focus One"); stillVisible {
		t.Fatal("expected Pinned Focus One hidden when Pinned drawer collapsed")
	}

	// Verify Recents Settle Read asks for confirmation and only settles idle read recents.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSettleRead())
	if len(host.batchSettled) != 0 {
		t.Fatalf("expected no BatchSettleSessions call before confirmation, got %+v", host.batchSettled)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.ServerCancel())
	if len(host.batchSettled) != 0 {
		t.Fatalf("expected cancel to skip BatchSettleSessions, got %+v", host.batchSettled)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSettleRead())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSettleReadConfirmAction())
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
	var paletteSettleReadRun func()
	for _, e := range paletteEntries {
		cmdIDs = append(cmdIDs, e.Key)
		if e.Key == "cmd-next-attention" {
			nextAttnShortcut = e.badge
			e.Run()
		}
		if e.Key == "cmd-settle" {
			settleShortcut = e.badge
		}
		if e.Key == "cmd-settle-read" {
			paletteSettleReadRun = e.Run
		}
	}
	for _, wantKey := range []string{"cmd-decision-deck", "cmd-next-attention", "cmd-toggle-group-mode", "cmd-toggle-compact-rows", "cmd-settle-read", "cmd-settle"} {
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
	if paletteSettleReadRun == nil {
		t.Fatal("expected a runnable palette settle-read command")
	}
	paletteSettleReadRun()
	if len(host.batchSettled) != 1 {
		t.Fatalf("expected palette settle-read to wait for confirmation, got %+v", host.batchSettled)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarSettleReadConfirmAction()); !ok {
		t.Fatalf("expected palette settle-read to open the confirmation dialog; texts=%v", tt.Texts())
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.ServerCancel())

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
	read10 := now.Add(-10 * time.Minute).UnixMilli()
	d1 := now.Add(-24 * time.Hour).UnixMilli()
	d2 := now.Add(-48 * time.Hour).UnixMilli()
	d3 := now.Add(-72 * time.Hour).UnixMilli()
	d5 := now.Add(-120 * time.Hour).UnixMilli()

	eng := func(e string) agentproto.ExecutionProfile { return agentproto.ExecutionProfile{Driver: e} }
	sessions := []agentproto.Session{
		// Needs Attention: pending + error + unread plan ready + unread completed
		{ID: "sess-pending-dev", ProjectID: "proj-kong", Title: "Remote Desktop Performance Optimization", Branch: "perf/rd-hud", UserSelection: eng("claude"), Status: "running", TurnStartedAt: &m33, PendingCount: 1, TopPending: &agentproto.PendingRequestSummary{ID: "req-codesign", Kind: agentproto.PendingRequestCommandExecution, RiskLevel: agentproto.ApprovalRiskHigh}, UpdatedAt: m1},
		{ID: "sess-build-fix", ProjectID: "proj-kong", Title: "修复调度队列卡顿测试回归", Branch: "fix/triage-build", UserSelection: eng("codex"), Status: "error", HasUnread: true, LastError: "go test ./internal/agentsvc failed", UpdatedAt: m15 + 30_000},
		{ID: "@build-pc/sess-err-07", ProjectID: "@build-pc/proj-07", Title: "本地部署小模型的参数建议", UserSelection: eng("codex"), Status: "error", HasUnread: true, UpdatedAt: m15},
		{ID: "sess-unread-done", ProjectID: "proj-kong", Title: "Check Dev Remote Connection", Branch: "main", UserSelection: eng("claude"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{PlanReady: true, Summary: "已完成连接恢复方案：建议保留独立隧道配置并下线旧端口转发。"}, UpdatedAt: m3},
		{ID: "sess-review-pr", ProjectID: "proj-kong", Title: "重构侧边栏拍板流与悬浮操作卡", Branch: "feat/triage-deck", UserSelection: eng("claude"), Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{ChangedFiles: 6, AddedLines: 142, DeletedLines: 38, TestStatus: "passed", Summary: "完成拍板流弹窗、可交互悬浮预览卡与菜单栏迷你审批条，全部单元测试通过。"}, UpdatedAt: m15 + 15_000},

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

		// Recents (idle read)
		{ID: "rec-rollback", ProjectID: "proj-kong", Title: "回滚首句后切换 agent 新建会话", Branch: "main", UserSelection: eng("codex"), Status: "idle", LastReadAt: &read10, UpdatedAt: h1},
		{ID: "rec-appeal", ProjectID: "proj-lab-local", Title: "示例账户设置迁移与确认推进", UserSelection: eng("codex"), Status: "idle", UpdatedAt: h3},
		{ID: "@game/rec-sdk", ProjectID: "@game/proj-sdk", Title: "依赖库升级的兼容性与发布检查", UserSelection: eng("antigravity"), Status: "idle", UpdatedAt: h8},
		{ID: "@game/rec-mono", ProjectID: "@game/proj-mono", Title: "核对仓库上下文是否仅含 Go", UserSelection: eng("codex"), Status: "idle", UpdatedAt: h8 - 3_600_000},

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
			"sess-build-fix": {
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
			"sess-build-fix": {
				StatusKind:   "error",
				StatusTitle:  locales.In("zh-Hans").SidebarPreviewFailed(),
				Snippet:      "同一检查命令连续 4 次未通过: go test ./internal/agentsvc",
				ChangedFiles: 2,
				AddedLines:   24,
				DeletedLines: 19,
				TestStatus:   "failed",
				CanRetry:     true,
				CanSettle:    true,
			},
			"sess-review-pr": {
				StatusKind:   "idle",
				StatusTitle:  locales.In("zh-Hans").SidebarUnreadResult(),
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
	savePNG("sidebar-triage-compact-light.png", host, ShelfState{}, false, 288, 780, func(tt *ui.Tester, ctrl *Controller) {
		clickRoleAtCenter(t, tt, ui.RoleButton, locales.In("zh-Hans").SidebarRowsCompact())
	})
	savePNG("sidebar-triage-compact-dark.png", host, ShelfState{}, true, 288, 780, func(tt *ui.Tester, ctrl *Controller) {
		clickRoleAtCenter(t, tt, ui.RoleButton, locales.In("zh-Hans").SidebarRowsCompact())
	})
	savePNG("sidebar-triage-running-light.png", host, ShelfState{}, false, 288, 780, func(tt *ui.Tester, ctrl *Controller) {
		clickRoleAtCenter(t, tt, ui.RoleTab, locales.In("zh-Hans").SidebarFilterRunning())
		if !tt.HasText("订单结算状态同步核对") {
			t.Fatalf("expected running child directly visible in Running tab; texts=%v", tt.Texts())
		}
		if tt.HasText("代号：样例") || tt.HasText("样例历史子任务 #1") {
			t.Fatalf("expected parent folder and idle children omitted in Running tab; texts=%v", tt.Texts())
		}
	})
	savePNG("sidebar-triage-project-light.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject}}, false, 288, 780, nil)
	savePNG("sidebar-triage-project-dark.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject}}, true, 288, 780, nil)
	savePNG("sidebar-triage-project-hide-idle-compact-light.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject, CompactRows: true, HideIdle: true}}, false, 288, 780, nil)
	savePNG("sidebar-triage-project-hide-idle-compact-dark.png", host, ShelfState{Triage: DesktopTriageState{GroupMode: SidebarGroupByProject, CompactRows: true, HideIdle: true}}, true, 288, 780, nil)
	savePNG("sidebar-triage-status-hide-idle-light.png", host, ShelfState{Triage: DesktopTriageState{HideIdle: true}}, false, 288, 780, nil)
	savePNG("sidebar-triage-attention-hover-light.png", host, ShelfState{}, false, 680, 780, func(tt *ui.Tester, ctrl *Controller) {
		clickRoleAtCenter(t, tt, ui.RoleTab, locales.In("zh-Hans").SidebarFilterAttention())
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
	savePNG("decision-deck-error-light.png", host, ShelfState{}, false, 860, 680, func(tt *ui.Tester, ctrl *Controller) {
		ctrl.OpenDecisionDeck()
		ctrl.palette.DecisionDeck.SelectedID = "sess-build-fix"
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
			{ID: "sess-retry", ProjectID: "proj-1", Title: "Retry Build Failure", Status: "error", HasUnread: true, UpdatedAt: t2},
			{ID: "sess-err", ProjectID: "proj-1", Title: "Compile Failure", Status: "error", HasUnread: true, UpdatedAt: t1},
			{ID: "sess-plan", ProjectID: "proj-1", Title: "Plan Triage Spec", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{PlanReady: true, ChangedFiles: 2, AddedLines: 50, DeletedLines: 10, TestStatus: "passed"}, UpdatedAt: t3},
			{ID: "sess-unread", ProjectID: "proj-1", Title: "Unread Legacy FYI Query", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI, Summary: "Contains Go and Swift files."}, UpdatedAt: t1},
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

	// 1. Default All view keeps sessions in their stable buckets and leaves running pending work in Working drawer;
	// switching to the Attention tab applies structured priority (Pending > Stall > Error > Plan Ready > Unread) and excludes read sessions.
	if _, ok := tt.AccessByRole(ui.RoleButton, "Approve Test Run"); ok {
		t.Fatalf("expected pending running row to stay in collapsed Working drawer in All view; texts=%v", tt.Texts())
	}
	for _, title := range []string{"Retry Build Failure", "Compile Failure", "Plan Triage Spec", "Unread Legacy FYI Query", "Active Primary Work"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, title); !ok {
			t.Fatalf("expected %q in Recents in All view; texts=%v", title, tt.Texts())
		}
	}
	if !tt.HasText(tx.SidebarStatusPlanReady()) {
		t.Fatalf("expected Plan Ready status pill in Recents; texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.SidebarUnreadResult()) {
		t.Fatalf("expected unread legacy FYI session to render %q in Recents; texts=%v", tx.SidebarUnreadResult(), tt.Texts())
	}

	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	bPend, okP := tt.AccessByRole(ui.RoleButton, "Approve Test Run")
	bRetry, okL := tt.AccessByRole(ui.RoleButton, "Retry Build Failure")
	bErr, okE := tt.AccessByRole(ui.RoleButton, "Compile Failure")
	bPlan, okPlan := tt.AccessByRole(ui.RoleButton, "Plan Triage Spec")
	bUnread, okU := tt.AccessByRole(ui.RoleButton, "Unread Legacy FYI Query")
	if !okP || !okL || !okE || !okPlan || !okU {
		t.Fatalf("missing attention session buttons; ok=%v,%v,%v,%v,%v texts=%v", okP, okL, okE, okPlan, okU, tt.Texts())
	}
	if !(bPend.Bounds.Y < bErr.Bounds.Y && bErr.Bounds.Y < bRetry.Bounds.Y && bRetry.Bounds.Y < bPlan.Bounds.Y && bPlan.Bounds.Y < bUnread.Bounds.Y) {
		t.Fatalf("unexpected structured Y order pend=%.1f err=%.1f retry=%.1f plan=%.1f unread=%.1f",
			bPend.Bounds.Y, bErr.Bounds.Y, bRetry.Bounds.Y, bPlan.Bounds.Y, bUnread.Bounds.Y)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Active Primary Work"); ok {
		t.Fatalf("expected read session excluded from Attention tab; texts=%v", tt.Texts())
	}

	// 2. Hover pending row -> card shows Risk Pill + inline action buttons.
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

func TestHoverCardRendersLatestReplyAsMarkdown(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	const title = "示例服务器流量统计异常排查"
	longReply := strings.Repeat("**先说明计算方式**：示例机网卡上的收发都会统计，所以“内容量”约为账单的一半。\n\n", 20)
	host := &testHost{
		motion:   int(kit.MotionOff),
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{{ID: "sess-md", ProjectID: "proj-1", Title: title, Status: "idle", HasUnread: true, UpdatedAt: t1}},
		previews: map[string]SessionPreview{
			"sess-md": {
				StatusKind:      "plan_ready",
				StatusTitle:     locales.In("zh-Hans").SidebarStatusPlanReady(),
				Snippet:         "**先说明计算方式**：示例机网卡上的收发都会统计，所以“内容量”约为账单的一半。 **先说明计算方式**：…",
				SnippetMarkdown: longReply,
				CanSettle:       true,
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

	row, ok := tt.AccessByRole(ui.RoleButton, title)
	if !ok {
		t.Fatalf("missing session row; texts=%v", tt.Texts())
	}
	tt.Move(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Frame()
	shelves.HoverCard.Since = time.Now().Add(-time.Second)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RolePopup, title)
	if !ok {
		t.Fatalf("missing hover card; texts=%v", tt.Texts())
	}
	if !tt.HasText("先说明计算方式") {
		t.Fatalf("expected the reply text on the card; texts=%v", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "**") {
			t.Fatalf("hover card must render Markdown rather than its markers; texts=%v", tt.Texts())
		}
	}
	// Twenty paragraphs would need several hundred points unclamped; the card
	// keeps its three-line preview budget.
	if card.Bounds.H > 260 {
		t.Fatalf("hover card grew past its preview budget: height=%.1f", card.Bounds.H)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarHoverOpen()); !ok {
		t.Fatalf("hover card actions must still render below the Markdown preview; texts=%v", tt.Texts())
	}
	if renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, "sidebar-hover-card-markdown.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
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
			{ID: "sess-2", ProjectID: "proj-1", Title: "Retry Recovery Task", Status: "error", HasUnread: true, UpdatedAt: t2},
			{ID: "sess-3", ProjectID: "proj-1", Title: "Review Deliverable Task", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{PlanReady: true, ChangedFiles: 3, AddedLines: 96, DeletedLines: 18, TestStatus: "passed", Summary: "Ready for final check"}, UpdatedAt: t3},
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
				StatusKind:  "error",
				StatusTitle: locales.In("zh-Hans").SidebarPreviewFailed(),
				Snippet:     "go test failed 3 times",
				CanRetry:    true,
				CanSettle:   true,
			},
			"sess-3": {
				StatusKind:   "plan_ready",
				StatusTitle:  locales.In("zh-Hans").SidebarStatusPlanReady(),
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

	// 1. Sidebar does not render a Decision Deck button (All or Attention tab); open Deck directly.
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DecisionDeckTitle()); ok {
		t.Fatal("expected no Decision Deck button in sidebar All view")
	}
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DecisionDeckTitle()); ok {
		t.Fatal("expected no Decision Deck button in sidebar Attention tab")
	}
	ctrl.OpenDecisionDeck()
	tt.Frame()
	if !ctrl.DecisionDeckOpen() {
		t.Fatal("expected Decision Deck open")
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
	if !tt.HasText("Retry Recovery Task") || !tt.HasText("2 / 3") {
		t.Fatalf("expected Right to move to 2 / 3 Retry Recovery Task; texts=%v", tt.Texts())
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !tt.HasText("Approval Card Task") || !tt.HasText("1 / 3") {
		t.Fatalf("expected Left to return to 1 / 3 Approval Card Task; texts=%v", tt.Texts())
	}

	// 4. Steer note + N declines & redirects and auto-advances to Retry Recovery Task (1 / 2).
	ctrl.palette.DecisionDeck.SteerDraft = "skip integration tag"
	tt.Frame()
	tt.Key(0, ui.KeyN)
	tt.Frame()
	if len(host.quickResponds) != 1 || host.quickResponds[0].Action != "decline" || host.quickResponds[0].SteerNote != "skip integration tag" {
		t.Fatalf("expected N to deny & steer, got %+v", host.quickResponds)
	}
	if !tt.HasText("Retry Recovery Task") || !tt.HasText("1 / 2") {
		t.Fatalf("expected auto-advance to 1 / 2 Retry Recovery Task; texts=%v", tt.Texts())
	}

	// 5. Switch model & retry on the failed card, then advance with J to Review card.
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

type globalCompactTestHost struct {
	*testHost
	phoneRoot bool
}

func (h *globalCompactTestHost) UsesPhoneSessionRoot() bool { return h.phoneRoot }

func (h *globalCompactTestHost) MatchingSessions(query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []agentproto.Session
	for _, sess := range h.sessions {
		if q == "" || strings.Contains(strings.ToLower(sess.Title), q) {
			out = append(out, sess)
		}
	}
	return out
}

func TestSidebarGlobalCompactAppliesToSearchDrawersAndDesktopOnly(t *testing.T) {
	now := time.Now()
	tRun := now.Add(-1 * time.Minute).UnixMilli()
	tRecent := now.Add(-2 * time.Minute).UnixMilli()
	tOlder := now.Add(-10 * 24 * time.Hour).UnixMilli()
	tSettled := now.Add(-3 * time.Minute).UnixMilli()

	host := &globalCompactTestHost{
		testHost: &testHost{
			motion:   int(kit.MotionOff),
			projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
			sessions: []agentproto.Session{
				{ID: "sess-work", ProjectID: "proj-1", Title: "Drawer Working Task", Status: "running", TurnStartedAt: &tRun, UpdatedAt: tRun},
				{ID: "sess-sched", ProjectID: "proj-1", Title: "Drawer Scheduled Task", Status: "idle", ScheduledTaskID: "sched-1", UpdatedAt: tRecent},
				{ID: "sess-old", ProjectID: "proj-1", Title: "Drawer Older Task", Status: "idle", UpdatedAt: tOlder},
				{ID: "sess-settled", ProjectID: "proj-1", Title: "Drawer Settled Task", Status: "idle", SettledAt: &tSettled, UpdatedAt: tSettled},
			},
		},
	}

	shelves := ShelfState{
		WorkingExpanded:   true,
		ScheduledExpanded: true,
		OlderExpanded:     true,
		SettledExpanded:   true,
	}
	searchQuery := ""
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, &searchQuery)
	tx := locales.In("zh-Hans")

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 900)
	tt.Frame()

	mustBounds := func(label string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing button %q; texts=%v", label, tt.Texts())
		}
		return info.Bounds
	}

	fullWorkH := mustBounds("Drawer Working Task").H
	fullSchedH := mustBounds("Drawer Scheduled Task").H
	fullOldH := mustBounds("Drawer Older Task").H
	settledH := mustBounds("Drawer Settled Task").H

	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarRowsCompact())
	if h := mustBounds("Drawer Working Task").H; h >= fullWorkH {
		t.Fatalf("expected Working drawer compact height %.1f < %.1f", h, fullWorkH)
	}
	if h := mustBounds("Drawer Scheduled Task").H; h >= fullSchedH {
		t.Fatalf("expected Scheduled drawer compact height %.1f < %.1f", h, fullSchedH)
	}
	if h := mustBounds("Drawer Older Task").H; h >= fullOldH {
		t.Fatalf("expected Older drawer compact height %.1f < %.1f", h, fullOldH)
	}
	if h := mustBounds("Drawer Settled Task").H; h != settledH {
		t.Fatalf("expected Settled drawer height unchanged %.1f != %.1f", h, settledH)
	}

	// Verify Search results also follow global compact rows vs expanded rows.
	searchQuery = "Drawer Scheduled"
	tt.Frame()
	compactSearchH := mustBounds("Drawer Scheduled Task").H
	if compactSearchH >= fullSchedH {
		t.Fatalf("expected search row compact height %.1f < %.1f", compactSearchH, fullSchedH)
	}

	// Verify Phone layout hides header toggle and ignores desktop CompactRows.
	searchQuery = ""
	host.phoneRoot = true
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarRowsComfortable()); ok {
		t.Fatal("expected phone sidebar header to omit desktop density toggle")
	}
	if h := mustBounds("Drawer Scheduled Task").H; h <= compactSearchH {
		t.Fatalf("expected phone rows to ignore CompactRows, got %.1f <= %.1f", h, compactSearchH)
	}
}

func TestSidebarRunningTabFlattensRunningChildWithoutFolder(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	t2 := now.Add(-2 * time.Minute).UnixMilli()
	t3 := now.Add(-3 * time.Minute).UnixMilli()
	pinTs := now.Add(-24 * time.Hour).UnixMilli()

	host := &testHost{
		motion: int(kit.MotionOff),
		projects: []agentproto.Project{
			{ID: "proj-kong", Name: "Kong"},
			{ID: "proj-p1", Name: "P1"},
			{ID: "proj-p1-remote", Name: "p1-remote"},
		},
		sessions: []agentproto.Session{
			{ID: "sess-standalone", ProjectID: "proj-kong", Title: "Standalone Running Task", Status: "running", TurnStartedAt: &t1, UpdatedAt: t1},
			{ID: "parent-omega", ProjectID: "proj-p1", Title: "代号：样例", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "1", UpdatedAt: t3},
			{ID: "child-run-1", ProjectID: "proj-p1-remote", Title: "P1 项目现状梳理", Status: "running", TurnStartedAt: &t2, UpdatedAt: t2, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
			{ID: "child-run-2", ProjectID: "proj-p1", Title: "订单结算状态同步核对", Status: "running", TurnStartedAt: &t3, UpdatedAt: t3, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
			{ID: "child-idle-1", ProjectID: "proj-p1", Title: "Idle Child 1", Status: "idle", UpdatedAt: t3 - 10_000, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
			{ID: "child-idle-2", ProjectID: "proj-p1", Title: "Idle Child 2", Status: "idle", UpdatedAt: t3 - 20_000, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
			{ID: "child-idle-3", ProjectID: "proj-p1", Title: "Idle Child 3", Status: "idle", UpdatedAt: t3 - 30_000, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))
	tx := locales.In("zh-Hans")
	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 900)
	tt.Frame()

	// Top Running tab pill counts all 3 distinct running sessions across standalone + folder children.
	runTab, okTab := tt.AccessByRole(ui.RoleTab, tx.SidebarFilterRunning())
	if !okTab {
		t.Fatalf("missing Running tab; texts=%v", tt.Texts())
	}
	if !tt.HasText("3") {
		t.Fatalf("expected Running tab badge count 3, tab=%+v texts=%v", runTab, tt.Texts())
	}

	assertRunningOnly := func(modeLabel string) {
		t.Helper()
		for _, want := range []string{"Standalone Running Task", "P1 项目现状梳理", "订单结算状态同步核对"} {
			if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
				t.Fatalf("%s: expected running session %q rendered; texts=%v", modeLabel, want, tt.Texts())
			}
		}
		for _, forbidden := range []string{"代号：样例", "Idle Child 1", "Idle Child 2", "Idle Child 3"} {
			if _, ok := tt.AccessByRole(ui.RoleButton, forbidden); ok {
				t.Fatalf("%s: expected folder/idle session %q omitted in Running tab; texts=%v", modeLabel, forbidden, tt.Texts())
			}
		}
		if tt.HasText(tx.SidebarFamilyChildrenCount(5)) {
			t.Fatalf("%s: expected no folder children bar in Running tab; texts=%v", modeLabel, tt.Texts())
		}
	}

	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterRunning())
	assertRunningOnly("status-mode")

	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByProject())
	assertRunningOnly("project-mode")
	for _, projName := range []string{"Kong", "P1", "p1-remote"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, projName); !ok {
			t.Fatalf("project-mode: expected project header %q for running child; texts=%v", projName, tt.Texts())
		}
	}
}

func TestSidebarHideIdleToggleAcrossStatusProjectAndFamilies(t *testing.T) {
	now := time.Now()
	t1 := now.Add(-1 * time.Minute).UnixMilli()
	t2 := now.Add(-2 * time.Minute).UnixMilli()
	t3 := now.Add(-3 * time.Minute).UnixMilli()
	t4 := now.Add(-4 * time.Minute).UnixMilli()
	pinTs := now.Add(-10 * time.Minute).UnixMilli()
	recentReadTs := now.Add(-10 * time.Minute).UnixMilli()
	olderTs := now.Add(-48 * time.Hour).UnixMilli()
	settledTs := now.Add(-5 * time.Minute).UnixMilli()

	host := &globalCompactTestHost{
		testHost: &testHost{
			motion:  int(kit.MotionOff),
			pending: map[string]int{"sess-pending": 1},
			projects: []agentproto.Project{
				{ID: "proj-kong", Name: "Kong"},
				{ID: "proj-p1", Name: "P1"},
				{ID: "proj-p1-remote", Name: "p1-remote"},
				{ID: "proj-active-fam", Name: "ActiveFamily"},
				{ID: "proj-idle", Name: "IdleOnlyRepo"},
			},
			sessions: []agentproto.Session{
				// Attention + Working sessions in Kong (8 focused total, including unread with legacy FYI tier)
				{ID: "sess-pending", ProjectID: "proj-kong", Title: "Pending Question Task", Status: "running", TurnStartedAt: &t4, PendingCount: 1, UpdatedAt: t4},
				{ID: "sess-stalled", ProjectID: "proj-kong", Title: "Stalled Approval Task", Status: "running", TurnStartedAt: &t3, BackgroundTaskCount: 1, BackgroundTaskStalledSinceMs: t3, UpdatedAt: t3},
				{ID: "sess-err", ProjectID: "proj-kong", Title: "Unread Failed Task", Status: "error", HasUnread: true, UpdatedAt: t2},
				{ID: "sess-unread", ProjectID: "proj-kong", Title: "Unread Completed Task", Status: "idle", HasUnread: true, UpdatedAt: t1},
				{ID: "sess-fyi", ProjectID: "proj-kong", Title: "Unread Legacy FYI Note", Status: "idle", HasUnread: true, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI}, UpdatedAt: t1 - 1000},
				{ID: "sess-run", ProjectID: "proj-kong", Title: "Steady Running Turn", Status: "running", TurnStartedAt: &t1, UpdatedAt: t1},
				{ID: "sess-pin-run", ProjectID: "proj-kong", Title: "Pinned Running Task", Status: "running", TurnStartedAt: &t2, PinnedAt: &pinTs, PinOrderKey: "1", UpdatedAt: t2},
				{ID: "sess-sched-run", ProjectID: "proj-kong", Title: "Scheduled Running Task", Status: "running", TurnStartedAt: &t3, ScheduledTaskID: "sched-run", UpdatedAt: t3},

				// Idle / Older / Settled sessions in Kong. Recently read stays visible; the rest hide when HideIdle is ON.
				{ID: "sess-pin-idle", ProjectID: "proj-kong", Title: "Pinned Idle Focus", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "2", UpdatedAt: t2},
				{ID: "sess-sched-idle", ProjectID: "proj-kong", Title: "Scheduled Idle Task", Status: "idle", ScheduledTaskID: "sched-idle", UpdatedAt: t3},
				{ID: "sess-recent-idle", ProjectID: "proj-kong", Title: "Idle Read Recent", Status: "idle", LastReadAt: &recentReadTs, UpdatedAt: t2},
				{ID: "sess-older-idle", ProjectID: "proj-kong", Title: "Older Idle Task", Status: "idle", UpdatedAt: olderTs},
				{ID: "sess-settled", ProjectID: "proj-kong", Title: "Settled Idle Task", Status: "idle", SettledAt: &settledTs, UpdatedAt: settledTs},

				// Idle parent in P1 with running & attention children in p1-remote + idle child in P1
				{ID: "parent-omega", ProjectID: "proj-p1", Title: "Idle Parent Folder", Status: "idle", PinnedAt: &pinTs, PinOrderKey: "3", UpdatedAt: t3},
				{ID: "child-p1-run", ProjectID: "proj-p1-remote", Title: "Promoted Running Child", Status: "running", TurnStartedAt: &t2, UpdatedAt: t2, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
				{ID: "child-p1-attn", ProjectID: "proj-p1-remote", Title: "Promoted Error Child", Status: "error", HasUnread: true, UpdatedAt: t1, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},
				{ID: "child-p1-idle", ProjectID: "proj-p1", Title: "Idle Folder Child", Status: "idle", UpdatedAt: t4, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "parent-omega"}},

				// Active parent in ActiveFamily with 1 attention child, 1 running child, and 1 idle child
				{ID: "active-fam-parent", ProjectID: "proj-active-fam", Title: "Active Family Parent", Status: "running", TurnStartedAt: &t1, UpdatedAt: t1},
				{ID: "active-fam-child-attn", ProjectID: "proj-active-fam", Title: "Active Family Attention Child", Status: "idle", HasUnread: true, UpdatedAt: t2, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "active-fam-parent"}},
				{ID: "active-fam-child-run", ProjectID: "proj-active-fam", Title: "Active Family Running Child", Status: "running", TurnStartedAt: &t3, UpdatedAt: t3, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "active-fam-parent"}},
				{ID: "active-fam-child-idle", ProjectID: "proj-active-fam", Title: "Active Family Idle Child", Status: "idle", UpdatedAt: t4, Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "active-fam-parent"}},

				// Project with only idle / older / settled sessions
				{ID: "idle-only-recent", ProjectID: "proj-idle", Title: "Idle Repo Recent", Status: "idle", UpdatedAt: t2},
				{ID: "idle-only-older", ProjectID: "proj-idle", Title: "Idle Repo Older", Status: "idle", UpdatedAt: olderTs},
				{ID: "idle-only-settled", ProjectID: "proj-idle", Title: "Idle Repo Settled", Status: "idle", SettledAt: &settledTs, UpdatedAt: settledTs},
			},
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

	// 1. Verify header placement: immediately left of density toggle, same Y, search box keeps positive width.
	bHideIdle, okHide := tt.AccessByRole(ui.RoleButton, tx.SidebarHideIdleEnable())
	bDensity, okDens := tt.AccessByRole(ui.RoleButton, tx.SidebarRowsCompact())
	bSearch, okSearch := tt.AccessByRole(ui.RoleTextField, tx.SidebarSearchLabel())
	if !okHide || !okDens || !okSearch {
		t.Fatalf("missing header controls hideIdle=%v density=%v search=%v texts=%v", okHide, okDens, okSearch, tt.Texts())
	}
	if bHideIdle.Bounds.Y != bDensity.Bounds.Y || bHideIdle.Bounds.X+bHideIdle.Bounds.W > bDensity.Bounds.X {
		t.Fatalf("expected hide-idle toggle immediately left of density toggle on same row; hide=%+v density=%+v",
			bHideIdle.Bounds, bDensity.Bounds)
	}
	if bSearch.Bounds.W < 40 {
		t.Fatalf("expected search field to retain usable width at 288px, got %.1f", bSearch.Bounds.W)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAddProject()); ok {
		t.Fatalf("expected sidebar header add-project button removed; texts=%v", tt.Texts())
	}

	// 2. Turn HideIdle ON in Status mode: verifies attention, recently read, and expanded working sessions shown;
	// older/settled sessions hidden; idle parents dropped with active children promoted; active parent drops idle siblings.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarHideIdleEnable())
	if !ctrl.shelves.Triage.HideIdle {
		t.Fatal("expected HideIdle enabled after header toggle click")
	}

	bAttnHdr, okAttnHdr := tt.AccessByRole(ui.RoleButton, "Pending Question Task")
	recHdrRect, okRecHdr := tt.Find(tx.SidebarRecentsShelf())
	bWorkHdr := tt.HasText(tx.SidebarWorkingShelf())
	if !okAttnHdr || !okRecHdr || !bWorkHdr {
		t.Fatalf("expected attention rows, Recents shelf, and expanded Working shelf in HideIdle status mode; okAttn=%v okRec=%v hasWork=%v texts=%v",
			okAttnHdr, okRecHdr, bWorkHdr, tt.Texts())
	}
	for _, want := range []string{
		"Pending Question Task",
		"Stalled Approval Task",
		"Unread Failed Task",
		"Unread Completed Task",
		"Unread Legacy FYI Note",
		"Idle Read Recent",
		"Promoted Error Child",
		"Steady Running Turn",
		"Pinned Running Task",
		"Scheduled Running Task",
		"Promoted Running Child",
		"Active Family Parent",
		"Active Family Attention Child",
		"Active Family Running Child",
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("status HideIdle: expected %q visible; texts=%v", want, tt.Texts())
		}
	}
	for _, forbidden := range []string{
		"Pinned Idle Focus",
		"Scheduled Idle Task",
		"Older Idle Task",
		"Settled Idle Task",
		"Idle Parent Folder",
		"Idle Folder Child",
		"Active Family Idle Child",
		"Idle Repo Recent",
		"Idle Repo Older",
		"Idle Repo Settled",
		tx.SidebarPinnedShelf(),
		tx.SidebarScheduledShelf(),
		tx.SidebarOlderShelf(),
		tx.SidebarSettledShelf(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, forbidden); ok {
			t.Fatalf("status HideIdle: expected %q button hidden; texts=%v", forbidden, tt.Texts())
		}
		if tt.HasText(forbidden) {
			t.Fatalf("status HideIdle: expected %q text hidden; texts=%v", forbidden, tt.Texts())
		}
	}
	// ActiveFamily should retain only its 2 focused children (dropping Active Family Idle Child).
	if !tt.HasText(tx.SidebarFamilyChildrenCount(2)) || tt.HasText(tx.SidebarFamilyChildrenCount(3)) {
		t.Fatalf("expected ActiveFamily folder to count 2 focused children, not 3; texts=%v", tt.Texts())
	}
	// Running items should render below attention items without duplicating ActiveFamily.
	bSteadyRun, _ := tt.AccessByRole(ui.RoleButton, "Steady Running Turn")
	bActiveFam, _ := tt.AccessByRole(ui.RoleButton, "Active Family Parent")
	if bActiveFam.Bounds.Y >= bSteadyRun.Bounds.Y || bAttnHdr.Bounds.Y >= bSteadyRun.Bounds.Y {
		t.Fatalf("expected Attention (incl. ActiveFamily) above Working; attn=%.1f fam=%.1f run=%.1f",
			bAttnHdr.Bounds.Y, bActiveFam.Bounds.Y, bSteadyRun.Bounds.Y)
	}
	bRecentRead, okRecentRead := tt.AccessByRole(ui.RoleButton, "Idle Read Recent")
	if !okRecentRead || recHdrRect.Y >= bRecentRead.Bounds.Y || bRecentRead.Bounds.Y >= bSteadyRun.Bounds.Y {
		t.Fatalf("expected recently read row between Recents and Working rows; ok=%v recHdr=%.1f row=%.1f run=%.1f",
			okRecentRead, recHdrRect.Y, bRecentRead.Bounds.Y, bSteadyRun.Bounds.Y)
	}

	// 3. Switch to Project-group mode with HideIdle ON: active and recently read projects remain, all-idle & Older/Settled
	// hidden, promoted child moves to its own project, and Kong reports the filtered count.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByProject())
	for _, wantProj := range []string{"Kong", "p1-remote", "ActiveFamily"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, wantProj); !ok {
			t.Fatalf("project HideIdle: expected project %q visible; texts=%v", wantProj, tt.Texts())
		}
	}
	for _, hiddenProj := range []string{"P1", "IdleOnlyRepo", tx.SidebarOlderShelf(), tx.SidebarSettledShelf()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, hiddenProj); ok {
			t.Fatalf("project HideIdle: expected %q hidden; texts=%v", hiddenProj, tt.Texts())
		}
	}
	if !tt.HasText("9") {
		t.Fatalf("project HideIdle: expected Kong header count 9 (not unfiltered count); texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Promoted Running Child"); !ok {
		t.Fatalf("project HideIdle: expected promoted child under p1-remote; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Idle Read Recent"); !ok {
		t.Fatalf("project HideIdle: expected recently read session to remain visible; texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{"Idle Parent Folder", "Active Family Idle Child", "Idle Repo Recent"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, forbidden); ok {
			t.Fatalf("project HideIdle: expected idle row %q hidden; texts=%v", forbidden, tt.Texts())
		}
	}

	// 4. Turning HideIdle ON from Running or Attention tab switches Filter back to DesktopFilterAll.
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarGroupByStatus())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarHideIdleDisable())
	if ctrl.shelves.Triage.HideIdle {
		t.Fatal("expected HideIdle disabled after clicking active toggle")
	}
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterRunning())
	if ctrl.shelves.Triage.Filter != DesktopFilterRunning {
		t.Fatalf("expected Running filter before toggle, got %v", ctrl.shelves.Triage.Filter)
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarHideIdleEnable())
	if !ctrl.shelves.Triage.HideIdle || ctrl.shelves.Triage.Filter != DesktopFilterAll {
		t.Fatalf("expected enabling HideIdle from Running tab to reset Filter=All, got hideIdle=%v filter=%v",
			ctrl.shelves.Triage.HideIdle, ctrl.shelves.Triage.Filter)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Pending Question Task"); !ok {
		t.Fatalf("expected attention session immediately visible after enabling HideIdle from Running tab; texts=%v", tt.Texts())
	}

	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarHideIdleDisable())
	clickRoleAtCenter(t, tt, ui.RoleTab, tx.SidebarFilterAttention())
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarHideIdleEnable())
	if !ctrl.shelves.Triage.HideIdle || ctrl.shelves.Triage.Filter != DesktopFilterAll {
		t.Fatalf("expected enabling HideIdle from Attention tab to reset Filter=All, got hideIdle=%v filter=%v",
			ctrl.shelves.Triage.HideIdle, ctrl.shelves.Triage.Filter)
	}

	// 5. Quick Palette includes cmd-toggle-hide-idle and toggles HideIdle.
	capturePalette = true
	tt.Frame()
	capturePalette = false
	var toggleHideIdleCmd *PaletteEntry
	for i := range paletteEntries {
		if paletteEntries[i].Key == "cmd-toggle-hide-idle" {
			toggleHideIdleCmd = &paletteEntries[i]
			break
		}
	}
	if toggleHideIdleCmd == nil {
		t.Fatalf("expected cmd-toggle-hide-idle in quick palette commands; got %+v", paletteEntries)
	}
	if toggleHideIdleCmd.Title != tx.SidebarHideIdleDisable() {
		t.Fatalf("expected palette command title %q while HideIdle active, got %q", tx.SidebarHideIdleDisable(), toggleHideIdleCmd.Title)
	}
	toggleHideIdleCmd.Run()
	tt.Frame()
	if ctrl.shelves.Triage.HideIdle {
		t.Fatal("expected cmd-toggle-hide-idle to disable HideIdle")
	}
	capturePalette = true
	tt.Frame()
	capturePalette = false
	for _, e := range paletteEntries {
		if e.Key == "cmd-toggle-hide-idle" {
			if e.Title != tx.SidebarHideIdleEnable() {
				t.Fatalf("expected palette command title %q while HideIdle inactive, got %q", tx.SidebarHideIdleEnable(), e.Title)
			}
			e.Run()
			break
		}
	}
	tt.Frame()
	if !ctrl.shelves.Triage.HideIdle {
		t.Fatal("expected cmd-toggle-hide-idle to enable HideIdle")
	}

	// 6. Phone layout omits the desktop toggle and ignores HideIdle.
	host.phoneRoot = true
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarHideIdleEnable()); ok {
		t.Fatal("expected phone header to omit hide-idle toggle")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarHideIdleDisable()); ok {
		t.Fatal("expected phone header to omit active hide-idle toggle")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Idle Read Recent"); !ok {
		t.Fatalf("expected phone sidebar to ignore HideIdle and still show idle recent sessions; texts=%v", tt.Texts())
	}
	host.phoneRoot = false
	tt.Frame()

	// 7. Empty state when all sessions become idle shows SidebarHideIdleEmpty and reset button restores all sessions.
	for i := range host.sessions {
		host.sessions[i].Status = "idle"
		host.sessions[i].TurnStartedAt = nil
		host.sessions[i].PendingCount = 0
		host.sessions[i].HasUnread = false
		host.sessions[i].LastReadAt = nil
		host.sessions[i].BackgroundTaskCount = 0
		host.sessions[i].BackgroundTaskStalledSinceMs = 0
		host.sessions[i].BackgroundWakeupPending = false
	}
	host.pending = nil
	tt.Frame()
	if !tt.HasText(tx.SidebarHideIdleEmpty()) {
		t.Fatalf("expected HideIdle empty state %q; texts=%v", tx.SidebarHideIdleEmpty(), tt.Texts())
	}
	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarShowAllSessions())
	if ctrl.shelves.Triage.HideIdle || ctrl.shelves.Triage.Filter != DesktopFilterAll {
		t.Fatalf("expected Show All CTA to clear HideIdle and Filter; hideIdle=%v filter=%v",
			ctrl.shelves.Triage.HideIdle, ctrl.shelves.Triage.Filter)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Idle Read Recent"); !ok {
		t.Fatalf("expected Show All CTA to restore idle sessions; texts=%v", tt.Texts())
	}
}

func TestSidebarFocusedBucketsIncludeReadWithinThirtyMinutes(t *testing.T) {
	now := time.Now()
	read29 := now.Add(-29 * time.Minute).UnixMilli()
	read31 := now.Add(-31 * time.Minute).UnixMilli()
	proj := agentproto.Project{ID: "proj-1", Name: "Kong"}
	host := &testHost{
		motion:   int(kit.MotionOff),
		projects: []agentproto.Project{proj},
		sessions: []agentproto.Session{
			{ID: "read-29", ProjectID: proj.ID, Title: "Read 29m", Status: "idle", LastReadAt: &read29, UpdatedAt: read29},
			{ID: "read-31", ProjectID: proj.ID, Title: "Read 31m", Status: "idle", LastReadAt: &read31, UpdatedAt: read31},
			{ID: "read-running", ProjectID: proj.ID, Title: "Read Running", Status: "running", LastReadAt: &read29, UpdatedAt: read29},
		},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}},
		&ShelfState{}, &PaletteState{}, new(string))
	recents := []SessionFamily{
		{Parent: host.sessions[0]},
		{Parent: host.sessions[1]},
		{Parent: host.sessions[2]},
	}

	attention, recentlyRead, running := ctrl.desktopFocusedBuckets(now, nil, nil, recents, nil, nil)
	if len(attention) != 0 {
		t.Fatalf("expected no attention families, got %d", len(attention))
	}
	if len(recentlyRead) != 1 || recentlyRead[0].Parent.ID != "read-29" {
		t.Fatalf("expected only the 29m read session in Recents, got %+v", recentlyRead)
	}
	if len(running) != 1 || running[0].Parent.ID != "read-running" {
		t.Fatalf("expected the running session in Working, got %+v", running)
	}
}

func TestSidebarFocusedBucketsIncludeRecentlyReadFromOlderBucket(t *testing.T) {
	now := time.Now()
	readAt := now.Add(-5 * time.Minute).UnixMilli()
	oldActivity := now.Add(-48 * time.Hour).UnixMilli()
	host := &testHost{
		motion:   int(kit.MotionOff),
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "older-read", ProjectID: "proj-1", Title: "Read From Older", Status: "idle", LastReadAt: &readAt, UpdatedAt: oldActivity},
			{ID: "older-no-read", ProjectID: "proj-1", Title: "No Read From Older", Status: "idle", UpdatedAt: oldActivity},
		},
	}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}},
		&ShelfState{}, &PaletteState{}, new(string))
	older := []SessionFamily{
		{Parent: host.sessions[0]},
		{Parent: host.sessions[1]},
	}

	attention, recentlyRead, running := ctrl.desktopFocusedBuckets(now, nil, nil, nil, nil, older)
	if len(attention) != 0 {
		t.Fatalf("expected no attention families, got %+v", attention)
	}
	if len(recentlyRead) != 1 || recentlyRead[0].Parent.ID != "older-read" {
		t.Fatalf("expected only the recently read older session in Recents, got %+v", recentlyRead)
	}
	if len(running) != 0 {
		t.Fatalf("expected no running families, got %+v", running)
	}
}

func TestStructuredAttentionPriorityAndPlanReadyAndAwaitingInputUI(t *testing.T) {
	now := time.Now()
	tUnread := now.Add(-1 * time.Minute).UnixMilli()
	tPlan := now.Add(-2 * time.Minute).UnixMilli()
	tLegacy := now.Add(-3 * time.Minute).UnixMilli()
	tInput := now.Add(-4 * time.Minute).UnixMilli()
	tApproval := now.Add(-5 * time.Minute).UnixMilli()

	host := &testHost{
		motion:   int(kit.MotionOff),
		pending:  map[string]int{"sess-approval": 1, "sess-input": 1},
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "sess-unread", ProjectID: "proj-1", Title: "Plain Unread", Status: "idle", HasUnread: true, UpdatedAt: tUnread},
			{ID: "sess-legacy-fyi", ProjectID: "proj-1", Title: "Legacy FYI Unread", Status: "idle", HasUnread: true, UpdatedAt: tLegacy, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierFYI}},
			{ID: "sess-legacy-decision", ProjectID: "proj-1", Title: "Legacy Decision Unread", Status: "idle", HasUnread: true, UpdatedAt: tLegacy - 1000, Triage: &agentproto.SessionTriageState{Tier: agentproto.TriageTierDecision}},
			{ID: "sess-plan", ProjectID: "proj-1", Title: "Plan Ready Unread", Status: "idle", HasUnread: true, UpdatedAt: tPlan, Triage: &agentproto.SessionTriageState{PlanReady: true}},
			{ID: "sess-input", ProjectID: "proj-1", Title: "User Input Session", Status: "running", PendingCount: 1, PendingApprovalCount: 0, UpdatedAt: tInput, TopPending: &agentproto.PendingRequestSummary{ID: "req-ask", Kind: agentproto.PendingRequestUserInput, Reason: "Choose mode", CanQuickApprove: false}},
			{ID: "sess-approval", ProjectID: "proj-1", Title: "Approval Session", Status: "running", PendingCount: 1, PendingApprovalCount: 1, UpdatedAt: tApproval, TopPending: &agentproto.PendingRequestSummary{ID: "req-ap", Kind: agentproto.PendingRequestCommandExecution, Command: "go test ./...", CanQuickApprove: true}},
		},
	}

	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &ShelfState{}, &PaletteState{}, new(string))

	queue := ctrl.decisionDeckQueue()
	wantIDs := []string{"sess-approval", "sess-input", "sess-plan", "sess-unread", "sess-legacy-fyi", "sess-legacy-decision"}
	if len(queue) != len(wantIDs) {
		t.Fatalf("decisionDeckQueue len = %d, want %d; got=%v", len(queue), len(wantIDs), queue)
	}
	for i, wantID := range wantIDs {
		if queue[i].ID != wantID {
			t.Fatalf("decisionDeckQueue[%d] = %q, want %q", i, queue[i].ID, wantID)
		}
	}

	recents := make([]SessionFamily, 0, len(host.sessions))
	for _, s := range host.sessions {
		recents = append(recents, SessionFamily{Parent: s})
	}
	attn := ctrl.desktopAttentionFamilies(nil, nil, recents, nil)
	if len(attn) != len(wantIDs) {
		t.Fatalf("desktopAttentionFamilies len = %d, want %d", len(attn), len(wantIDs))
	}
	for i, wantID := range wantIDs {
		if attn[i].Parent.ID != wantID {
			t.Fatalf("desktopAttentionFamilies[%d] = %q, want %q", i, attn[i].Parent.ID, wantID)
		}
	}

	tx := locales.In("zh-Hans")
	ttSidebar := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 288, 760)
	ttSidebar.Frame()
	clickRoleAtCenter(t, ttSidebar, ui.RoleTab, tx.SidebarFilterAttention())
	if !ttSidebar.HasText(tx.SidebarStatusAwaitingInput()) {
		t.Fatalf("expected awaiting-input pill %q in Attention tab; texts=%v", tx.SidebarStatusAwaitingInput(), ttSidebar.Texts())
	}
	if !ttSidebar.HasText(tx.SidebarStatusPlanReady()) {
		t.Fatalf("expected plan-ready badge %q in Attention tab; texts=%v", tx.SidebarStatusPlanReady(), ttSidebar.Texts())
	}

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			ctrl.RenderDecisionDeckOverlay(c, tTheme, p, m)
		})
	}, 920, 720)
	ctrl.OpenDecisionDeck()
	ctrl.palette.DecisionDeck.SelectedID = "sess-legacy-decision"
	tt.Frame()
	if !tt.HasText(tx.SidebarUnreadResult()) {
		t.Fatalf("expected legacy-tier unread Decision Deck card to show %q; texts=%v", tx.SidebarUnreadResult(), tt.Texts())
	}

	ctrl.palette.DecisionDeck.SelectedID = "sess-plan"
	tt.Frame()
	if !tt.HasText(tx.SidebarStatusPlanReady()) {
		t.Fatalf("expected plan-ready Decision Deck card to show %q; texts=%v", tx.SidebarStatusPlanReady(), tt.Texts())
	}
}
