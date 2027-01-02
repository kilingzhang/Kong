package main

import (
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/live"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

func newTester(t *testing.T, a *app) *testpreview.Tester {
	tt := testpreview.NewTester(t, a.inWindow(), 1100, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	return tt
}

// newClockTester is a tester of a window whose clock starts now, as chats tell how
// long ago something was.
func newClockTester(t *testing.T, view func(), w, h float32) *ui.Tester {
	tt := ui.NewTesterWith(view, w, h, ui.TesterOptions{Now: time.Now()})
	t.Cleanup(tt.Close)
	return tt
}

// startsLater is a view for a tester that is empty until start is called and
// the next frame comes, so a test may say first what the computers answer.
func startsLater(view func()) (later, start func()) {
	var c *ui.Context
	var up *ui.Signal[bool]
	return func() {
			c, up = ui.Current(), ui.NewSignal(false)
			ui.Show(up, view)
		}, func() {
			c.Post(func() { up.Set(true) })
		}
}

// wordsAt is where the text with part in it stands (findAccessContaining).
func wordsAt(t *testing.T, tt interface{ AccessAll() []ui.AccessInfo }, part string) ui.Rect {
	t.Helper()
	n, ok := smallestWith(tt, part)
	if !ok || n.Bounds.W == 0 {
		t.Fatalf("no text with %q", part)
	}
	return n.Bounds
}

// findAccessContaining finds the smallest element that says substr, as what holds
// a text may be named after it.
func findAccessContaining(tt *testpreview.Tester, substr string) (ui.AccessInfo, bool) {
	return smallestWith(tt, substr)
}

func smallestWith(tt interface{ AccessAll() []ui.AccessInfo }, substr string) (best ui.AccessInfo, found bool) {
	area := func(n ui.AccessInfo) float32 { return n.Bounds.W * n.Bounds.H }
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, substr) && (!found || area(info) > 0 && (area(best) == 0 || area(info) < area(best))) {
			best, found = info, true
		}
	}
	return best, found
}

func hasAccessContaining(tt *testpreview.Tester, substr string) bool {
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, substr) {
			return true
		}
	}
	return false
}

func hasJumpLatest(tt *testpreview.Tester, a *app) bool {
	_, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentJumpToLatest())
	return ok
}

func click(t *testing.T, tt *testpreview.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

// pressLink presses a link by the words it shows, as a text may be wider than
// the link in it.
func pressLink(t *testing.T, tt *testpreview.Tester, words string) {
	t.Helper()
	link, ok := tt.AccessByRole(ui.RoleLink, words)
	if !ok {
		t.Fatalf("no link %q in %q", words, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: link.Bounds.X + link.Bounds.W/2, Y: link.Bounds.Y + link.Bounds.H/2})
}

func TestNavigationPreservesState(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := svc.CreateSession(proj.ID, "Session Two", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	win1Block := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.chatCtrl().State.EnsurePaneView(win1Block).Draft = "draft-one"

	click(t, tt, "Session Two")
	if a.wsCtrl().EnsureLayout().Blocks[win1Block].SessionID != s2.ID {
		t.Fatal("failed to bind Session Two")
	}
	if got := a.chatCtrl().State.EnsurePaneView(win1Block).Draft; got != "" {
		t.Fatalf("switching to Session Two leaked Session One draft: %q", got)
	}

	click(t, tt, "Session One")
	if a.wsCtrl().EnsureLayout().Blocks[win1Block].SessionID != s1.ID || a.chatCtrl().State.EnsurePaneView(win1Block).Draft != "draft-one" {
		t.Fatal("navigation discarded Session One draft state")
	}
	click(t, tt, "Session Two")
	if a.wsCtrl().EnsureLayout().Blocks[win1Block].SessionID != s2.ID {
		t.Fatal("navigation discarded Session Two session state")
	}
}

func TestSidebarRapidRetarget(t *testing.T) {
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOff} {
		t.Run([]string{"snappy", "natural", "off"}[mode], func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.motion = int(mode)
			tt := newTester(t, a)
			for i := 0; i < 4; i++ {
				tt.Key(ui.Super, ui.KeySlash)
				tt.Advance(45 * time.Millisecond)
			}
			tt.Advance(time.Second)
			if _, hasNewChat := tt.Find("New chat"); a.collapsed || !hasNewChat {
				t.Fatal("rapid toggle did not restore sidebar")
			}
			click(t, tt, "Hide Sidebar")
			tt.Advance(time.Second)
			if !a.collapsed {
				t.Fatal("collapse failed")
			}
			click(t, tt, "Show Sidebar")
			tt.Advance(time.Second)
			if a.collapsed {
				t.Fatal("expand failed")
			}
		})
	}
}

func TestMotionRetargetPositionAndReducedMotion(t *testing.T) {
	var value, target float32 = 1, 1
	mode := kit.MotionSnappy
	tt := testpreview.NewTester(t, func() {
		ui.DynamicOn(live.Of(func() kit.MotionMode { return mode }), func(mode kit.MotionMode) {
			at := kit.SidebarProgress(func() bool { return target == 1 }, mode)
			ui.Watch(at.Get, func(now, _ float32) { value = now })
		})
	}, 100, 100)
	tt.Frame()
	target = 0
	tt.Frame()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	mid := value
	if mid <= 0 || mid >= 1 {
		t.Fatalf("expected intermediate position, got %v", mid)
	}
	target = 1
	tt.Frame()
	if value < mid || value > mid+0.35 { // it turns back from where it is, and has moved for a frame
		t.Fatalf("retarget jumped: %v -> %v", mid, value)
	}
	tt.Advance(time.Second)
	if value != 1 {
		t.Fatal("retarget did not settle")
	}
	target = 0
	mode = kit.MotionOff
	tt.Frame()
	if value != 0 {
		t.Fatal("Off did not jump")
	}
	target = 1
	mode = kit.MotionNatural
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if value != 1 {
		t.Fatal("Reduce Motion did not take effect")
	}
}

func TestSidebarResizeAndKeyboard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	r, ok := tt.Find("Resize Sidebar")
	if !ok {
		t.Fatal("missing divider")
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	tt.MoveTo(ui.Point{X: x + 50, Y: y})
	tt.Release(ui.Point{X: x + 50, Y: y})
	if a.sidebarWidth != kit.Metrics(false).SidebarWidth+50 {
		t.Fatalf("drag width=%v", a.sidebarWidth)
	}
	tt.Key(0, ui.KeyLeft)
	// The keyboard step moves from the width on screen, which is capped at 30%
	// of the 1052pt beside the column of sides (315.6), not from the stored
	// preference (338).
	if math.Abs(float64(a.sidebarWidth-307.6)) > 0.01 {
		t.Fatalf("keyboard width=%v", a.sidebarWidth)
	}
	r, _ = tt.Find("Resize Sidebar")
	x = r.X + r.W/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	tt.MoveTo(ui.Point{X: x - 500, Y: y})
	tt.Release(ui.Point{X: x - 500, Y: y})
	if a.sidebarWidth != 220 {
		t.Fatalf("minimum width=%v", a.sidebarWidth)
	}
	r, _ = tt.Find("Resize Sidebar")
	x = r.X + r.W/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	tt.MoveTo(ui.Point{X: x + 500, Y: y})
	tt.Release(ui.Point{X: x + 500, Y: y})
	if a.sidebarWidth != 380 {
		t.Fatalf("maximum width=%v", a.sidebarWidth)
	}
}

func TestSidebarWidthShrinksWithNarrowWindow(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.sidebarWidth = 380
	tt := newTester(t, a)

	tt.Resize(954, 690)
	tt.Frame()
	sideW := a.wsCtrl().EffectiveSidebarWidth(954)
	if math.Abs(float64(sideW-271.8)) > 0.1 {
		t.Fatalf("narrow sidebar width=%.2f, want 271.8 (30%% of 954 less the column of sides)", sideW)
	}
	grip, ok := tt.Find("Resize Sidebar")
	if !ok {
		t.Fatal("missing divider")
	}
	if math.Abs(float64(grip.X+grip.W/2-workspace.SideColumnWidth-sideW)) > 1 {
		t.Fatalf("divider center=%.2f, want the column and sidebar width %.2f", grip.X+grip.W/2, sideW)
	}

	// Dragging starts from the width on screen, so the first step is visible
	// even though the stored preference is already wider than the cap.
	x, y := grip.X+grip.W/2, grip.Y+grip.H/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	tt.MoveTo(ui.Point{X: x - 40, Y: y})
	tt.Release(ui.Point{X: x - 40, Y: y})
	if a.sidebarWidth != sideW-40 {
		t.Fatalf("narrow drag width=%v, want %v", a.sidebarWidth, sideW-40)
	}

	// The stored preference survives: widening the window restores it.
	a.sidebarWidth = 380
	tt.Resize(1400, 800)
	tt.Frame()
	if got := a.wsCtrl().EffectiveSidebarWidth(1400); got != 380 {
		t.Fatalf("wide sidebar width=%.2f, want 380", got)
	}
	grip, ok = tt.Find("Resize Sidebar")
	if !ok {
		t.Fatal("missing divider after widening")
	}
	if math.Abs(float64(grip.X+grip.W/2-workspace.SideColumnWidth-380)) > 1 {
		t.Fatalf("wide divider center=%.2f, want 380 beside the column", grip.X+grip.W/2)
	}
}

func TestAppearanceFallbackAndNarrowWindow(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.SetWindowActive(false)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, ReduceTransparency: true, HighContrast: true})
		tt.Resize(720, 480)
		tt.Frame()
		if tt.HasText("Agent Session") || !tt.HasText("Open a Project") {
			t.Fatal("expected Open a Project without Agent Session header in narrow window")
		}
		tt.Key(ui.Super, ui.KeySlash)
		tt.Frame()
		tt.Key(ui.Super, ui.KeySlash)
		tt.Frame()
	}
}

// Optional artifacts use the actual MyGo software renderer. Native glass is
// validated separately in the remote macOS window, not inferred from these PNGs.
func TestRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	save := func(name string) {
		t.Helper()
		tt.Frame()
		f, e := os.Create(filepath.Join(dir, name+".png"))
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		if e = png.Encode(f, tt.Image()); e != nil {
			t.Fatal(e)
		}
	}
	save("light-glass")
	a.executeShortcut("pane.split.right")
	tt.MoveTo(ui.Point{X: 10, Y: 10})
	save("split-panes")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	save("dark-split-panes")
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.executeShortcut("pane.close")
	tt.Frame()
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	a.setTestAgentService(svc)
	proj, _, err := svc.AddProject("Kong", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := svc.CreateSession(proj.ID, "Understand repository", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := svc.CreateSession(proj.ID, "Refine sidebar style", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	save("project-sessions")
	a.material = 1
	save("classic")
	a.material = 0
	// applyTheme derives the effective appearance from the preference, so the
	// tester's dark flag alone would still render the light palette.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	save("dark-glass")
	tt.SetWindowActive(false)
	save("inactive")
	tt.SetPreferences(ui.Preferences{ReduceTransparency: true, HighContrast: true})
	save("opaque-contrast")
	tt.SetPreferences(ui.Preferences{})
	tt.SetWindowActive(true)
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Resize(720, 480)
	save("narrow")
	a.collapsed = true
	tt.Frame()
	tt.Advance(time.Second)
	save("collapsed")
}

// Both outer edges must remain visible throughout collapse, including Natural overshoot.
func TestCollapsedPaneRetainsSymmetricOuterInsets(t *testing.T) {
	checkpoints := []time.Duration{
		16 * time.Millisecond,
		48 * time.Millisecond,
		80 * time.Millisecond,
		120 * time.Millisecond,
		180 * time.Millisecond,
		260 * time.Millisecond,
	}
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOff} {
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(mode)
		tt := newTester(t, a)
		gap := kit.Metrics(false).PaneGap
		check := func(settled bool) {
			t.Helper()
			r, ok := tt.Find("Content Pane")
			if !ok {
				t.Fatal("missing content pane")
			}
			left, right := r.X-workspace.SideColumnWidth, float32(1100)-r.X-r.W
			if left < gap-.1 || right < gap-.1 {
				t.Fatalf("mode=%d clipped edge: left=%v right=%v", mode, left, right)
			}
			if settled && (left > gap+.1 || right > gap+.1) {
				t.Fatalf("mode=%d asymmetric collapsed insets: left=%v right=%v", mode, left, right)
			}
		}
		click(t, tt, "Hide Sidebar")
		if mode == kit.MotionOff {
			check(true)
		} else {
			for _, d := range checkpoints {
				tt.Advance(d)
				check(false)
			}
			tt.Advance(300 * time.Millisecond)
			check(true)
		}
		click(t, tt, "Show Sidebar")
		if mode == kit.MotionOff {
			check(false)
		} else {
			for _, d := range checkpoints {
				tt.Advance(d)
				check(false)
			}
			tt.Advance(300 * time.Millisecond)
			check(false)
		}
	}
}

func TestFullscreenChromeAndWindowedRestoration(t *testing.T) {
	for _, density := range []int{0, 1} {
		t.Run([]string{"compact", "comfortable"}[density], func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.density = density
			a.motion = int(kit.MotionOff)
			tt := newTester(t, a)
			windowedPane, ok := tt.Find("Content Pane")
			if !ok {
				t.Fatal("missing windowed content pane")
			}
			windowedExpandedToggle, ok := tt.Find("Hide Sidebar")
			if !ok {
				t.Fatal("missing windowed expanded toggle")
			}
			windowedNewChat, ok := tt.Find("New chat")
			if !ok {
				t.Fatal("missing windowed sidebar header New chat button")
			}
			windowedSearchIn, ok := tt.Find(a.tx().SidebarSearchLabel())
			if !ok {
				t.Fatal("missing windowed sidebar Search input")
			}
			click(t, tt, "Hide Sidebar")
			windowedCollapsed, _ := tt.Find("Content Pane")
			windowedCollapsedToggle, ok := tt.Find("Show Sidebar")
			if !ok {
				t.Fatal("missing windowed collapsed toggle")
			}
			click(t, tt, "Show Sidebar")

			a.winLifecycle.fullScreen = true
			tt.SetTitleBar(ui.TitleBar{})
			tt.Frame()
			toggle, ok := tt.Find("Hide Sidebar")
			if !ok || toggle != windowedExpandedToggle {
				t.Fatalf("fullscreen expanded toggle must retain trailing sidebar position and height: got %+v, want %+v", toggle, windowedExpandedToggle)
			}
			searchIn, ok := tt.Find(a.tx().SidebarSearchLabel())
			if !ok || searchIn != windowedSearchIn {
				t.Fatalf("fullscreen sidebar search must keep the windowed offset: got %+v, want %+v", searchIn, windowedSearchIn)
			}
			newChatBtn, ok := tt.Find("New chat")
			if !ok || newChatBtn != windowedNewChat {
				t.Fatalf("fullscreen sidebar header must keep the windowed offset: got %+v, want %+v", newChatBtn, windowedNewChat)
			}
			pane, ok := tt.Find("Content Pane")
			if !ok || pane != windowedPane {
				t.Fatalf("fullscreen pane must match windowed geometry: got %+v, want %+v", pane, windowedPane)
			}
			click(t, tt, "Hide Sidebar")
			toggle, ok = tt.Find("Show Sidebar")
			// Full screen has no buttons of the window, so this one moves up to
			// the column.
			const besideColumn = workspace.SideColumnWidth + 8
			if !ok || toggle.X != besideColumn || toggle.Y != windowedCollapsedToggle.Y || toggle.H != windowedCollapsedToggle.H {
				t.Fatalf("collapsed fullscreen toggle must stay beside the column: got %+v, want X=%v Y=%v H=%v", toggle, besideColumn, windowedCollapsedToggle.Y, windowedCollapsedToggle.H)
			}
			pane, _ = tt.Find("Content Pane")
			if pane != windowedCollapsed {
				t.Fatalf("collapsed fullscreen pane: got %+v, want %+v", pane, windowedCollapsed)
			}
			a.winLifecycle.fullScreen = false
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
			tt.Frame()
			pane, _ = tt.Find("Content Pane")
			if pane != windowedCollapsed {
				t.Fatalf("windowed insets not restored: %+v", pane)
			}
			toggle, _ = tt.Find("Show Sidebar")
			if toggle != windowedCollapsedToggle {
				t.Fatalf("windowed collapsed toggle not restored: got %+v, want %+v", toggle, windowedCollapsedToggle)
			}
			click(t, tt, "Show Sidebar")
			tt.Frame()
			toggle, _ = tt.Find("Hide Sidebar")
			if toggle != windowedExpandedToggle {
				t.Fatalf("windowed expanded toggle not restored: got %+v, want %+v", toggle, windowedExpandedToggle)
			}
			newChatBtn, ok = tt.Find("New chat")
			if !ok || newChatBtn != windowedNewChat {
				t.Fatalf("windowed sidebar header button bounds not restored: got %+v, want %+v", newChatBtn, windowedNewChat)
			}
		})
	}
}

func TestSidebarToggleAlignmentAndMotion(t *testing.T) {
	setupApp := func(t *testing.T) *app {
		t.Helper()
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.material = 1
		proj := agentproto.Project{ID: "proj-1", Name: "Kong", RootPath: t.TempDir()}
		sess := agentproto.Session{ID: "sess-1", ProjectID: proj.ID, Title: "New Session", Status: "idle"}
		a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
			Projects: []agentproto.Project{proj},
			Sessions: []agentproto.Session{sess},
		})
		a.chatCtrl().BindActivePaneToSession(sess.ID)
		return a
	}

	t.Run("expanded-and-collapsed-alignment", func(t *testing.T) {
		a := setupApp(t)
		a.motion = int(kit.MotionOff)
		tt := newTester(t, a)
		m := a.tx()

		// Expanded left sidebar: toggle aligns vertically with pane header controls,
		// and the single-row sidebar header keeps Search beside the 28x28 New chat icon button.
		for _, w := range []float32{220, kit.Metrics(false).SidebarWidth, 380} {
			a.sidebarWidth = w
			tt.Frame()
			toggle, ok := tt.Find(m.HideSidebar())
			if !ok {
				t.Fatalf("width=%v: missing Hide Sidebar", w)
			}
			searchIn, ok := tt.Find(m.SidebarSearchLabel())
			if !ok {
				t.Fatalf("width=%v: missing sidebar Search input", w)
			}
			newBtn, ok := tt.Find(m.SidebarNewChat())
			if !ok {
				t.Fatalf("width=%v: missing sidebar New chat button", w)
			}
			splitBtn, ok := tt.Find(m.WorkspaceMenuTooltip())
			if !ok {
				t.Fatalf("width=%v: missing workspace header menu button", w)
			}
			toggleCY := toggle.Y + toggle.H/2
			splitCY := splitBtn.Y + splitBtn.H/2
			if math.Abs(float64(toggleCY-splitCY)) > 0.1 {
				t.Fatalf("width=%v expanded Y center mismatch: toggle=%.2f split=%.2f", w, toggleCY, splitCY)
			}
			if newBtn.X < workspace.SideColumnWidth || newBtn.X+newBtn.W > workspace.SideColumnWidth+w || math.Abs(float64(newBtn.W-28)) > 0.5 || math.Abs(float64(newBtn.H-28)) > 0.5 {
				t.Fatalf("width=%v expected compact 28x28 New chat icon button inside sidebar, bounds=%+v", w, newBtn)
			}
			if searchIn.X+searchIn.W > newBtn.X {
				t.Fatalf("width=%v Search overlapped New chat button: search=%+v new=%+v", w, searchIn, newBtn)
			}
			if math.Abs(float64((searchIn.Y+searchIn.H/2)-(newBtn.Y+newBtn.H/2))) > 0.5 {
				t.Fatalf("width=%v Search and New chat not vertically aligned: search=%+v new=%+v", w, searchIn, newBtn)
			}
			if gapY := newBtn.Y - (toggle.Y + toggle.H); gapY < 6 {
				t.Fatalf("width=%v insufficient gap between toggle and New chat: %.2f", w, gapY)
			}
			if _, ok := tt.Find(m.NavBack()); ok {
				t.Fatalf("width=%v unexpected titlebar NavBack button", w)
			}
			if _, ok := tt.Find(m.NavForward()); ok {
				t.Fatalf("width=%v unexpected titlebar NavForward button", w)
			}
		}

		// Collapsed left sidebar: toggle clears traffic lights & [KO] badge and
		// shares exact vertical ink centerline with [KO] badge and pane header.
		a.sidebarWidth = kit.Metrics(false).SidebarWidth
		tt.Frame()
		click(t, tt, m.HideSidebar())
		toggle, ok := tt.Find(m.ShowSidebar())
		if !ok {
			t.Fatal("missing Show Sidebar when collapsed")
		}
		if _, ok := tt.Find(m.NavBack()); ok {
			t.Fatal("unexpected collapsed NavBack button")
		}
		if _, ok := tt.Find(m.NavForward()); ok {
			t.Fatal("unexpected collapsed NavForward button")
		}
		splitBtn, ok := tt.Find(m.WorkspaceMenuTooltip())
		if !ok {
			t.Fatal("missing workspace header menu button when collapsed")
		}
		if math.Abs(float64((toggle.Y+toggle.H/2)-(splitBtn.Y+splitBtn.H/2))) > 0.1 {
			t.Fatalf("collapsed Y center mismatch: toggle=%.2f split=%.2f", toggle.Y+toggle.H/2, splitBtn.Y+splitBtn.H/2)
		}
		var koBadge ui.Rect
		hasKOBadge := false
		for _, info := range tt.AccessAll() {
			if info.Name == m.AgentHeaderProjectCrumb("Kong") && info.Bounds.W > 0 && info.Bounds.Y < 48 {
				koBadge = info.Bounds
				hasKOBadge = true
				break
			}
		}
		if !hasKOBadge {
			t.Fatal("missing project breadcrumb in pane header")
		}
		if koBadge.X-(toggle.X+toggle.W) < 14 {
			t.Fatalf("collapsed chrome too close to KO badge: toggleRight=%.1f koLeft=%.1f", toggle.X+toggle.W, koBadge.X)
		}

		img := tt.Image()
		inkCenterY := func(x0, y0, x1, y1 int, bgX, bgY int) float64 {
			bg := img.RGBAAt(bgX, bgY)
			absDiff := func(u, v uint8) int {
				if u > v {
					return int(u - v)
				}
				return int(v - u)
			}
			minY, maxY := y1, -1
			for y := y0; y <= y1; y++ {
				for x := x0; x <= x1; x++ {
					px := img.RGBAAt(x, y)
					if absDiff(px.R, bg.R) > 10 || absDiff(px.G, bg.G) > 10 || absDiff(px.B, bg.B) > 10 {
						if y < minY {
							minY = y
						}
						if y > maxY {
							maxY = y
						}
					}
				}
			}
			if maxY < 0 {
				t.Fatalf("no ink found in rect (%d,%d)-(%d,%d)", x0, y0, x1, y1)
			}
			return float64(minY+maxY) / 2.0
		}
		toggleInkCY := inkCenterY(int(toggle.X)+2, int(toggle.Y)+2, int(toggle.X+toggle.W)-2, int(toggle.Y+toggle.H)-2, int(toggle.X)+1, int(toggle.Y)+1)
		koInkCY := inkCenterY(int(koBadge.X)-2, 7, int(koBadge.X+koBadge.W)+2, 29, int(koBadge.X)-5, 4)
		if math.Abs(toggleInkCY-koInkCY) > 1.5 {
			t.Fatalf("rendered ink vertical center mismatch: toggleInkCY=%.2f koBadgeInkCY=%.2f", toggleInkCY, koInkCY)
		}
	})

	t.Run("motion-modes-track-edge-and-reduce-motion", func(t *testing.T) {
		checkpoints := []time.Duration{
			48 * time.Millisecond,
			96 * time.Millisecond,
		}
		a := setupApp(t)
		tt := newTester(t, a)
		tt.Resize(1040, 520)
		m := a.tx()
		// A folded sidebar leaves its button beside the one of the column of sides.
		const collapsedX = 72 + 4 // after the window's own buttons

		for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOff} {
			a.collapsed = false
			a.motion = int(mode)
			tt.SetPreferences(ui.Preferences{})
			tt.Frame()

			assertFrame := func() {
				t.Helper()
				label := m.HideSidebar()
				if a.collapsed {
					label = m.ShowSidebar()
				}
				toggle, ok := tt.Find(label)
				if !ok {
					t.Fatalf("mode=%d missing toggle %q", mode, label)
				}
				if toggle.X < collapsedX-0.1 {
					t.Fatalf("mode=%d toggle overlapped the column of sides: X=%.2f", mode, toggle.X)
				}
				if splitBtn, ok := tt.Find(m.LayoutSplitH()); ok {
					if math.Abs(float64((toggle.Y+toggle.H/2)-(splitBtn.Y+splitBtn.H/2))) > 0.1 {
						t.Fatalf("mode=%d Y center drifted during animation: toggle=%.2f split=%.2f", mode, toggle.Y+toggle.H/2, splitBtn.Y+splitBtn.H/2)
					}
				}
				if toggle.X > collapsedX+0.5 {
					if newBtn, ok := tt.Find(m.SidebarNewChat()); ok {
						if newBtn.X < 0 || newBtn.X+newBtn.W > toggle.X+toggle.W+20 {
							t.Fatalf("mode=%d New chat overflowed sidebar right=%0.2f (btn=%+v toggle=%+v)", mode, toggle.X+toggle.W+20, newBtn, toggle)
						}
					}
				}
			}

			click(t, tt, m.HideSidebar())
			if mode == kit.MotionOff {
				if tg, ok := tt.Find(m.ShowSidebar()); !ok || tg.X != collapsedX {
					t.Fatalf("motionOff did not jump immediately to collapsed X=%v: %+v", collapsedX, tg)
				}
			} else {
				for _, d := range checkpoints {
					tt.Advance(d)
					assertFrame()
				}
				tt.Advance(320 * time.Millisecond)
			}
			assertFrame()

			click(t, tt, m.ShowSidebar())
			if mode == kit.MotionOff {
				wantExpandedX := workspace.SideColumnWidth + kit.Metrics(false).SidebarWidth - 36
				if tg, ok := tt.Find(m.HideSidebar()); !ok || tg.X != wantExpandedX {
					t.Fatalf("motionOff did not jump immediately to expanded X=%.0f: %+v", wantExpandedX, tg)
				}
			} else {
				for _, d := range checkpoints {
					tt.Advance(d)
					assertFrame()
				}
				tt.Advance(320 * time.Millisecond)
			}
			assertFrame()
		}

		// OS ReduceMotion must jump immediately even when app motion is Natural.
		a.collapsed = false
		a.motion = int(kit.MotionNatural)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		tt.Frame()
		click(t, tt, m.HideSidebar())
		if tg, ok := tt.Find(m.ShowSidebar()); !ok || tg.X != collapsedX {
			t.Fatalf("ReduceMotion did not jump immediately to X=%v: %+v", collapsedX, tg)
		}
	})
}

func (a *app) setSettingsErrorForServer(serverID, msg string) {
	a.settingsErrKind = errNone
	a.settingsErr = nil
	a.settingsError = strings.TrimSpace(msg)
	if a.settingsError != "" {
		a.settingsErrServerID = normalizeServerID(serverID)
	} else {
		a.settingsErrServerID = ""
	}
}
