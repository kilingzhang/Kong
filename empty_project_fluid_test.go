package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func newEmptyFluidTestApp(lang string, material int, dark bool, motion kit.MotionMode) *app {
	a := newApp()
	a.prefs.Interface.Language = lang
	a.prefs.Interface.Material = material
	a.material = material
	if dark {
		a.prefs.Interface.Scheme = 2
	} else {
		a.prefs.Interface.Scheme = 1
	}
	a.prefs.Interface.Motion = int(motion)
	a.motion = int(motion)
	a.prefs.Interface.OnboardingCompleted = true
	a.shell().Onboarding.Open = false
	return a
}

func findEmptyPaneAddButton(t *testing.T, tt *testpreview.Tester, label string, pane ui.Rect) ui.AccessInfo {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == label {
			b := info.Bounds
			if b.W > 0 && b.H > 0 &&
				b.X >= pane.X && b.X+b.W <= pane.X+pane.W &&
				b.Y >= pane.Y && b.Y+b.H <= pane.Y+pane.H {
				return info
			}
		}
	}
	t.Fatalf("missing empty-pane button %q inside pane %+v", label, pane)
	return ui.AccessInfo{}
}

func sampleModeRGBA(img image.Image, r image.Rectangle) color.RGBA {
	ab := img.Bounds().Intersect(r)
	counts := make(map[color.RGBA]int, 16)
	var best color.RGBA
	bestN := -1
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			counts[c]++
			if counts[c] > bestN {
				best = c
				bestN = counts[c]
			}
		}
	}
	return best
}

func maxRGBDelta(a, b color.RGBA) int {
	dr := int(a.R) - int(b.R)
	if dr < 0 {
		dr = -dr
	}
	dg := int(a.G) - int(b.G)
	if dg < 0 {
		dg = -dg
	}
	db := int(a.B) - int(b.B)
	if db < 0 {
		db = -db
	}
	return max(dr, max(dg, db))
}

func countRegionDeltaPixels(img image.Image, r image.Rectangle, base color.RGBA, minDelta int) (count int, maxDelta int) {
	ab := img.Bounds().Intersect(r)
	for y := ab.Min.Y; y < ab.Max.Y; y++ {
		for x := ab.Min.X; x < ab.Max.X; x++ {
			px := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			d := maxRGBDelta(px, base)
			if d > maxDelta {
				maxDelta = d
			}
			if d >= minDelta {
				count++
			}
		}
	}
	return count, maxDelta
}

func TestEmptyProjectFluidAppearanceAndSanctuary(t *testing.T) {
	cases := []struct {
		name     string
		lang     string
		material int
		dark     bool
	}{
		{name: "dark-classic-en", lang: "en", material: 1, dark: true},
		{name: "light-classic-en", lang: "en", material: 1, dark: false},
		{name: "dark-glass-en", lang: "en", material: 0, dark: true},
		{name: "light-glass-zh", lang: "zh-Hans", material: 0, dark: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			a := newEmptyFluidTestApp(tc.lang, tc.material, tc.dark, kit.MotionSnappy)
			tt := newTester(t, a)
			tt.SetDark(tc.dark)
			tt.SetVibrancy(tc.material == 0)
			tt.Frame()

			m := a.msg()
			pane, ok := tt.Find(m.ContentPaneLabel())
			if !ok {
				t.Fatalf("missing %q pane", m.ContentPaneLabel())
			}

			titleRect, ok := tt.Find(m.AgentEmptyNoProjectTitle())
			if !ok {
				t.Fatalf("missing %q heading", m.AgentEmptyNoProjectTitle())
			}
			bodyRect, ok := tt.Find(m.AgentEmptyNoProjectBody())
			if !ok {
				t.Fatalf("missing %q body", m.AgentEmptyNoProjectBody())
			}
			btnInfo := findEmptyPaneAddButton(t, tt, m.AgentAddProject(), pane)
			btnRect := btnInfo.Bounds
			if btnRect.H < 34 || btnRect.W < 110 {
				t.Fatalf("expected elevated empty-pane CTA button (>=110x34), got %+v", btnRect)
			}

			// When project filter popover is closed, Add Project… exists only in the empty pane (not in sidebar).
			countAddProjectButtons := func() int {
				n := 0
				for _, info := range tt.AccessAll() {
					if info.Role == ui.RoleButton && info.Name == m.AgentAddProject() {
						n++
					}
				}
				return n
			}
			if got := countAddProjectButtons(); got != 1 {
				t.Fatalf("expected exactly 1 %q button when project filter is closed, got %d", m.AgentAddProject(), got)
			}

			// Centered sanctuary callout inside the pane.
			paneCX := pane.X + pane.W*0.5
			if diff := math.Abs(float64((titleRect.X + titleRect.W*0.5) - paneCX)); diff > 28 {
				t.Fatalf("heading not horizontally centered in pane: title=%+v pane=%+v", titleRect, pane)
			}
			if diff := math.Abs(float64((bodyRect.X + bodyRect.W*0.5) - paneCX)); diff > 12 {
				t.Fatalf("body not horizontally centered in pane: body=%+v pane=%+v", bodyRect, pane)
			}
			if diff := math.Abs(float64((btnRect.X + btnRect.W*0.5) - paneCX)); diff > 12 {
				t.Fatalf("button not horizontally centered in pane: btn=%+v pane=%+v", btnRect, pane)
			}
			if titleRect.Y < pane.Y+pane.H*0.25 || btnRect.Y+btnRect.H > pane.Y+pane.H*0.75 {
				t.Fatalf("sanctuary callout not vertically centered in pane: title=%+v btn=%+v pane=%+v", titleRect, btnRect, pane)
			}

			// Fluid container begins below the 36pt pane header.
			hdrH := kit.Metrics(false).PaneHeaderHeight
			boxX := int(math.Round(float64(pane.X)))
			boxY := int(math.Round(float64(pane.Y + hdrH)))
			boxW := int(math.Round(float64(pane.W)))
			boxH := int(math.Round(float64(pane.H - hdrH)))

			img := tt.Image()
			base := sampleModeRGBA(img, image.Rect(boxX+4, boxY+boxH-18, boxX+18, boxY+boxH-4))

			// Upper-left canopy and lower-right billow must show crisp pixel-matrix tiles.
			upperLeft := image.Rect(boxX+45, boxY+28, boxX+int(float64(boxW)*0.40), boxY+int(float64(boxH)*0.36))
			lowerRight := image.Rect(boxX+int(float64(boxW)*0.62), boxY+int(float64(boxH)*0.46), boxX+boxW-45, boxY+boxH-32)
			ulCount, _ := countRegionDeltaPixels(img, upperLeft, base, 20)
			lrCount, _ := countRegionDeltaPixels(img, lowerRight, base, 20)
			if ulCount < 30 || lrCount < 30 {
				t.Fatalf("expected visible fluid tiles in upper-left (%d) and lower-right (%d) regions (base=%+v)", ulCount, lrCount, base)
			}

			// Preserved 22pt perimeter margin: within 3..18pt of fluid box edges (inset from 12pt rounded window corners)
			// only subtle lattice lines/intersections (delta <= 16) exist, with zero fluid tiles or sparks.
			perimeterStrips := []image.Rectangle{
				image.Rect(boxX+3, boxY+16, boxX+18, boxY+boxH-16),
				image.Rect(boxX+boxW-18, boxY+16, boxX+boxW-3, boxY+boxH-16),
				image.Rect(boxX+16, boxY+3, boxX+boxW-16, boxY+18),
				image.Rect(boxX+16, boxY+boxH-18, boxX+boxW-16, boxY+boxH-3),
			}
			for i, strip := range perimeterStrips {
				if n, maxD := countRegionDeltaPixels(img, strip, base, 20); n > 0 {
					t.Fatalf("perimeter strip %d (%v) leaked %d fluid pixels (maxDelta=%d, base=%+v)", i, strip, n, maxD, base)
				}
			}

			// With zero projects, filter and add-project buttons stay hidden from the sidebar header,
			// while Search and New chat share the single-row header centerline.
			if _, ok := tt.AccessByRole(ui.RoleButton, m.SidebarProjectFilter()); ok {
				t.Fatalf("did not expect %q button in sidebar header when there are no projects", m.SidebarProjectFilter())
			}
			searchRect, okSearch := tt.AccessByRole(ui.RoleTextField, m.SidebarSearchLabel())
			newRect, okNew := tt.AccessByRole(ui.RoleButton, m.SidebarNewChat())
			if !okSearch || !okNew {
				t.Fatalf("missing Search (%v) or New chat (%v) in empty-project sidebar header", okSearch, okNew)
			}
			if math.Abs(float64((searchRect.Bounds.Y+searchRect.Bounds.H/2)-(newRect.Bounds.Y+newRect.Bounds.H/2))) > 0.5 {
				t.Fatalf("expected Search %+v and New chat %+v on the same horizontal row", searchRect.Bounds, newRect.Bounds)
			}
		})
	}
}

func TestEmptyProjectFluidAnimationAndMotionModes(t *testing.T) {
	t.Run("snappy-and-natural-evolution", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

		runMode := func(mode kit.MotionMode) (int, float64) {
			a := newEmptyFluidTestApp("en", 1, true, mode)
			tt := newTester(t, a)
			tt.SetDark(true)
			tt.SetVibrancy(false)
			tt.Frame()

			pane, ok := tt.Find(a.msg().ContentPaneLabel())
			if !ok {
				t.Fatal("missing Content Pane")
			}
			blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
			pv := a.chatCtrl().State.EnsurePaneView(blkID)
			startFlow := pv.EmptyFluid.FlowTime

			fluidRect := image.Rect(int(pane.X+30), int(pane.Y+50), int(pane.X+pane.W-30), int(pane.Y+pane.H-30))
			img0 := tt.Image()
			tt.Advance(240 * time.Millisecond)
			tt.Frame()
			img1 := tt.Image()

			diff := regionDiffCount(img0, img1, fluidRect)
			if diff <= 100 {
				t.Fatalf("mode=%d expected fluid to evolve over 240ms, diff=%d", mode, diff)
			}
			return diff, pv.EmptyFluid.FlowTime - startFlow
		}

		_, snappyDelta := runMode(kit.MotionSnappy)
		_, naturalDelta := runMode(kit.MotionNatural)
		if snappyDelta <= 0.15 || naturalDelta <= 0.12 {
			t.Fatalf("expected positive flowTime advance, got snappy=%v natural=%v", snappyDelta, naturalDelta)
		}
		if naturalDelta >= snappyDelta {
			t.Fatalf("expected motionNatural (0.86x) flowTime delta < motionSnappy, got natural=%v snappy=%v", naturalDelta, snappyDelta)
		}
	})

	t.Run("sky-wave-and-unblocked-add-button", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

		// Reference app without pointer click for exact wave-pixel comparison.
		ref := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
		ttRef := newTester(t, ref)
		ttRef.SetDark(true)
		ttRef.SetVibrancy(false)
		ttRef.Frame()

		a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
		tt := newTester(t, a)
		tt.SetDark(true)
		tt.SetVibrancy(false)
		tt.Frame()

		pane, ok := tt.Find(a.msg().ContentPaneLabel())
		if !ok {
			t.Fatal("missing Content Pane")
		}
		blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		pv := a.chatCtrl().State.EnsurePaneView(blkID)

		skyX := pane.X + pane.W*0.30
		skyY := pane.Y + pane.H*0.28
		prevHead := pv.EmptyFluid.WaveHead

		tt.Press(skyX, skyY)
		tt.Release(skyX, skyY)
		tt.Advance(90 * time.Millisecond)
		tt.Frame()

		ttRef.Advance(90 * time.Millisecond)
		ttRef.Frame()

		if pv.EmptyFluid.WaveHead != prevHead+1 {
			t.Fatalf("expected sky pointer press to increment waveHead from %d to %d, got %d", prevHead, prevHead+1, pv.EmptyFluid.WaveHead)
		}
		if !pv.EmptyFluid.Waves[prevHead%len(pv.EmptyFluid.Waves)].Active {
			t.Fatal("expected emitted wave to be active")
		}
		waveRect := image.Rect(int(skyX-120), int(skyY-120), int(skyX+120), int(skyY+120))
		if diff := regionDiffCount(ttRef.Image(), tt.Image(), waveRect); diff <= 20 {
			t.Fatalf("expected emitted wave pixels near (%v,%v), diff=%d", skyX, skyY, diff)
		}

		// Verify the empty-pane Add Project… button still receives pointer events cleanly.
		btn := findEmptyPaneAddButton(t, tt, a.msg().AgentAddProject(), pane)
		bx := btn.Bounds.X + btn.Bounds.W*0.5
		by := btn.Bounds.Y + btn.Bounds.H*0.5
		btnRect := image.Rect(int(btn.Bounds.X), int(btn.Bounds.Y), int(btn.Bounds.X+btn.Bounds.W), int(btn.Bounds.Y+btn.Bounds.H))
		beforeBtn := tt.Image()
		tt.Move(bx, by)
		tt.Press(bx, by)
		tt.Frame()
		pressedBtn := tt.Image()
		if diff := regionDiffCount(beforeBtn, pressedBtn, btnRect); diff == 0 {
			t.Fatal("expected Add Project… button to respond to pointer hover/press without being blocked by empty-pane backdrop")
		}
		// Release off-button so native file dialog is not spawned in headless tests.
		tt.Move(skyX, skyY)
		tt.Release(skyX, skyY)
	})

	t.Run("split-panes-own-independent-fluid-state", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
		a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
		tt := newTester(t, a)
		tt.SetDark(true)
		tt.SetVibrancy(false)
		tt.Frame()

		wl := a.wsCtrl().EnsureLayout()
		anchorID := wl.ActiveWindow().FocusedBlockID
		if id := wl.SplitBlockWithPercent(anchorID, "horizontal", blockKindAgentChat, 50); id == "" {
			t.Fatal("failed to split the empty chat pane")
		}
		tt.Frame()

		win := a.layout.ActiveWindow()
		var ids []string
		kit.CollectLeafBlockIDs(win.Layers[0].Layout, &ids)
		if len(ids) != 2 {
			t.Fatalf("expected 2 split blocks, got %d", len(ids))
		}
		leftPV := a.chatCtrl().State.EnsurePaneView(ids[0])
		rightPV := a.chatCtrl().State.EnsurePaneView(ids[1])
		if leftPV == rightPV || !leftPV.EmptyFluid.Initialized || !rightPV.EmptyFluid.Initialized {
			t.Fatalf("expected independent initialized emptyFluid per split pane: left=%v right=%v", leftPV.EmptyFluid.Initialized, rightPV.EmptyFluid.Initialized)
		}

		_, rightPane := splitPaneBounds(t, tt, a.msg().ContentPaneLabel())
		rightSkyX := rightPane.X + rightPane.W*0.30
		rightSkyY := rightPane.Y + rightPane.H*0.30

		tt.Press(rightSkyX, rightSkyY)
		tt.Release(rightSkyX, rightSkyY)
		tt.Advance(80 * time.Millisecond)
		tt.Frame()

		if rightPV.EmptyFluid.WaveHead == 0 || leftPV.EmptyFluid.WaveHead != 0 {
			t.Fatalf("expected wave only in clicked right pane: leftHead=%d rightHead=%d", leftPV.EmptyFluid.WaveHead, rightPV.EmptyFluid.WaveHead)
		}
		if !rightPV.EmptyFluid.Waves[0].Active || leftPV.EmptyFluid.Waves[0].Active {
			t.Fatalf("expected active wave isolated to right pane: leftActive=%v rightActive=%v", leftPV.EmptyFluid.Waves[0].Active, rightPV.EmptyFluid.Waves[0].Active)
		}

		// Advancing again updates each pane's own lastTick independently.
		prevLeftTick := leftPV.EmptyFluid.LastTick
		prevRightTick := rightPV.EmptyFluid.LastTick
		tt.Advance(80 * time.Millisecond)
		tt.Frame()
		if !leftPV.EmptyFluid.LastTick.After(prevLeftTick) || !rightPV.EmptyFluid.LastTick.After(prevRightTick) {
			t.Fatalf("expected independent lastTick updates in both split panes")
		}
	})

	t.Run("window-hidden-pauses-fluid-frames", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
		a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
		tt := newTester(t, a)
		tt.SetDark(true)
		tt.SetVibrancy(false)
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
		tt.Frame()

		blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		pv := a.chatCtrl().State.EnsurePaneView(blkID)
		ftRunning := pv.EmptyFluid.FlowTime
		if ftRunning <= 4.2 {
			t.Fatalf("expected active emptyFluid flowTime to advance, got %v", ftRunning)
		}

		tt.SetWindowHidden(true)
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		if pv.EmptyFluid.FlowTime != ftRunning {
			t.Fatalf("expected hidden window to freeze emptyFluid flowTime at %v, got %v", ftRunning, pv.EmptyFluid.FlowTime)
		}

		tt.SetWindowHidden(false)
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
		if pv.EmptyFluid.FlowTime <= ftRunning {
			t.Fatalf("expected restored window to resume emptyFluid flowTime after %v, got %v", ftRunning, pv.EmptyFluid.FlowTime)
		}
	})
}

func TestEmptyProjectFluidOffAndReduceMotion(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	// 1. Animation Style: Off freezes pixels and suppresses click waves.
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionOff)
	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	pane, ok := tt.Find(a.msg().ContentPaneLabel())
	if !ok {
		t.Fatal("missing Content Pane")
	}
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	off0 := tt.Image()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	off1 := tt.Image()
	if diff := imageDiffCount(off0, off1); diff != 0 {
		t.Fatalf("expected zero pixel diff over 500ms under motionOff, got %d", diff)
	}

	skyX := pane.X + pane.W*0.28
	skyY := pane.Y + pane.H*0.28
	tt.Press(skyX, skyY)
	tt.Release(skyX, skyY)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if pv.EmptyFluid.WaveHead != 0 {
		t.Fatalf("expected zero waves emitted on click under motionOff, got waveHead=%d", pv.EmptyFluid.WaveHead)
	}
	if diff := imageDiffCount(off1, tt.Image()); diff != 0 {
		t.Fatalf("expected zero pixel diff after sky click under motionOff, got %d", diff)
	}

	// 2. OS ReduceMotion freezes fluid and suppresses click waves even under Snappy.
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	rm0 := tt.Image()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	rm1 := tt.Image()
	if diff := imageDiffCount(rm0, rm1); diff != 0 {
		t.Fatalf("expected zero pixel diff over 500ms under ReduceMotion, got %d", diff)
	}

	tt.Press(skyX, skyY)
	tt.Release(skyX, skyY)
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if pv.EmptyFluid.WaveHead != 0 {
		t.Fatalf("expected zero waves emitted on click under ReduceMotion, got waveHead=%d", pv.EmptyFluid.WaveHead)
	}
	if diff := imageDiffCount(rm1, tt.Image()); diff != 0 {
		t.Fatalf("expected zero pixel diff after sky click under ReduceMotion, got %d", diff)
	}
}

func TestEmptyProjectFluidTransitionsToNewSessionCosmos(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
	a.setTestAgentService(h.svc)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	m := a.msg()
	if !tt.HasText(m.AgentEmptyNoProjectTitle()) || tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatalf("expected initial empty-project state before adding project")
	}

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.chatCtrl().AgentAddProject("Cosmos-Repo", h.repoDir, blkID)
	tt.Frame()

	if tt.HasText(m.AgentEmptyNoProjectTitle()) {
		t.Fatalf("expected empty-project heading %q to clear after adding project", m.AgentEmptyNoProjectTitle())
	}
	if !tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatalf("expected transition to new-session cosmos heading %q", m.AgentEmptySessionReady())
	}

	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(m.AgentEmptySessionReady()) {
		t.Fatalf("expected new-session cosmos heading %q to remain visible after animation", m.AgentEmptySessionReady())
	}
}

func TestEmptyProjectDropFolderAddsProject(t *testing.T) {
	t.Run("drop-folder", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
		h := newAgentTestHarness(t, nil)
		a := newEmptyFluidTestApp("en", 1, true, kit.MotionSnappy)
		a.setTestAgentService(h.svc)

		tt := newTester(t, a)
		tt.SetDark(true)
		tt.SetVibrancy(false)
		tt.Frame()

		m := a.msg()
		pane, ok := tt.Find(m.ContentPaneLabel())
		if !ok {
			t.Fatalf("missing %q pane", m.ContentPaneLabel())
		}

		if !tt.DropFiles(pane.X+pane.W*0.5, pane.Y+pane.H*0.5, h.repoDir) {
			t.Fatal("expected empty-project pane to accept dropped project folder")
		}
		if tt.HasText(m.AgentEmptyNoProjectTitle()) {
			t.Fatalf("expected empty-project heading %q to clear after folder drop", m.AgentEmptyNoProjectTitle())
		}
		if len(a.chatCtrl().State.Index.Projects) != 1 || a.chatCtrl().State.Index.Projects[0].Name != filepath.Base(h.repoDir) {
			t.Fatalf("expected dropped folder %q to be added as project, got %+v", filepath.Base(h.repoDir), a.chatCtrl().State.Index.Projects)
		}
		if !tt.HasText(m.AgentEmptySessionReady()) {
			t.Fatalf("expected dropped folder to transition pane to %q", m.AgentEmptySessionReady())
		}
	})

	t.Run("drop-file-resolves-parent-dir", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
		h := newAgentTestHarness(t, nil)
		a := newEmptyFluidTestApp("en", 0, false, kit.MotionSnappy)
		a.setTestAgentService(h.svc)

		dropDir := filepath.Join(t.TempDir(), "Dropped-Parent-Repo")
		if err := os.MkdirAll(dropDir, 0o755); err != nil {
			t.Fatal(err)
		}
		readme := filepath.Join(dropDir, "README.md")
		if err := os.WriteFile(readme, []byte("# Drop test\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		tt := newTester(t, a)
		tt.SetDark(false)
		tt.SetVibrancy(true)
		tt.Frame()

		m := a.msg()
		pane, ok := tt.Find(m.ContentPaneLabel())
		if !ok {
			t.Fatalf("missing %q pane", m.ContentPaneLabel())
		}

		if !tt.DropFiles(pane.X+pane.W*0.5, pane.Y+pane.H*0.5, readme, filepath.Join(dropDir, "missing.txt"), "") {
			t.Fatal("expected empty-project pane to accept dropped file inside workspace directory")
		}
		if tt.HasText(m.AgentEmptyNoProjectTitle()) {
			t.Fatalf("expected empty-project heading %q to clear after file drop", m.AgentEmptyNoProjectTitle())
		}
		wantDir := dropDir
		if resolved, err := filepath.EvalSymlinks(dropDir); err == nil {
			wantDir = resolved
		}
		if len(a.chatCtrl().State.Index.Projects) != 1 || a.chatCtrl().State.Index.Projects[0].Name != "Dropped-Parent-Repo" || a.chatCtrl().State.Index.Projects[0].RootPath != wantDir {
			t.Fatalf("expected parent dir %q to be added once, got %+v", wantDir, a.chatCtrl().State.Index.Projects)
		}
		if !tt.HasText(m.AgentEmptySessionReady()) {
			t.Fatalf("expected dropped file's parent dir to transition pane to %q", m.AgentEmptySessionReady())
		}
	})
}

func TestEmptyProjectFluidRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	save := func(name string, tt *testpreview.Tester) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	newArtifactTester := func(lang string, material int, dark bool) (*app, *testpreview.Tester) {
		a := newEmptyFluidTestApp(lang, material, dark, kit.MotionSnappy)
		tt := testpreview.NewTester(t, a.view, 1357, 862)
		tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
		tt.SetDark(dark)
		tt.SetVibrancy(material == 0)
		tt.Frame()
		tt.Advance(220 * time.Millisecond)
		return a, tt
	}

	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	_, ttDark := newArtifactTester("en", 1, true)
	save("empty-project-dark-en", ttDark)

	_, ttLight := newArtifactTester("en", 1, false)
	save("empty-project-light-en", ttLight)

	_, ttGlassZh := newArtifactTester("zh-Hans", 0, false)
	save("empty-project-glass-light-zh", ttGlassZh)

	aSplit, ttSplit := newArtifactTester("en", 1, true)
	click(t, ttSplit, aSplit.msg().LayoutSplitH())
	ttSplit.Advance(120 * time.Millisecond)
	save("empty-project-split-dark", ttSplit)

	_, ttRM := newArtifactTester("en", 1, true)
	ttRM.SetPreferences(ui.Preferences{ReduceMotion: true})
	save("empty-project-reduced-motion", ttRM)
}
