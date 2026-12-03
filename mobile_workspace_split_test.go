//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func renderWT2PhoneHarness(a *app, c *ui.Context) {
	a.prefs.Interface.HeaderBehavior = "Hidden"
	a.prefs.Interface.ThreadDetailsOpen = false
	theme, palette, met := a.applyTheme(c)
	a.wsCtrl().UpdateViewportProfile(c)
	bar := c.TitleBar()
	if a.wsCtrl().NavA.PhoneOnSessionList {
		ui.Column(c.Key("wt2-list-page")).Fill().Background(palette.Canvas).Children(func() {
			a.wsCtrl().Sidebar(c, theme, palette, met, max(bar.Height, 54))
		})
		return
	}
	_, winH := c.Size()
	ui.Column(c.Key("wt2-thread-page")).Fill().Background(palette.Canvas).Children(func() {
		a.wsCtrl().RenderPhoneThreadNavBar(c, bar, theme, palette, met, bar.Height)
		a.wsCtrl().RenderPhoneSplitPaneRail(c, theme, palette, met)
		a.wsCtrl().RenderPhoneVerticalCompanionSplit(c, theme, palette, met, 390, max(float32(360), winH-90))
		ui.Box(c.Key("wt2-content")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			a.wsCtrl().WorkspaceLayoutView(c, theme, palette, met, 0, 1)
		})
	})
	a.wsCtrl().RenderPhoneWorkspaceSheet(c, theme, palette, met)
	a.wsCtrl().RenderPhoneSplitOverviewSheet(c, theme, palette, met)
}

func setupWT2GatewayGitAndFS(t *testing.T, a *app, gw *FakeGateway, root, branch string, changed int) {
	t.Helper()
	files := make([]kongrpc.FSGitFileChange, changed)
	for i := 0; i < changed; i++ {
		files[i] = kongrpc.FSGitFileChange{
			Path:      filepath.Join("pkg", "file"+string(rune('a'+i))+".go"),
			Status:    "M",
			Additions: 3,
			Deletions: 1,
		}
	}
	gw.Handle("fs.git_summary", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSGitSummaryInput
		_ = json.Unmarshal(raw, &in)
		base := in.BaseRef
		if base == "" {
			base = "HEAD"
		}
		return kongrpc.FSGitSummaryOutput{
			IsRepo:         true,
			Root:           in.Path,
			Branch:         branch,
			DefaultBranch:  "main",
			EffectiveBase:  base,
			ChangedFiles:   changed,
			TotalAdditions: changed * 3,
			TotalDeletions: changed,
			Files:          files,
		}, nil
	})
	gw.Handle("fs.git_diff", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSGitDiffInput
		_ = json.Unmarshal(raw, &in)
		file := in.File
		if file == "" {
			file = "pkg/filea.go"
		}
		return kongrpc.FSGitDiffOutput{
			IsRepo: true,
			Root:   in.Path,
			Diff:   "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1,2 +1,3 @@\n package demo\n+var mobileWT2 = true\n",
		}, nil
	})
	gw.Handle("fs.list", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSListInput
		_ = json.Unmarshal(raw, &in)
		return kongrpc.FSListOutput{
			Path: in.Path,
			Entries: []kongrpc.FSEntry{
				{Name: "README.md", Path: filepath.Join(in.Path, "README.md"), Size: 42},
			},
		}, nil
	})

	a.chatCtrl().AgentGitSummaryForServer(localServerID, root, "HEAD", true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sum, loading, _ := a.chatCtrl().AgentGitSummaryForServer(localServerID, root, "HEAD", false)
		if !loading && sum.IsRepo {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func findOverviewMiniLeafBounds(tt *ui.Tester, dlgBounds ui.Rect, label string) (ui.Rect, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == label &&
			info.Bounds.Y >= dlgBounds.Y && info.Bounds.H >= 36 {
			return info.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func TestMobileWorkspaceSplitThreadNavBarAndWorkspaceSheet(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, sess, _, sv := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "feat/wt2-branch", 2)

	side, snap, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: sess.ID,
		Title:           "Side question",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tx := a.msg()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true},
	})
	tt.SetTitleBar(ui.TitleBar{Height: 36})
	tt.Frame()

	back, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok || back.Bounds.X > 8 {
		t.Fatalf("expected back button at left edge (X <= 8), got %+v (found=%v)", back.Bounds, ok)
	}
	cleanImg := tt.Image()

	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:      "req-wt2-1",
		Kind:    agentproto.PendingRequestCommandExecution,
		Command: "go test ./internal/ui/workspace",
	}}
	tt.Frame()
	if px := changedPixels(cleanImg, tt.Image(), back.Bounds); px == 0 {
		t.Fatal("expected pending badge dot to render on back button when MobileTotalPendingCount > 0")
	}

	hdrTitle, ok := tt.AccessByRole(ui.RoleButton, sess.Title)
	if !ok {
		t.Fatalf("expected thread nav title button %q", sess.Title)
	}
	hasBranch := false
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "feat/wt2-branch") {
			hasBranch = true
			break
		}
	}
	if !hasBranch {
		t.Fatalf("expected compact subtitle containing branch feat/wt2-branch, got texts=%v", tt.Texts())
	}

	tt.RightClickAt(hdrTitle.Bounds.X+hdrTitle.Bounds.W/2, hdrTitle.Bounds.Y+hdrTitle.Bounds.H/2)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); !ok {
		t.Fatal("right-clicking thread nav title button did not open LayoutPaneActions sheet")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	overflow, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutPaneActions())
	if !ok || overflow.Bounds.W < kit.MinTouchTarget || overflow.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected touch-sized overflow button, got %+v (found=%v)", overflow, ok)
	}
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); !ok {
		t.Fatal("clicking overflow button did not open LayoutPaneActions sheet")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutSplitH()); !ok {
		t.Fatal("expected LayoutSplitH inside overflow pane actions sheet")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	wsPillLabel := tx.MobileWorkspacePillCount(3)
	if _, ok := tt.AccessByRole(ui.RoleButton, wsPillLabel); !ok {
		t.Fatalf("expected workspace pill %q (texts=%v)", wsPillLabel, tt.Texts())
	}
	if err := tt.Click(wsPillLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-workspace-diff-light", tt)
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalWorkspace {
		t.Fatalf("expected ActiveModal=PhoneModalWorkspace, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.MobileWorkspacePill()); !ok {
		t.Fatal("expected Workspace modal dialog to open")
	}
	if a.wsCtrl().PhoneShell.AuxDiffBlockID == "" {
		t.Fatal("expected PhoneWSDiff tab to lazily initialize AuxDiffBlockID")
	}

	if err := tt.Click(tx.MobileWSTabTerminal()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.wsCtrl().PhoneShell.WorkspaceSheetTab != kit.PhoneWSTerminal {
		t.Fatalf("expected WorkspaceSheetTab=PhoneWSTerminal, got %v", a.wsCtrl().PhoneShell.WorkspaceSheetTab)
	}
	wl := a.wsCtrl().EnsureLayout()
	hasTerm := false
	for _, candidate := range wl.Blocks {
		if candidate != nil && candidate.Kind == kit.BlockKindTerminal {
			hasTerm = true
			break
		}
	}
	if !hasTerm {
		t.Fatal("expected PhoneWSTerminal tab to lazily create a terminal block")
	}

	if err := tt.Click(tx.MobileWSTabFiles()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.wsCtrl().PhoneShell.WorkspaceSheetTab != kit.PhoneWSFiles || a.wsCtrl().PhoneShell.AuxFilesBlockID == "" {
		t.Fatalf("expected PhoneWSFiles active with AuxFilesBlockID, tab=%v id=%q",
			a.wsCtrl().PhoneShell.WorkspaceSheetTab, a.wsCtrl().PhoneShell.AuxFilesBlockID)
	}
	if filesBlk := wl.Blocks[a.wsCtrl().PhoneShell.AuxFilesBlockID]; filesBlk == nil || filesBlk.ExplorerRoot != proj.RootPath {
		t.Fatalf("expected explorer block bound to project root %q, got %+v", proj.RootPath, filesBlk)
	}

	if err := tt.Click(tx.MobileWSTabSideChat()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Side question") {
		t.Fatalf("expected existing sidechat title in PhoneWSSideChat tab, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.MobileSideChatInputPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("Quick follow up")
	tt.Frame()
	if a.wsCtrl().PhoneShell.SideChatDraft != "Quick follow up" {
		t.Fatalf("expected SideChatDraft updated, got %q", a.wsCtrl().PhoneShell.SideChatDraft)
	}
	if err := tt.Click(tx.MobileSideChatSend()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.wsCtrl().PhoneShell.SideChatDraft != "" {
		t.Fatalf("expected SideChatDraft cleared on send, got %q", a.wsCtrl().PhoneShell.SideChatDraft)
	}

	if err := tt.Click(tx.MobileSideChatPromote()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	promoted, ok := a.chatCtrl().AgentFindSession(side.ID)
	if !ok || promoted.IsSideChat() || promoted.Lineage.Kind != agentproto.LineageKindRoot || promoted.Lineage.ForkedFromID != sess.ID {
		t.Fatalf("expected sidechat promoted to standalone session, ok=%v sess=%+v", ok, promoted)
	}

	// Verify zh-Hans localization renders cleanly, then restore en and tap Back.
	a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalNone
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("工作区 · 3") && !tt.HasText("工作区 · 2") {
		t.Fatalf("expected zh-Hans workspace pill count in nav bar, texts=%v", tt.Texts())
	}
	a.prefs.Interface.Language = "en"
	tt.Frame()
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("clicking NavBack did not return to phone session list")
	}
}

func TestMobileWorkspaceSplitSyncedRailAndOverviewMap(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, chatBlk, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 0)
	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileSplitOverviewTitle()); ok {
		t.Fatal("split pane rail must stay hidden when only 1 tiled pane exists")
	}

	termID := wl.SplitBlockWithPercent(chatBlk.ID, "horizontal", kit.BlockKindTerminal, 60)
	diffID := wl.SplitBlockWithPercent(termID, "vertical", kit.BlockKindGitChanges, 50)
	if termID == "" || diffID == "" {
		t.Fatalf("failed to create 3-pane split layout: termID=%q diffID=%q", termID, diffID)
	}
	win.FocusedBlockID = chatBlk.ID
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileSplitOverviewTitle()); !ok {
		t.Fatal("expected split pane rail overview button when 3 synced panes exist")
	}
	if err := tt.Click(a.wsCtrl().BlockTitle(tx, wl.Blocks[termID])); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.FocusedBlockID != termID {
		t.Fatalf("tapping rail capsule did not focus terminal %q, got %q", termID, win.FocusedBlockID)
	}

	if err := tt.Click(tx.MobileSplitOverviewTitle()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-split-overview-light", tt)
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalSplitOverview {
		t.Fatalf("expected ActiveModal=PhoneModalSplitOverview, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	dlg, ok := tt.AccessByRole(ui.RoleDialog, tx.MobileSplitOverviewTitle())
	if !ok {
		t.Fatal("expected split overview sheet dialog")
	}

	chatLeaf, okChat := findOverviewMiniLeafBounds(tt, dlg.Bounds, a.wsCtrl().BlockTitle(tx, wl.Blocks[chatBlk.ID]))
	termLeaf, okTerm := findOverviewMiniLeafBounds(tt, dlg.Bounds, a.wsCtrl().BlockTitle(tx, wl.Blocks[termID]))
	diffLeaf, okDiff := findOverviewMiniLeafBounds(tt, dlg.Bounds, a.wsCtrl().BlockTitle(tx, wl.Blocks[diffID]))
	if !okChat || !okTerm || !okDiff {
		t.Fatalf("missing 2D mini tree leaves: chat=%v term=%v diff=%v", okChat, okTerm, okDiff)
	}
	if chatLeaf.X >= termLeaf.X || termLeaf.Y >= diffLeaf.Y {
		t.Fatalf("unexpected 2D mini topology geometry: chat=%+v term=%+v diff=%+v", chatLeaf, termLeaf, diffLeaf)
	}

	tt.ClickAt(diffLeaf.X+diffLeaf.W/2, diffLeaf.Y+diffLeaf.H/2)
	tt.Frame()
	if win.FocusedBlockID != diffID || a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("tapping overview leaf should focus %q and close sheet, got focused=%q modal=%v",
			diffID, win.FocusedBlockID, a.wsCtrl().PhoneShell.ActiveModal)
	}

	// Verify right-panel surface continuity renders the rail even with 1 tiled chat pane.
	wl.CloseBlock(diffID)
	wl.CloseBlock(termID)
	win.FocusedBlockID = chatBlk.ID
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	a.wsCtrl().OpenRightPanelSurfaceInPane(rpID, chatBlk.ID, "diff", "HEAD", nil, nil)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileSplitOverviewTitle()); !ok {
		t.Fatal("expected split rail when owned RightPanel surface exists")
	}
}

func TestMobileWorkspaceSplitVerticalCompanionPinDragAndClose(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 1)
	tx := a.msg()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()

	a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalWorkspace
	a.wsCtrl().PhoneShell.WorkspaceSheetTab = kit.PhoneWSDiff
	tt.Frame()

	if err := tt.Click(tx.MobileVSplitPinTop()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if a.wsCtrl().PhoneShell.SplitTopKind != kit.MobileVSplitDiff {
		t.Fatalf("expected SplitTopKind=MobileVSplitDiff, got %v", a.wsCtrl().PhoneShell.SplitTopKind)
	}
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("expected workspace sheet closed after pinning, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
	if got := a.wsCtrl().PhoneShell.SplitTopPct; got < 0.41 || got > 0.43 {
		t.Fatalf("expected default SplitTopPct ~0.42, got %.3f", got)
	}
	if !tt.HasText(tx.MobileVSplitDiff()) {
		t.Fatalf("expected %q header in vertical companion split", tx.MobileVSplitDiff())
	}

	div, ok := tt.Find(tx.MobileVSplitPinTop())
	if !ok || div.H < 15 {
		t.Fatalf("expected 16pt vertical split divider, got %+v (found=%v)", div, ok)
	}
	cx, cy := div.X+div.W/2, div.Y+div.H/2
	tt.Press(cx, cy)
	tt.Move(cx, cy+160)
	tt.Release(cx, cy+160)
	tt.Frame()
	if got := a.wsCtrl().PhoneShell.SplitTopPct; got < 0.54 || got > 0.551 {
		t.Fatalf("expected downward drag to clamp SplitTopPct at 0.55, got %.3f", got)
	}

	div, ok = tt.Find(tx.MobileVSplitPinTop())
	if !ok {
		t.Fatal("missing divider after downward drag")
	}
	cx, cy = div.X+div.W/2, div.Y+div.H/2
	tt.Press(cx, cy)
	tt.Move(cx, cy-320)
	tt.Release(cx, cy-320)
	tt.Frame()
	if got := a.wsCtrl().PhoneShell.SplitTopPct; got < 0.299 || got > 0.31 {
		t.Fatalf("expected upward drag to clamp SplitTopPct at 0.30, got %.3f", got)
	}

	a.wsCtrl().PhoneShell.SplitTopKind = kit.MobileVSplitDiff
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-vsplit-diff-light", tt)
	a.wsCtrl().PhoneShell.SplitTopKind = kit.MobileVSplitTerminal
	tt.Frame()
	if !tt.HasText(tx.MobileVSplitTerminal()) {
		t.Fatalf("expected %q header in vertical companion split", tx.MobileVSplitTerminal())
	}

	a.wsCtrl().PhoneShell.SplitTopKind = kit.MobileVSplitRemote
	tt.Frame()
	if !tt.HasText(tx.MobileVSplitRemote()) {
		t.Fatalf("expected %q header in vertical companion split", tx.MobileVSplitRemote())
	}

	if err := tt.Click(tx.MobileVSplitCloseTop()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.wsCtrl().PhoneShell.SplitTopKind != kit.MobileVSplitNone {
		t.Fatalf("expected SplitTopKind=MobileVSplitNone after closing, got %v", a.wsCtrl().PhoneShell.SplitTopKind)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileVSplitCloseTop()); ok || tt.HasText(tx.MobileVSplitRemote()) {
		t.Fatal("expected vertical companion split hidden after closing")
	}
}

func TestMobileWorkspaceSplitMotionPinHandoffNoPanic(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	a.motion = 0
	a.prefs.Interface.Motion = 0
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 2)
	tx := a.msg()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 500, 678, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: false},
	})
	tt.SetTitleBar(ui.TitleBar{Height: 36})
	tt.Frame()

	for _, tc := range []struct {
		tab        kit.PhoneWorkspaceSheetTab
		wantSplit  kit.MobileVerticalSplitKind
		otherLabel string
		backLabel  string
	}{
		{tab: kit.PhoneWSTerminal, wantSplit: kit.MobileVSplitTerminal, otherLabel: tx.MobileWSTabDiff(), backLabel: tx.MobileWSTabTerminal()},
		{tab: kit.PhoneWSDiff, wantSplit: kit.MobileVSplitDiff, otherLabel: tx.MobileWSTabTerminal(), backLabel: tx.MobileWSTabDiff()},
	} {
		a.wsCtrl().PhoneShell.SplitTopKind = kit.MobileVSplitNone
		a.wsCtrl().PhoneShell.WorkspaceSheetTab = tc.tab
		a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalWorkspace
		for i := 0; i < 6; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
		if err := tt.Click(tx.MobileVSplitPinTop()); err != nil {
			t.Fatalf("tab=%v click MobileVSplitPinTop: %v", tc.tab, err)
		}
		for i := 0; i < 12; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
		if a.wsCtrl().PhoneShell.SplitTopKind != tc.wantSplit {
			t.Fatalf("tab=%v expected SplitTopKind=%v, got %v", tc.tab, tc.wantSplit, a.wsCtrl().PhoneShell.SplitTopKind)
		}

		// Re-opening the same sheet tab while the split is pinned must also keep a single owner.
		a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalWorkspace
		for i := 0; i < 8; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
		if err := tt.Click(tc.otherLabel); err != nil {
			t.Fatalf("tab=%v click other tab %q: %v", tc.tab, tc.otherLabel, err)
		}
		for i := 0; i < 4; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
		if err := tt.Click(tc.backLabel); err != nil {
			t.Fatalf("tab=%v click back tab %q: %v", tc.tab, tc.backLabel, err)
		}
		for i := 0; i < 4; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
		a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalNone
		for i := 0; i < 8; i++ {
			tt.Advance(32 * time.Millisecond)
			tt.Frame()
		}
	}
}

func TestMobileWorkspaceSheetCloseButtonAndBodyScrollIsolation(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 2)
	tx := a.msg()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false},
	})
	tt.Frame()

	a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalWorkspace
	a.wsCtrl().PhoneShell.WorkspaceSheetTab = kit.PhoneWSFiles
	for i := 0; i < 10; i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalWorkspace {
		t.Fatalf("expected workspace sheet open, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}

	// Explicit close button closes the Workspace sheet cleanly.
	if err := tt.Click(tx.UsageClose()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("expected UsageClose button to dismiss Workspace sheet, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}

	// Re-open sheet: dragging vertically inside the sheet body must NOT dismiss the sheet,
	// whereas dragging from the top grabber/header region MUST dismiss it.
	a.wsCtrl().PhoneShell.ActiveModal = kit.PhoneModalWorkspace
	for i := 0; i < 12; i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	dlg, ok := tt.AccessByRole(ui.RoleDialog, tx.MobileWorkspacePill())
	if !ok {
		t.Fatal("expected Workspace dialog bounds")
	}

	bodyY := dlg.Bounds.Y + 200
	tt.FingerDown(dlg.Bounds.X+dlg.Bounds.W/2, bodyY)
	tt.FingerMove(dlg.Bounds.X+dlg.Bounds.W/2, bodyY+260)
	tt.FingerUp(dlg.Bounds.X+dlg.Bounds.W/2, bodyY+260)
	for i := 0; i < 12; i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalWorkspace {
		t.Fatal("vertical touch drag inside workspace sheet body should not dismiss the sheet")
	}

	hdrY := dlg.Bounds.Y + 20
	tt.FingerDown(dlg.Bounds.X+dlg.Bounds.W/2, hdrY)
	tt.FingerMove(dlg.Bounds.X+dlg.Bounds.W/2, hdrY+280)
	tt.FingerUp(dlg.Bounds.X+dlg.Bounds.W/2, hdrY+280)
	for i := 0; i < 12; i++ {
		tt.Advance(32 * time.Millisecond)
		tt.Frame()
	}
	if a.wsCtrl().PhoneShell.ActiveModal != kit.PhoneModalNone {
		t.Fatalf("dragging workspace sheet header downward should dismiss the sheet, got %v", a.wsCtrl().PhoneShell.ActiveModal)
	}
}

func TestMobileSplitPaneRailAndOverflowCloseSecondaryTerminal(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, chatBlk, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 0)
	tx := a.msg()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()

	termID := wl.SplitBlockWithPercent(chatBlk.ID, "horizontal", kit.BlockKindTerminal, 60)
	diffID := wl.SplitBlockWithPercent(termID, "vertical", kit.BlockKindGitChanges, 50)
	if termID == "" || diffID == "" {
		t.Fatalf("failed to create 3-pane split layout: termID=%q diffID=%q", termID, diffID)
	}
	win.FocusedBlockID = termID

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()

	// Focusing the terminal pane and choosing Close Pane from the thread nav overflow menu
	// must close the terminal pane itself (never the primary chat pane).
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Close Pane is the last destructive action in the scrollable pane sheet. Scroll
	// the sheet until it has a visible area before tapping it.
	if sheet, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); ok {
		cx := sheet.Bounds.X + sheet.Bounds.W/2
		cy := sheet.Bounds.Y + sheet.Bounds.H/2
		for i := 0; i < 6; i++ {
			info, found := tt.AccessByRole(ui.RoleButton, tx.LayoutClosePane())
			if found && info.Bounds.W > 0 && info.Bounds.H > 0 {
				break
			}
			tt.Scroll(cx, cy, 0, 600)
			tt.Frame()
		}
	}
	if err := tt.Click(tx.LayoutClosePane()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if wl.Blocks[termID] != nil {
		t.Fatalf("expected focused secondary terminal %q to close via overflow menu", termID)
	}
	if wl.Blocks[chatBlk.ID] == nil {
		t.Fatal("primary chat pane must remain open when closing secondary terminal")
	}

	// Next, close the remaining diff pane directly via its inline pill close button on the split rail.
	diffTitle := a.wsCtrl().BlockTitle(tx, wl.Blocks[diffID])
	if err := tt.Click(tx.LayoutClosePane() + " " + diffTitle); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if wl.Blocks[diffID] != nil {
		t.Fatalf("expected diff pane %q to close via split rail close button", diffID)
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus to return to primary chat %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
}
