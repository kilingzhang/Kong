//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	browserui "kong/internal/ui/browser"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

func renderWT2PhoneHarness(a *app, c *ui.Context) {
	a.prefs.Interface.ThreadDetailsOpen = false
	theme, palette, met := a.applyTheme(c)
	vp := a.wsCtrl().UpdateViewportProfile(c)
	bar := c.TitleBar()
	if !a.wsCtrl().IsDesktopPlatform() {
		bar = ui.TitleBar{}
	}
	h := a.wsCtrl().TouchControlSize(c, max(float32(bar.Height), met.PaneHeaderHeight))
	shell := ui.Box(c.Key("wt2-phone-shell")).Fill()
	a.wsCtrl().RenderPhoneRootNavigationStack(c, bar, shell, workspace.PhoneRootNavArgs{
		Theme:   theme,
		Pal:     palette,
		Met:     met,
		VP:      vp,
		WindowW: vp.WindowW,
		H:       h,
	})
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

func TestMobileWorkspaceFullScreenPageAndAllSideSplitSurfaces(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, sess, chatBlk, sv := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "feat/wt2-branch", 2)

	readmePath := filepath.Join(proj.RootPath, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Kong Workspace\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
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
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); ok {
		t.Fatal("right-clicking thread nav title button must not open desktop split LayoutPaneActions sheet on mobile")
	}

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
	for _, removed := range []string{
		tx.LayoutSplitH(),
		tx.LayoutSplitV(),
		tx.LayoutSplitTerminal(),
		tx.LayoutOpenFiles(),
		tx.LayoutAddFloat(),
		tx.LayoutSwapNext(),
		tx.LayoutZoom(),
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, removed); ok {
			t.Fatalf("desktop split action %q must not appear inside mobile overflow pane actions sheet", removed)
		}
	}
	for _, want := range []string{tx.AgentSideChatNew(), tx.WorkspaceForceRefreshTooltip(), tx.PaletteTitle()} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("expected %q inside mobile overflow pane actions sheet (texts=%v)", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Verify zh-Hans workspace pill reflects actual open workspace tab count (0 initially even with git changes).
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if !tt.HasText("工作区") || tt.HasText("工作区 · 3") || tt.HasText("工作区 · 2") {
		t.Fatalf("expected plain zh-Hans workspace pill when 0 tabs open, texts=%v", tt.Texts())
	}
	a.prefs.Interface.Language = "en"
	tt.Frame()

	wsPillLabel := tx.MobileWorkspacePill()
	if _, ok := tt.AccessByRole(ui.RoleButton, wsPillLabel); !ok {
		t.Fatalf("expected workspace pill %q (texts=%v)", wsPillLabel, tt.Texts())
	}
	if err := tt.Click(wsPillLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatalf("expected owned RightPanel focused on full-screen Workspace page, rpBlk=%v focused=%q", rpBlk, win.FocusedBlockID)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, wsPillLabel); ok {
		t.Fatal("Thread nav workspace pill must be hidden while standalone full-screen Workspace page is open")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceToggleChangesTooltip()); ok {
		t.Fatal("desktop sidebar toggle button rp-close-panel must not render inside full-screen phone Workspace top bar")
	}
	if backBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack()); !ok || backBtn.Bounds.W < kit.MinTouchTarget || backBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected touch-sized Back button on full-screen Workspace page, got ok=%v %+v", ok, backBtn)
	}
	if !tt.HasText(strconv.Itoa(2)) {
		t.Fatalf("expected changed-file count badge %q on empty Workspace Launcher Diff entry (texts=%v)", "2", tt.Texts())
	}
	for _, want := range []string{
		tx.RpSurfaceBrowser(),
		tx.RpSurfaceTerminal(),
		tx.RpSurfaceFiles(),
		tx.RpSurfaceDiff(),
		tx.RpSurfaceSideChat(),
		tx.RpSurfaceWireInspector(),
		"Side question",
	} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("expected launcher entry %q on full-screen Workspace page (texts=%v)", want, tt.Texts())
		}
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-workspace-launcher-light", tt)

	// Backing out from an empty Workspace launcher closes the empty RightPanel cleanly without showing any split rail.
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.FocusedBlockID != chatBlk.ID || a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatalf("expected Back from empty launcher to close RightPanel and return to chat, focused=%q rp=%v",
			win.FocusedBlockID, a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk))
	}

	// Re-open full-screen Workspace page and exercise Diff, Browser, Terminal, Files -> File Preview, Sidechat & Promote.
	if err := tt.Click(wsPillLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	rpBlk = a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil {
		t.Fatal("expected RightPanel reopened")
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]

	if err := tt.Click(tx.RpSurfaceDiff()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rp.Surfaces) != 1 || rp.Surfaces[0].Kind != workspace.RPKindDiff {
		t.Fatalf("expected Diff surface opened, got %+v", rp.Surfaces)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceToggleChangesTooltip()); ok {
		t.Fatal("rp-close-panel must remain omitted on populated full-screen phone Workspace top bar")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-workspace-diff-light", tt)

	// Open "+" Add Surface sheet and verify side-split entries, diff count badge, and Browser opening.
	if err := tt.Click(tx.RpAddSurfaceTooltip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !rp.AddMenuOpen {
		t.Fatal("expected Add Surface sheet open after tapping +")
	}
	if !tt.HasText("2") {
		t.Fatalf("expected diff count badge in Add Surface sheet, texts=%v", tt.Texts())
	}
	for _, want := range []string{tx.RpSurfaceBrowser(), tx.RpSurfaceTerminal(), tx.RpSurfaceFiles(), tx.RpSurfaceWireInspector(), "Side question"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, want); !ok {
			t.Fatalf("expected %q inside Add Surface sheet (texts=%v)", want, tt.Texts())
		}
	}
	if err := tt.Click(tx.RpSurfaceBrowser()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rp.AddMenuOpen || len(rp.Surfaces) != 2 || rp.Surfaces[1].Kind != workspace.RPKindBrowser {
		t.Fatalf("expected Browser tab opened and Add sheet closed, addOpen=%v surfs=%+v", rp.AddMenuOpen, rp.Surfaces)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.NavForward()); ok {
		t.Fatal("disabled Forward button must stay hidden in mobile Browser bar")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserGo()); !ok {
		t.Fatalf("expected Browser Go button on empty mobile Browser tab (texts=%v)", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "wt2-phone-workspace-browser-light", tt)

	// Verify responsive mobile URL bar collapses Go into Reload + Open External when loaded and draft matches, and switches back when draft is edited.
	page, ok := rp.Surfaces[1].Page.(*browserui.PageSurface)
	if !ok || page == nil {
		t.Fatalf("expected Browser PageSurface on tab, got %T", rp.Surfaces[1].Page)
	}
	page.BrowserURL = "http://localhost:3000"
	page.BrowserDraft = page.BrowserURL
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserGo()); ok {
		t.Fatal("expected Go button to collapse into Reload when URL is committed and unfocused")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserReload()); !ok {
		t.Fatalf("expected Reload button when Browser URL is loaded (texts=%v)", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserOpenExternal()); !ok {
		t.Fatalf("expected Open External button in mobile Browser bar (texts=%v)", tt.Texts())
	}
	page.BrowserDraft = "https://example.com"
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserGo()); !ok {
		t.Fatal("expected Go button to reappear when URL draft differs from loaded URL")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserReload()); ok {
		t.Fatal("expected Reload button to yield to Go when URL draft is edited")
	}
	page.BrowserDraft = page.BrowserURL
	tt.Frame()

	// Open Terminal tab.
	if err := tt.Click(tx.RpAddSurfaceTooltip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.RpSurfaceTerminal()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rp.Surfaces) != 3 || rp.Surfaces[2].Kind != workspace.RPKindTerminal {
		t.Fatalf("expected Terminal tab opened, got %+v", rp.Surfaces)
	}

	// Open Files tab, then open a File Preview tab inside the same RightPanel.
	if err := tt.Click(tx.RpAddSurfaceTooltip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.RpSurfaceFiles()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rp.Surfaces) != 4 || rp.Surfaces[3].Kind != workspace.RPKindFiles {
		t.Fatalf("expected Files tab opened, got %+v", rp.Surfaces)
	}
	a.explorer().OpenFilePreviewFromBlock(rp.Surfaces[3].SubBlockID, proj.RootPath, kit.FilePreviewTarget{Path: readmePath})
	tt.Frame()
	if len(rp.Surfaces) != 5 || rp.Surfaces[4].Kind != workspace.RPKindFile {
		t.Fatalf("expected File Preview tab opened inside RightPanel, got %+v", rp.Surfaces)
	}

	// Close the File tab and verify Reopen Closed Tab inside "+" Add Surface sheet restores it.
	fileSurfID := rp.Surfaces[4].ID
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, fileSurfID)
	tt.Frame()
	if !a.wsCtrl().HasClosedRightPanelTabs(win, rpBlk) {
		t.Fatal("expected closed right panel tab recorded for reopen")
	}
	if err := tt.Click(tx.RpAddSurfaceTooltip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.RpTabReopenClosed()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rp.Surfaces) != 5 || rp.Surfaces[4].Kind != workspace.RPKindFile {
		t.Fatalf("expected reopened File Preview tab restored via Add Surface sheet, got %+v", rp.Surfaces)
	}

	// Tap Back from populated Workspace page: returns to Chat with updated tab count pill (5) and no split rail.
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected Back to focus chat %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileWorkspacePillCount(5)); !ok {
		t.Fatalf("expected workspace pill count %q after opening 5 tabs (texts=%v)", tx.MobileWorkspacePillCount(5), tt.Texts())
	}

	// Re-open Workspace page via pill, open existing Sidechat tab from "+" Add Surface sheet, and promote it in-place.
	if err := tt.Click(tx.MobileWorkspacePillCount(5)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.RpAddSurfaceTooltip()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Side question"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(rp.Surfaces) != 6 || rp.Surfaces[5].Kind != workspace.RPKindSideChat {
		t.Fatalf("expected Sidechat tab opened, got %+v", rp.Surfaces)
	}
	if err := tt.Click(tx.AgentSideChatPromote()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	promoted, ok := a.chatCtrl().AgentFindSession(side.ID)
	if !ok || promoted.IsSideChat() || promoted.Lineage.Kind != agentproto.LineageKindRoot || promoted.Lineage.ForkedFromID != sess.ID {
		t.Fatalf("expected sidechat promoted to standalone session, ok=%v sess=%+v", ok, promoted)
	}
	if win.FocusedBlockID != chatBlk.ID || chatBlk.SessionID != side.ID {
		t.Fatalf("expected promoting sidechat to land on promoted root thread %q focused on %q, got focused=%q session=%q",
			side.ID, chatBlk.ID, win.FocusedBlockID, chatBlk.SessionID)
	}

	// Tap Back in Thread NavBar returns to standalone Session List.
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("clicking NavBack in Thread NavBar did not return to phone session list")
	}
}

func TestMobileWorkspacePageMotionTransitionsAndEdgeSwipeBack(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, proj, _, chatBlk, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	a.motion = 0
	a.prefs.Interface.Motion = 0
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 2)
	tx := a.msg()

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false},
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	// Push to full-screen Workspace page with motion enabled (no dual-mount panic during spring).
	if err := tt.Click(tx.MobileWorkspacePill()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 16; i++ {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk)
	if rpBlk == nil || win.FocusedBlockID != rpBlk.ID {
		t.Fatalf("expected RightPanel focused after animated push, rpBlk=%v focused=%q", rpBlk, win.FocusedBlockID)
	}

	if err := tt.Click(tx.RpSurfaceDiff()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Left-edge swipe right pops back to Chat cleanly and updates workspace pill count to 1.
	tt.FingerDown(12, 420)
	tt.Frame()
	for i := 1; i <= 8; i++ {
		u := float32(i) / 8
		tt.Advance(20 * time.Millisecond)
		tt.FingerMove(12+290*u, 420)
		tt.Frame()
	}
	tt.FingerUp(302, 420)
	for i := 0; i < 16; i++ {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected left-edge swipe right to return to chat %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}

	// Re-open via updated 1-tab pill, interactively close the last open tab, and verify we stay on the Launcher.
	if err := tt.Click(tx.MobileWorkspacePillCount(1)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 16; i++ {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	if rp == nil || len(rp.Surfaces) != 1 {
		t.Fatalf("expected 1 open surface when reopening workspace, rp=%v", rp)
	}
	a.wsCtrl().CloseRightPanelSurface(rpBlk.ID, rp, rp.Surfaces[0].ID)
	tt.Frame()
	if win.FocusedBlockID != rpBlk.ID || a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) == nil {
		t.Fatalf("closing last tab interactively must stay on full-screen Workspace Launcher, focused=%q rp=%v",
			win.FocusedBlockID, a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk))
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpTabReopenClosed()); !ok {
		t.Fatalf("expected Reopen Closed Tab button on Launcher after closing last tab (texts=%v)", tt.Texts())
	}

	// Tap Back from now-empty Workspace Launcher with motion enabled: pops cleanly and closes empty RightPanel.
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 16; i++ {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	if win.FocusedBlockID != chatBlk.ID || a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk) != nil {
		t.Fatalf("expected Back from empty Workspace Launcher to close RightPanel and return to chat, focused=%q rp=%v",
			win.FocusedBlockID, a.wsCtrl().FindOwnedRightPanelBlock(win, chatBlk))
	}
}

func TestMobileNoSplitRailOrOverviewMapWhenDesktopSplitSynced(t *testing.T) {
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

	termID := wl.SplitBlockWithPercent(chatBlk.ID, "horizontal", kit.BlockKindTerminal, 60)
	diffID := wl.SplitBlockWithPercent(termID, "vertical", kit.BlockKindGitChanges, 50)
	if termID == "" || diffID == "" {
		t.Fatalf("failed to create 3-pane split layout: termID=%q diffID=%q", termID, diffID)
	}
	win.FocusedBlockID = chatBlk.ID
	tt.Frame()

	for _, banned := range []string{"桌面分屏布局", "Synced Desktop Split", "上方同屏", "Pin Top Split"} {
		if tt.HasText(banned) {
			t.Fatalf("deleted split rail / overview text %q must not appear on phone", banned)
		}
	}

	// Opening an owned RightPanel surface also keeps chat top chrome free of any secondary split rail.
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatBlk.ID)
	a.wsCtrl().OpenRightPanelSurfaceInPane(rpID, chatBlk.ID, "diff", "HEAD", nil)
	win.FocusedBlockID = chatBlk.ID
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.MobileWorkspacePillCount(1)); !ok {
		t.Fatalf("expected 1-tab workspace pill in thread nav bar, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpSurfaceDiff()); ok {
		t.Fatal("split rail surface pill must not render inline above chat")
	}
}

func TestMobileOverflowSwitchesAndClosesSyncedSecondaryPanes(t *testing.T) {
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
	// must close the terminal pane itself (never the primary chat pane) and return focus to chatBlk.
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.LayoutClosePane()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if wl.Blocks[termID] != nil {
		t.Fatalf("expected focused secondary terminal %q to close via overflow menu", termID)
	}
	if wl.Blocks[chatBlk.ID] == nil || win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected primary chat %q focused and open, focused=%q", chatBlk.ID, win.FocusedBlockID)
	}

	// Primary chat pane must never offer Close Pane, while overflow switcher lets us jump to synced diff pane and close it.
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutClosePane()); ok {
		t.Fatal("primary chat pane overflow sheet must not offer Close Pane")
	}
	diffTitle := a.wsCtrl().BlockTitle(tx, wl.Blocks[diffID])
	if err := tt.Click(diffTitle); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.FocusedBlockID != diffID {
		t.Fatalf("expected overflow pane switcher to focus %q, got %q", diffID, win.FocusedBlockID)
	}

	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(tx.LayoutClosePane()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if wl.Blocks[diffID] != nil {
		t.Fatalf("expected diff pane %q to close via overflow Close Pane", diffID)
	}
	if win.FocusedBlockID != chatBlk.ID {
		t.Fatalf("expected focus to return to primary chat %q, got %q", chatBlk.ID, win.FocusedBlockID)
	}
}

func TestPhoneTapWindowsRemoteInlineCodeFileOpensPreview(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a, svc, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	t.Cleanup(a.term.Shutdown)
	gw := a.setTestAgentService(svc)

	winRoot := `F:\Game\g0`
	winPy := `F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles\process_banana_textures.py`
	remoteSID := "host:win-magic"
	gw.bootstrap.MeshNodes = append(gw.bootstrap.MeshNodes, kongrpc.MeshNodeSummary{
		ID:        remoteSID,
		HostID:    "hostid:win-magic",
		Label:     "07-magic",
		Online:    true,
		LinkState: "up",
	})
	a.gwMgr().ApplyBootstrapSnapshot(gw.bootstrap)

	var mu sync.Mutex
	var statPaths, readPaths []string
	gw.HandleNode(remoteSID, "fs.stat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		mu.Lock()
		statPaths = append(statPaths, in.Path)
		mu.Unlock()
		if strings.EqualFold(in.Path, winPy) {
			return kongrpc.FSStatOutput{
				Path:   winPy,
				Name:   "process_banana_textures.py",
				Exists: true,
				Kind:   "file",
				Size:   24,
			}, nil
		}
		return kongrpc.FSStatOutput{Path: in.Path, Exists: false, Kind: "missing"}, nil
	})
	gw.HandleNode(remoteSID, "fs.read", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSReadInput
		_ = json.Unmarshal(raw, &in)
		mu.Lock()
		readPaths = append(readPaths, in.Path)
		mu.Unlock()
		if strings.EqualFold(in.Path, winPy) {
			return kongrpc.FSReadOutput{Path: winPy, Content: "def main():\n    pass\n", Size: 21, EOF: true}, nil
		}
		return kongrpc.FSReadOutput{Path: in.Path, EOF: true}, nil
	})
	gw.HandleNode(remoteSID, "fs.list", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSListInput
		_ = json.Unmarshal(raw, &in)
		return kongrpc.FSListOutput{
			Path: in.Path,
			Entries: []kongrpc.FSEntry{
				{Name: "process_banana_textures.py", Path: winPy, Size: 21},
			},
		}, nil
	})
	gw.HandleNode(remoteSID, "fs.git_info", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		return kongrpc.FSGitInfoOutput{}, nil
	})

	sessID := kit.QualifyServerEntityID(remoteSID, "sess-g0")
	a.gwMgr().RecordServerAgentIndex(remoteSID, agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "proj-g0", Name: "g0", RootPath: winRoot}},
		Sessions: []agentproto.Session{{
			ID:        "sess-g0",
			ProjectID: "proj-g0",
			Title:     "Remote Windows session",
			Status:    "idle",
			Branch:    "main",
		}},
	})
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{{
		ID:        "u-win-1",
		TurnID:    "t-win-1",
		Kind:      "user",
		Completed: true,
		Status:    "completed",
		Text:      "show files",
	}, {
		ID:        "a-win-1",
		TurnID:    "t-win-1",
		Kind:      "assistant",
		Phase:     "final_answer",
		Completed: true,
		Status:    "completed",
		Text:      "脚本 `docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py:1` 与不存在的 `xuanyuan_cinematic_after_canal_market.png`。",
	}}
	sv.ContentSeq++

	a.chatCtrl().BindActivePaneToSession(sessID)
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	chatID := win.FocusedBlockID

	tt := ui.NewTesterWith(func(c *ui.Context) {
		renderWT2PhoneHarness(a, c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(chatID)
	var dest string
	var codeLinkOK bool
	statDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(statDeadline) {
		tt.Frame()
		if opts := pv.MdLayout.MdOptsDark; opts != nil && opts.CodeLink != nil {
			dest, codeLinkOK = opts.CodeLink("docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py:1")
			if codeLinkOK {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	for range 2 {
		tt.Frame()
	}

	opts := pv.MdLayout.MdOptsDark
	if opts == nil || opts.CodeLink == nil || opts.LinkColor == nil {
		t.Fatalf("expected dark markdown options with CodeLink and LinkColor")
	}
	if !codeLinkOK || !strings.HasPrefix(dest, "file:///F:/") {
		mu.Lock()
		gotStats := append([]string(nil), statPaths...)
		mu.Unlock()
		t.Fatalf("CodeLink = (%q, %v), want file:///F:/... URL (statPaths=%v)", dest, codeLinkOK, gotStats)
	}
	if missingURL, missingOK := opts.CodeLink("xuanyuan_cinematic_after_canal_market.png"); missingOK {
		t.Fatalf("expected non-existent relative path to stay plain code, got (%q, %v)", missingURL, missingOK)
	}
	pal := a.themePalette(true, kit.Colors(true))
	if col, has := opts.LinkColor(dest); !has || col != pal.Text.Alpha(0.92) {
		t.Fatalf("LinkColor(%q) = (%+v, %v), want calm ink color %+v", dest, col, has, pal.Text.Alpha(0.92))
	}

	linkText := "docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py:1"
	if err := tt.Click(linkText); err != nil {
		t.Fatalf("tap remote Windows code link %q: %v (texts=%v)", linkText, err, tt.Texts())
	}
	wl := a.wsCtrl().EnsureLayout()
	findFileTab := func() *workspace.RightPanelSurface {
		rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, wl.Blocks[chatID])
		if rpBlk == nil {
			return nil
		}
		for _, s := range a.wsCtrl().EnsureRightPanelPane(rpBlk.ID).Surfaces {
			if s.Kind == workspace.RPKindFile {
				return s
			}
		}
		return nil
	}
	readDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(readDeadline) {
		tt.Frame()
		if tab := findFileTab(); tab != nil && tab.SubBlockID != "" {
			if snap, ok := a.explorer().PreviewSnapshot(tab.SubBlockID); ok && !snap.Loading && snap.FileSize == 21 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()

	mu.Lock()
	gotStats := append([]string(nil), statPaths...)
	gotReads := append([]string(nil), readPaths...)
	mu.Unlock()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(win, wl.Blocks[chatID])
	if rpBlk == nil {
		t.Fatalf("expected phone tap on Windows inline code link to open a right panel owned by %q (statPaths=%v readPaths=%v)", chatID, gotStats, gotReads)
	}
	rp := a.wsCtrl().EnsureRightPanelPane(rpBlk.ID)
	fileTab := findFileTab()
	if fileTab == nil {
		t.Fatalf("expected RPKindFile tab opened in right panel after tapping Windows path, surfaces=%+v statPaths=%v", rp.Surfaces, gotStats)
	}
	if fileTab.Title != "process_banana_textures.py" {
		t.Fatalf("tab title = %q, want process_banana_textures.py", fileTab.Title)
	}
	if fileTab.FilePath != winPy {
		t.Fatalf("tab path = %q, want %q", fileTab.FilePath, winPy)
	}
	if len(gotReads) == 0 || !strings.EqualFold(gotReads[len(gotReads)-1], winPy) {
		t.Fatalf("expected fs.read on %q, got readPaths=%v", winPy, gotReads)
	}
	snap, ok := a.explorer().PreviewSnapshot(fileTab.SubBlockID)
	if !ok || snap.ErrText != "" || snap.Path != winPy || snap.TargetLine != 1 || snap.LineCount != 3 || snap.FileSize != 21 {
		t.Fatalf("unexpected preview snapshot: ok=%v snap=%+v", ok, snap)
	}
	if !tt.HasText("docs/04-production/assets/xuanyuan-masterplan-8tiles") || !tt.HasText("L1") || !tt.HasText("Code editor") {
		t.Fatalf("expected remote Windows crumb, target line badge, and code editor rendered in preview, texts=%v", tt.Texts())
	}

	if err := tt.Click("More actions"); err != nil {
		t.Fatalf("tap More actions on Windows preview: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("Reveal in Files"); err != nil {
		t.Fatalf("tap Reveal in Files on Windows preview: %v (texts=%v)", err, tt.Texts())
	}
	for range 4 {
		tt.Frame()
	}
	var filesTab *workspace.RightPanelSurface
	for _, s := range a.wsCtrl().EnsureRightPanelPane(rpBlk.ID).Surfaces {
		if s.Kind == workspace.RPKindFiles {
			filesTab = s
			break
		}
	}
	if filesTab == nil || filesTab.SubBlockID == "" {
		t.Fatalf("expected RPKindFiles surface opened after Reveal in Files, surfaces=%+v", a.wsCtrl().EnsureRightPanelPane(rpBlk.ID).Surfaces)
	}
	expBlk := a.wsCtrl().EnsureLayout().Blocks[filesTab.SubBlockID]
	if expBlk == nil || !strings.EqualFold(expBlk.ExplorerSelectedPath, winPy) {
		t.Fatalf("expected ExplorerSelectedPath = %q, blk=%+v", winPy, expBlk)
	}
	if !expBlk.ExplorerExpanded[`F:\Game\g0\docs`] {
		t.Fatalf("expected ExplorerExpanded to expand F:\\Game\\g0\\docs, got %+v", expBlk.ExplorerExpanded)
	}
}
