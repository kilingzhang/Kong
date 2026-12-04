//go:build !ios && !android

package main

import (
	"image"
	"image/png"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func TestCompactSidebarOverlay(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("Demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snapshot, err := svc.CreateSession(proj.ID, "Compact drawer session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapshot)
	tx := a.msg()

	var workspace ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.view(c)
		workspace = a.wsCtrl().EnsureLayout().ActiveWindow().CanvasHandle.Bounds(c)
	}, kit.PhoneWorkspaceWidth, 780, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	tt.Frame()
	before := workspace
	if before.W != kit.PhoneWorkspaceWidth || a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatalf("expected the compact workspace to occupy the full width, got %+v", before)
	}
	open, ok := tt.AccessByRole(ui.RoleButton, tx.ShowSidebar())
	if !ok || open.Bounds.W < kit.MinTouchTarget || open.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected a reachable touch-sized drawer toggle, got %+v", open)
	}
	if err := tt.Click(tx.ShowSidebar()); err != nil {
		t.Fatal(err)
	}
	if !a.wsCtrl().NavA.CompactSidebarOpen || workspace != before {
		t.Fatalf("overlay changed workspace geometry: open=%v, got %+v, want %+v", a.wsCtrl().NavA.CompactSidebarOpen, workspace, before)
	}
	tt.ClickAt(375, 400)
	if a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("the mask did not dismiss the sidebar")
	}

	tt.FingerDown(70, 300)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(85, 302)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(150, 310)
	tt.FingerUp(150, 310)
	if a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("a swipe away from the edge opened the sidebar")
	}
	tt.FingerDown(10, 300)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(24, 301)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(110, 306)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(200, 310)
	tt.FingerUp(200, 310)
	if !a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("a left-edge swipe did not open the sidebar")
	}
	if err := tt.Click(sess.Title); err != nil {
		t.Fatal(err)
	}
	wl := a.wsCtrl().EnsureLayout()
	if got := wl.Blocks[wl.ActiveWindow().FocusedBlockID].SessionID; a.wsCtrl().NavA.CompactSidebarOpen || got != sess.ID {
		t.Fatalf("session selection did not close the drawer and activate the session: open=%v, session=%q", a.wsCtrl().NavA.CompactSidebarOpen, got)
	}
	// Crossing the phone breakpoint with a mouse keeps the conversation open
	// but replaces the drawer toggle and its menus with phone navigation.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true})
	tt.SetSize(kit.PhoneWorkspaceWidth-1, 780)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack()); !ok {
		t.Fatal("resizing an open desktop conversation to phone width lost its Back action")
	}
	overflow, ok := tt.Find(tx.LayoutPaneActions())
	if !ok || overflow.W < kit.MinTouchTarget || overflow.H < kit.MinTouchTarget {
		t.Fatalf("expected a touch-sized pane actions menu, got %+v", overflow)
	}
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tt.Menu()) > 0 {
		t.Fatalf("phone pane overflow actions must use Kong bottom sheet instead of native popup menu, got %v", tt.Menu())
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); !ok {
		t.Fatal("expected compact pane overflow bottom sheet dialog")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.PaletteTitle()); !ok {
		t.Fatalf("phone pane action sheet is missing the quick switcher action; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.LayoutSplitH()); ok {
		t.Fatal("phone pane action sheet must omit desktop split actions")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	tt.SetSize(700, 780)
	tt.Scroll(12, 300, -36, 1)
	tt.Scroll(12, 300, -36, 1)
	if !a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("a narrow desktop window did not open the drawer with a left-edge trackpad swipe")
	}
	tt.SetSize(kit.CompactWorkspaceWidth, 780)
	tt.Frame()
	if a.wsCtrl().NavA.CompactWorkspace || workspace.W >= kit.CompactWorkspaceWidth {
		t.Fatalf("wide window did not restore the docked sidebar: workspace=%+v", workspace)
	}
}

func TestPhoneWidthDesktopSessionNavigation(t *testing.T) {
	a, svc, proj, sess, blk, _ := newMobileAdaptiveTestApp(t, true)
	if _, snap, err := svc.CreateSession(proj.ID, "Second session", "", ""); err != nil {
		t.Fatal(err)
	} else {
		a.chatCtrl().ApplyAgentIndex(snap)
	}
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	tx := a.msg()
	tt := ui.NewTesterWith(a.view, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true},
	})
	tt.SetTitleBar(ui.TitleBar{Left: 74, Height: 36})
	tt.Frame()
	listRow := func() ui.Rect {
		t.Helper()
		row, ok := tt.AccessByRole(ui.RoleButton, sess.Title)
		r := row.Bounds
		if !ok || r.W < 345 || r.H < kit.MinTouchTarget {
			t.Fatalf("expected a full-page session row, got %+v (found=%v)", r, ok)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.HideSidebar()); ok {
			t.Fatal("phone session list still has a drawer close button")
		}
		return r
	}
	r := listRow()
	// A mouse at phone width highlights the row it hovers, but the desktop
	// preview card stays away: a full-width page has no room beside the row.
	second, ok := tt.AccessByRole(ui.RoleButton, "Second session")
	if !ok {
		t.Fatal("expected the second phone session row")
	}
	before := tt.Image()
	tt.Move(second.Bounds.X+second.Bounds.W-16, second.Bounds.Y+second.Bounds.H/2)
	tt.Frame()
	if n := changedPixels(before, tt.Image(), second.Bounds); n < 300 {
		t.Fatalf("hovering a phone session row changed %d pixels, want a visible highlight", n)
	}
	tt.Advance(900 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, "Second session"); ok {
		t.Fatal("the desktop hover card must not open on the phone session list")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-phone-list", tt)
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.RightClickAt(x, y)
	tt.Frame()
	sheet, ok := tt.AccessByRole(ui.RoleDialog, sess.Title)
	if !ok || sheet.Bounds.W != 390 || len(tt.Menu()) != 0 {
		t.Fatalf("right-click should open the phone action sheet: %+v, native menu %v", sheet, tt.Menu())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Press(x, y)
	tt.Move(x-45, y)
	tt.Move(x-95, y)
	tt.Release(x-95, y)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); !ok {
		t.Fatal("dragging the row with a mouse did not reveal the phone swipe actions")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-phone-swipe-open", tt)
	tt.ClickAt(r.X+24, y) // first click closes the revealed actions
	if err := tt.Click(sess.Title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack()); !ok || a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("selecting a session did not push the conversation page")
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "desktop-phone-thread", tt)
	// Full screen has no traffic-light inset, so the back button sits against
	// the left edge under the edge-back zone; its own presses must still land.
	tt.SetTitleBar(ui.TitleBar{Height: 36})
	tt.Frame()
	back, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok || back.Bounds.X > 8 {
		t.Fatalf("expected the full-screen back button at the left edge, got %+v (found=%v)", back.Bounds, ok)
	}
	tt.ClickAt(back.Bounds.X+3, back.Bounds.Y+back.Bounds.H/2)
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("clicking the back button under the edge-back zone did not return to the session list")
	}
	tt.SetTitleBar(ui.TitleBar{Left: 74, Height: 36})
	if err := tt.Click(sess.Title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The same back gesture with a trackpad: two fingers swiping right.
	tt.ScrollPhase(200, 420, -40, 0, ui.ScrollPhaseBegan, ui.ScrollPhaseNone)
	tt.ScrollPhase(200, 420, -60, 0, ui.ScrollPhaseChanged, ui.ScrollPhaseNone)
	tt.ScrollPhase(200, 420, 0, 0, ui.ScrollPhaseEnded, ui.ScrollPhaseNone)
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatal("a two-finger back swipe did not return to the session list")
	}
	if err := tt.Click(sess.Title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Phone threads keep their actions in the mobile overflow sheet; a right
	// click on the header must not open the desktop split/float pane menu.
	if hdrTitle, ok := tt.AccessByRole(ui.RoleButton, sess.Title); !ok {
		t.Fatal("expected the phone thread header title")
	} else {
		tt.RightClickAt(hdrTitle.Bounds.X+hdrTitle.Bounds.W/2, hdrTitle.Bounds.Y+hdrTitle.Bounds.H/2)
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); ok {
			t.Fatal("right-clicking the phone thread header opened the desktop pane actions sheet")
		}
	}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = "Keep my draft"
	tt.SetSize(980, 844)
	tt.Frame()
	if a.wsCtrl().UsesPhoneSessionRoot() || a.wsCtrl().NavA.CompactWorkspace {
		t.Fatal("widening the window did not restore the docked workspace")
	}
	tt.SetSize(390, 844)
	tt.Frame()
	if a.wsCtrl().NavA.PhoneOnSessionList || blk.SessionID != sess.ID || pv.Draft != "Keep my draft" {
		t.Fatal("resizing lost the selected conversation or its draft")
	}
	tt.Press(8, 350)
	tt.Move(100, 351)
	tt.Move(310, 352)
	tt.Release(310, 352)
	tt.Frame()
	listRow()
}

func TestCoarsePointerComposerReturnsAndSubmits(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	tx := a.msg()
	var submissions []string
	tt := ui.NewTesterWith(func(c *ui.Context) {
		theme, palette, _ := a.applyTheme(c)
		tones := a.agentChatTones(theme, palette)
		a.chatCtrl().RenderAgentUnifiedComposer(c, chat.AgentUnifiedComposerArgs{
			T: theme, P: palette, Tones: tones, Tx: tx, Blk: blk, Pv: pv, IsDraft: true,
			OnSubmit: func(text string) {
				submissions = append(submissions, text)
				pv.Draft = ""
			},
		})
	}, 390, 350, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
	})
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	tt.Type("first line")
	tt.Key(0, ui.KeyEnter)
	tt.Type("second line")
	if got := pv.Draft; got != "first line\nsecond line" || len(submissions) != 0 {
		t.Fatalf("plain Return should insert a newline, draft=%q, submissions=%q", got, submissions)
	}
	send, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok || send.Bounds.W < kit.MinTouchTarget || send.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected a touch-sized send button, got %+v", send)
	}
	tt.Key(ui.Super, ui.KeyEnter)
	if len(submissions) != 1 || submissions[0] != "first line\nsecond line" || pv.Draft != "" {
		t.Fatalf("Command+Return did not submit the full draft, draft=%q, submissions=%q", pv.Draft, submissions)
	}
}

func TestTabletResponsiveSafeAreaGesturesAndTouchAffordances(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Developer.PromptSuggestions = true
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("OrbitKit", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snapshot, err := svc.CreateSession(proj.ID, "Tablet session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapshot)
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run tests"},
		{ID: "c1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", Command: "go test ./...", Output: "ok   orbitkit\nline 2\nline 3"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Completed: true, Status: "completed", Text: "All tests passed."},
	}
	sv.Disclosures.ExpandedThoughts["t1"] = true
	sv.Disclosures.ExpandedTools["c1"] = true
	sv.LatestTurnID = "t1"
	sv.PromptSuggestion = &agentproto.PromptSuggestion{TurnID: "t1", Text: "Commit the fix"}
	sv.ContentSeq++
	tx := a.msg()

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 820, 1180, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()

	// 1. iPad portrait (820pt) on touch uses the overlay drawer; attaching a
	// fine pointer (Magic Keyboard) at 820pt switches to the docked sidebar.
	if !a.wsCtrl().NavA.CompactWorkspace {
		t.Fatal("expected 820pt coarse-pointer portrait viewport to use compact drawer")
	}
	// Tool card copy action and prompt suggestion dismiss button are visible without hover.
	if _, ok := tt.Find(tx.AgentCopyOutput()); !ok {
		t.Fatal("expected tool card copy action visible under coarse pointer without hover")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.NotifDismiss()); !ok {
		t.Fatal("expected touch dismiss button for prompt suggestion")
	}

	// 2. 1:1 finger-tracking drawer drag open, edge-to-edge safe-area fill, and swipe-left close.
	tt.FingerDown(8, 400)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(22, 401)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(150, 404)
	if a.wsCtrl().NavA.CompactDrawerDragMode != compactDrawerDragOpen || a.wsCtrl().NavA.CompactDrawerDragProgress <= 0.2 || a.wsCtrl().NavA.CompactDrawerDragProgress >= 0.9 {
		t.Fatalf("expected live finger-tracking open progress, mode=%d progress=%.2f", a.wsCtrl().NavA.CompactDrawerDragMode, a.wsCtrl().NavA.CompactDrawerDragProgress)
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(220, 405)
	tt.FingerUp(220, 405)
	if !a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("expected edge drag release past threshold to open drawer")
	}
	img := tt.Image()
	topPx := img.RGBAAt(24, 6)
	botPx := img.RGBAAt(24, 1174)
	if topPx.R == 0 && topPx.G == 0 && topPx.B == 0 {
		t.Fatalf("drawer top safe-area leaked black bar: %+v", topPx)
	}
	if botPx.R == 0 && botPx.G == 0 && botPx.B == 0 {
		t.Fatalf("drawer bottom safe-area leaked black bar: %+v", botPx)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.PaletteTitle()); !ok {
		t.Fatal("expected Quick Palette button inside touch sidebar header")
	}
	// Swipe left across the open drawer closes it smoothly.
	tt.FingerDown(240, 420)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(220, 421)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(120, 424)
	if a.wsCtrl().NavA.CompactDrawerDragMode != compactDrawerDragClose || a.wsCtrl().NavA.CompactDrawerDragProgress >= 0.85 {
		t.Fatalf("expected live finger-tracking close progress, mode=%d progress=%.2f", a.wsCtrl().NavA.CompactDrawerDragMode, a.wsCtrl().NavA.CompactDrawerDragProgress)
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(40, 426)
	tt.FingerUp(40, 426)
	if a.wsCtrl().NavA.CompactSidebarOpen {
		t.Fatal("expected swipe-left on open drawer to close it")
	}
	tt.Frame()

	// 3. Touch drag on timeline dismisses focused composer keyboard.
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if err := tt.Click(tx.AgentComposerPlaceholder()); err != nil {
		t.Fatal(err)
	}
	if !pv.CompFocus.ComposerFocused {
		t.Fatal("expected composer focused after tap")
	}
	tt.FingerDown(400, 360)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(401, 376)
	tt.Advance(16 * time.Millisecond)
	tt.FingerMove(402, 435)
	tt.FingerUp(402, 445)
	tt.Frame()
	if pv.CompFocus.ComposerFocused {
		t.Fatal("expected vertical touch drag on timeline to blur composer")
	}

	// 4. iPad landscape (1180x820) with SafeArea.Top=24 keeps sidebar-toggle aligned
	// with the pane header instead of colliding with y=0 status bar, and widens divider grip.
	tt.SetSize(1180, 820)
	tt.Frame()
	if a.wsCtrl().NavA.CompactWorkspace {
		t.Fatal("expected 1180pt landscape viewport to keep docked dual-pane workspace")
	}
	hideBtn, ok := tt.AccessByRole(ui.RoleButton, tx.HideSidebar())
	if !ok {
		t.Fatal("missing Hide Sidebar button in 1180pt landscape")
	}
	splitBtn, ok := tt.Find(tx.WorkspaceMenuTooltip())
	if !ok {
		t.Fatal("missing workspace header menu action in 1180pt landscape")
	}
	if hideBtn.Bounds.Y < 24 {
		t.Fatalf("sidebar toggle intruded into top safe area (y=%.1f < 24)", hideBtn.Bounds.Y)
	}
	hideCY := hideBtn.Bounds.Y + hideBtn.Bounds.H/2
	splitCY := splitBtn.Y + splitBtn.H/2
	if math.Abs(float64(hideCY-splitCY)) > 1 {
		t.Fatalf("landscape safe-area Y center mismatch: toggle=%.1f split=%.1f", hideCY, splitCY)
	}
	divider, ok := tt.Find(tx.ResizeSidebar())
	if !ok || divider.W < 24 {
		t.Fatalf("expected 24pt touch resize grip, got %+v", divider)
	}

	// 5. In-window Settings -> Theme Editor opens an in-window modal without NewWindow.
	a.settings.Window.InWindowOpen = true
	bundled, _ := settingsui.BundledThemes()
	a.settings.OpenThemeEditor(bundled[0])
	if !a.settings.ThemeEditor.InWindowOpen || a.settings.ThemeEditor.Editor != nil {
		t.Fatalf("expected in-window theme editor modal, inWindow=%v win=%v", a.settings.ThemeEditor.InWindowOpen, a.settings.ThemeEditor.Editor)
	}
	ttModal := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 820, 900, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	ttModal.SetInsets(24, 0, 20, 0)
	ttModal.Frame()
	if err := ttModal.Click(tx.ThemeEditorCancel()); err != nil {
		t.Fatal(err)
	}
	if a.settings.ThemeEditor.InWindowOpen {
		t.Fatal("expected Cancel to close in-window theme editor")
	}
}

// changedPixels counts the pixels that differ inside r between two frames.
func changedPixels(before, after image.Image, r ui.Rect) int {
	n := 0
	x0, y0 := max(0, int(r.X)), max(0, int(r.Y))
	x1, y1 := min(after.Bounds().Dx(), int(r.X+r.W)), min(after.Bounds().Dy(), int(r.Y+r.H))
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			r1, g1, b1, a1 := before.At(x, y).RGBA()
			r2, g2, b2, a2 := after.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				n++
			}
		}
	}
	return n
}

func savePhoneSnapshotPNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestPhoneWorkspaceOptimizations(t *testing.T) {
	snapDir := os.Getenv("KONG_PHONE_SNAPSHOT_DIR")
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)

	projDir := t.TempDir()
	sampleFile := filepath.Join(projDir, "main.go")
	sampleSrc := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello from iPhone full-width preview\")\n}\n"
	if err := os.WriteFile(sampleFile, []byte(sampleSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("KongMobile", projDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snapshot, err := svc.CreateSession(proj.ID, "iPhone 窄屏体验验收", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapshot)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	ctxWin := int64(128000)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{
		TotalTokens:           48200,
		InputTokens:           41000,
		CachedInputTokens:     22000,
		OutputTokens:          7200,
		LastTurnTotalTokens:   48200,
		LastInputTokens:       41000,
		LastCachedInputTokens: 22000,
		LastOutputTokens:      7200,
		ModelContextWindow:    &ctxWin,
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	wl.Blocks[chatID].ProjectID = proj.ID
	wl.Blocks[chatID].SessionID = sess.ID
	pv := a.chatCtrl().State.EnsurePaneView(chatID)
	tx := a.msg()

	phonePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	var chatBounds, previewBounds ui.Rect
	var previewID string
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.view(c)
		if blk := wl.Blocks[chatID]; blk != nil {
			chatBounds = blk.LeafHandle.Bounds(c)
		}
		if previewID != "" {
			if blk := wl.Blocks[previewID]; blk != nil {
				previewBounds = blk.LeafHandle.Bounds(c)
			}
		}
	}, 390, 844, ui.TesterOptions{Preferences: phonePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneWorkspace || !a.wsCtrl().NavA.CompactWorkspace {
		t.Fatalf("expected phoneWorkspace=true compactWorkspace=true on 390x844, got phone=%v compact=%v", a.wsCtrl().NavA.PhoneWorkspace, a.wsCtrl().NavA.CompactWorkspace)
	}

	// 1. Opening a File Preview on 390pt iPhone renders 100% full-width instead of a 241pt/149pt sliver split,
	// exposes a >=44x44pt Back button, and lists open panes in the overflow menu.
	a.explorer().OpenFilePreviewFromBlock(chatID, projDir, kit.FilePreviewTarget{Path: sampleFile, Line: 6})
	previewID = win.FocusedBlockID
	if previewID == "" || previewID == chatID {
		t.Fatalf("expected focused file preview block, got %q (chat=%q)", previewID, chatID)
	}
	tt.Frame()
	tt.Frame()
	if previewBounds.W != 390 {
		t.Fatalf("expected phone file preview to occupy full 390pt width, got %+v", previewBounds)
	}
	backBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack())
	if !ok || backBtn.Bounds.W < kit.MinTouchTarget || backBtn.Bounds.H < kit.MinTouchTarget {
		t.Fatalf("expected >=44pt Back button on secondary phone pane, got ok=%v %+v", ok, backBtn)
	}
	savePhoneSnapshotPNG(t, snapDir, "iphone-file-preview-390x844", tt)
	if err := tt.Click(tx.LayoutPaneActions()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tt.Menu()) > 0 {
		t.Fatalf("phone overflow actions must use bottom sheet instead of native popup menu, got %v", tt.Menu())
	}
	if _, ok := tt.AccessByRole(ui.RoleDialog, tx.LayoutPaneActions()); !ok {
		t.Fatal("expected phone overflow bottom sheet dialog")
	}
	hasCheckedPreview := false
	texts := tt.Texts()
	inSheet := false
	for i, item := range texts {
		if item == tx.LayoutPaneActions() {
			inSheet = true
			continue
		}
		if inSheet && strings.Contains(item, "main.go") {
			// Pane rows may carry a pane-number subtitle between the title and
			// the checkmark, so look one or two entries ahead.
			for j := i + 1; j < len(texts) && j <= i+2; j++ {
				if texts[j] == "checkmark" {
					hasCheckedPreview = true
					break
				}
			}
			if hasCheckedPreview {
				break
			}
		}
	}
	if !hasCheckedPreview {
		t.Fatalf("expected phone overflow bottom sheet to list active preview with checkmark, got %v", texts)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Tapping Back returns to Chat at full 390pt width while keeping the split tree intact for wider screens.
	if err := tt.Click(tx.NavBack()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if win.FocusedBlockID != chatID || chatBounds.W != 390 {
		t.Fatalf("expected Back to focus full-width Chat pane, focused=%q bounds=%+v", win.FocusedBlockID, chatBounds)
	}
	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	if a.wsCtrl().NavA.PhoneWorkspace {
		t.Fatal("expected phoneWorkspace=false on 820pt iPad")
	}
	if !a.wsCtrl().NavA.CompactWorkspace || !a.viewport.SlideOverInspector {
		t.Fatalf("expected Medium Slide-Over Inspector on 820pt iPad, compact=%v slideOver=%v", a.wsCtrl().NavA.CompactWorkspace, a.viewport.SlideOverInspector)
	}
	if chatBounds.W != 820 || previewBounds.W < 340 || previewBounds.W > 480 {
		t.Fatalf("expected full-width chat (820) + Slide-Over Inspector preview (340..480) on 820pt iPad, chat=%+v preview=%+v", chatBounds, previewBounds)
	}
	inspLabel := tx.AgentInspectorCountLabel(1)
	// Dismiss the open Slide-Over Inspector via its left-edge scrim, then reopen via the pill.
	tt.ClickAt(100, 600)
	tt.Frame()
	if previewBounds.W != 0 {
		t.Fatalf("expected inspector dismissed after scrim tap, got preview=%+v", previewBounds)
	}
	if err := tt.Click(inspLabel); err != nil {
		t.Fatalf("toggle inspector on: %v", err)
	}
	tt.Frame()
	if previewBounds.W < 340 || previewBounds.W > 480 {
		t.Fatalf("expected inspector reopened after pill tap, got preview=%+v", previewBounds)
	}
	tt.SetSize(1180, 820)
	tt.SetInsets(24, 0, 20, 0)
	tt.Frame()
	tt.Frame()
	if a.wsCtrl().NavA.CompactWorkspace {
		t.Fatal("expected compactWorkspace=false on 1180pt iPad")
	}
	if chatBounds.W <= 0 || previewBounds.W <= 0 || chatBounds.W >= 1180 || previewBounds.W >= 1180 {
		t.Fatalf("expected side-by-side split restored on 1180pt Expanded iPad, chat=%+v preview=%+v", chatBounds, previewBounds)
	}

	// Return to 390x844 iPhone and close preview for bottom-sheet checks.
	wl.CloseBlock(previewID)
	previewID = ""
	tt.SetSize(390, 844)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	// 2. Bottom sheet presentation on <520pt blurs composer focus and anchors full-width at screen bottom.
	pv.CompFocus.ComposerFocused = true
	pv.PickerUI.ModelPickerOpen = true
	tt.Frame()
	if pv.CompFocus.ComposerFocused {
		t.Fatal("expected opening phone model bottom sheet to clear composerFocused so keyboard dismisses")
	}
	sheetNode, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel())
	if !ok {
		t.Fatalf("missing phone model bottom sheet dialog %q", tx.AgentModelPickerLabel())
	}
	if sheetNode.Bounds.W != 390 || math.Abs(float64((sheetNode.Bounds.Y+sheetNode.Bounds.H)-844)) > 1 {
		t.Fatalf("expected full-width bottom-anchored sheet (W=390, bottom=844), got %+v", sheetNode.Bounds)
	}
	savePhoneSnapshotPNG(t, snapDir, "iphone-bottom-sheet-model-390x844", tt)
	pv.PickerUI.ModelPickerOpen = false

	pv.CompFocus.ComposerFocused = true
	pv.ReqDeck.ContextPopoverOpen = true
	tt.Frame()
	if pv.CompFocus.ComposerFocused {
		t.Fatal("expected opening phone context bottom sheet to clear composerFocused")
	}
	ctxSheet, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentContextTitle())
	if !ok || ctxSheet.Bounds.W != 390 || math.Abs(float64((ctxSheet.Bounds.Y+ctxSheet.Bounds.H)-844)) > 1 {
		t.Fatalf("expected full-width context bottom sheet, ok=%v bounds=%+v", ok, ctxSheet.Bounds)
	}
	savePhoneSnapshotPNG(t, snapDir, "iphone-bottom-sheet-context-390x844", tt)
	pv.ReqDeck.ContextPopoverOpen = false
	tt.Frame()

	// 3. Narrow-screen settingsRow wraps wide controls onto a second line without squishing labels.
	a.settings.Nav.Selected = settingsui.CategoryIndex("general")
	a.settings.Nav.Subpage = ""
	a.settings.Nav.ShowCategories = false
	a.settings.Window.InWindowOpen = true
	ttSettings := ui.NewTesterWith(func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 390, 1020, ui.TesterOptions{Preferences: phonePrefs, Dark: false})
	ttSettings.SetInsets(59, 0, 34, 0)
	ttSettings.Frame()
	savePhoneSnapshotPNG(t, snapDir, "iphone-settings-wrapped-390x844", ttSettings)
	langDesc, ok := ttSettings.Find(tx.LanguageSelectedDesc())
	if !ok {
		t.Fatalf("missing Language description %q in phone settings", tx.LanguageSelectedDesc())
	}
	if langDesc.W < 176 {
		t.Fatalf("expected phone settings label column not squished (<176pt), got %+v", langDesc)
	}

	notifLabel, ok := ttSettings.Find(tx.NotifShowSystem())
	if !ok {
		t.Fatalf("missing Notification switch label %q in phone settings", tx.NotifShowSystem())
	}
	notifSw, ok := ttSettings.AccessByRole(ui.RoleSwitch, tx.NotifShowSystem())
	if !ok {
		t.Fatalf("missing Notification switch in phone settings")
	}
	if math.Abs(float64((notifSw.Bounds.Y+notifSw.Bounds.H/2)-(notifLabel.Y+notifLabel.H/2))) > 14 {
		t.Fatalf("expected compact switch row to stay inline on 390pt phone: label=%+v sw=%+v", notifLabel, notifSw.Bounds)
	}

	a.settings.Nav.Selected = settingsui.CategoryIndex("appearance")
	a.settings.NavigateSubpage("appearance_advanced")
	ttSettings.Frame()
	animLabel, ok := ttSettings.Find(tx.InterfaceAnimationStyle())
	if !ok {
		t.Fatalf("missing Animation Style label %q in phone settings", tx.InterfaceAnimationStyle())
	}
	snappyBtn, ok := ttSettings.Find(tx.MotionSnappy())
	if !ok {
		t.Fatalf("missing Animation Style option %q in phone settings", tx.MotionSnappy())
	}
	if !(snappyBtn.Y > animLabel.Y) {
		t.Fatalf("expected Animation Style options wrapped cleanly below label: label=%+v opt=%+v", animLabel, snappyBtn)
	}
	a.settings.Window.InWindowOpen = false

	// 4. Deep link kong://pair?b=... queuing & clipboard pairing validation.
	deepLink, err := kongrpc.EncodePairingCode(kongproto.PairingBundle{
		Version:   2,
		Label:     "Mac Studio",
		Endpoints: []string{"https://mac-studio.tail.ts.net:9480"},
		Token:     strings.Repeat("ab", 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	a.subsystems.pendingOpenURL = ""
	a.handleOpenURL("https://example.com/not-a-pairing-link")
	if a.subsystems.pendingOpenURL != "" {
		t.Fatalf("unexpected pendingOpenURL for non-pairing URL: %q", a.subsystems.pendingOpenURL)
	}
	a.handleOpenURL(deepLink)
	if a.subsystems.pendingOpenURL != deepLink {
		t.Fatalf("expected cold-start kong://pair URL queued in pendingOpenURL, got %q", a.subsystems.pendingOpenURL)
	}
	a.subsystems.devices.RemoteHosts.EditorOpen = true
	a.subsystems.devices.RemoteHosts.EditorErr = ""
	a.subsystems.devices.PairRemoteHostFromInput("plain text without pairing")
	if a.subsystems.devices.RemoteHosts.EditorErr != tx.RemoteClipboardNoPairing() {
		t.Fatalf("expected invalid clipboard pairing message %q, got %q", tx.RemoteClipboardNoPairing(), a.subsystems.devices.RemoteHosts.EditorErr)
	}
}

func TestPhoneThreadPageBodyIdentityAcrossTransitions(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	a.wsCtrl().ReturnToPhoneSessionList(nil)
	var focusPreserved bool

	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.view(c)
		focusPreserved = pv.CompFocus.ComposerHandle.Focused(c)
	}, 390, 844, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false},
	})
	tt.Frame()

	// Tap session row to start animated push transition (renderPhoneRootTransition).
	if err := tt.Click(sess.Title); err != nil {
		t.Fatal(err)
	}
	tt.Advance(16 * time.Millisecond)
	tt.Frame()

	// Focus composer inside phone-thread-page-body while transition is animating.
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if !a.wsCtrl().NavA.PhoneOnSessionList {
		if err := tt.Click(a.msg().AgentComposerPlaceholder()); err != nil {
			pv.CompFocus.ComposerFocused = true
			tt.Frame()
		}
	}
	tt.Type("kept")
	tt.Frame()
	if pv.Draft != "kept" || !focusPreserved {
		t.Fatalf("expected composer active during transition, draft=%q focused=%v", pv.Draft, focusPreserved)
	}

	// Let push animation finish switching from renderPhoneRootTransition -> renderPhoneRootThreadHost.
	for i := 0; i < 30; i++ {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if pv.Draft != "kept" || !focusPreserved {
		t.Fatalf("phone-thread-page-body transition broke composer state/focus: draft=%q focused=%v", pv.Draft, focusPreserved)
	}

	// Simulate popFrac > 0.005 (which toggles .Cache() on pageBody) and settle back without losing focus.
	a.wsCtrl().NavB.PhoneRootPopOffset = ui.Point{X: 12}
	tt.Frame()
	if pv.Draft != "kept" || !focusPreserved || a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatalf("popFrac > 0.005 lost composer identity or popped thread: draft=%q focused=%v onList=%v", pv.Draft, focusPreserved, a.wsCtrl().NavA.PhoneOnSessionList)
	}
	a.wsCtrl().NavB.PhoneRootPopOffset = ui.Point{}
	tt.Frame()
	if pv.Draft != "kept" || !focusPreserved || a.wsCtrl().NavA.PhoneOnSessionList {
		t.Fatalf("settling after pop lost composer identity or popped thread: draft=%q focused=%v onList=%v", pv.Draft, focusPreserved, a.wsCtrl().NavA.PhoneOnSessionList)
	}
}
