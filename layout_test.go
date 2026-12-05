package main

import (
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"math"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/testpreview"

	"github.com/egoist/mygo/ui"
)

func splitPaneBounds(t *testing.T, tt *testpreview.Tester, paneLabel string) (ui.Rect, ui.Rect) {
	t.Helper()
	var panes []ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Name == paneLabel {
			panes = append(panes, info.Bounds)
		}
	}
	if len(panes) < 2 {
		t.Fatalf("expected at least 2 %q panes, got %d", paneLabel, len(panes))
	}
	left, right := panes[0], panes[1]
	if right.X < left.X {
		left, right = right, left
	}
	return left, right
}

func TestWindowLayerSplitNodeAndDemoBlocks(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)

	// 1. Default Window 1 shows Open a Project empty workspace state without an Agent Session pane title and omits redundant Window 1 tab in vertical sidebar.
	if _, hasAdd := tt.Find("Add Project…"); !hasAdd || tt.HasText("Agent Session") || !tt.HasText("Open a Project") {
		t.Fatal("expected initial Open a Project pane without Agent Session header and with sidebar controls")
	}
	if tt.HasText("Window 1") {
		t.Fatal("did not expect Window 1 tab row in vertical sidebar")
	}

	// 2. Split Window 1 horizontally into 2 tiled Agent Session panes.
	if !a.executeShortcut("pane.split.right") {
		t.Fatal("pane.split.right failed")
	}
	tt.Frame()

	// Verify SplitNode tree structure (2 tiled leaves).
	win := a.layout.ActiveWindow()
	var ids []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &ids)
	if len(ids) != 2 {
		t.Fatalf("expected 2 tiled split leaves, got %d", len(ids))
	}

	// 3. Test Swap and Zoom on the tiled SplitNode tree.
	firstBeforeSwap := ids[0]
	a.layout.SwapWithNext(win.FocusedBlockID)
	tt.Frame()
	ids = nil
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &ids)
	if ids[0] == firstBeforeSwap {
		t.Fatal("Swap did not swap tiled split leaves")
	}

	a.executeShortcut("pane.zoom")
	tt.Frame()
	if win.ZoomedBlockID == "" {
		t.Fatal("Zoom did not set ZoomedBlockID")
	}
	a.executeShortcut("pane.zoom")
	tt.Frame()
	if win.ZoomedBlockID != "" {
		t.Fatal("Restore did not clear ZoomedBlockID")
	}

	// 4. Add a Floating Layer and test Minimize + Restore.
	a.executeShortcut("pane.float")
	tt.Frame()
	if len(win.Layers) != 2 || win.Layers[1].Kind != layerKindFloating {
		t.Fatalf("expected floating layer added, got %+v", win.Layers)
	}
	if !tt.HasText("Floating") {
		t.Fatal("expected Floating layer chrome")
	}

	click(t, tt, "Minimize")
	if !win.Layers[1].Minimized {
		t.Fatal("expected floating layer to be minimized")
	}
	if !tt.HasText("Float: Agent Session") {
		t.Fatal("expected minimized floating dock pill")
	}
	click(t, tt, "Float: Agent Session")
	if win.Layers[1].Minimized {
		t.Fatal("expected clicking dock pill to restore floating layer")
	}
}

func TestSplitDividerDragChangesPercent(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	a.executeShortcut("pane.split.right")
	tt.Frame()

	win := a.layout.ActiveWindow()
	root := win.Layers[0].Layout
	if root.Percent != 50 {
		t.Fatalf("expected initial split percent 50, got %v", root.Percent)
	}

	// Panes meet edge to edge, so the left leaf's right edge is the split divider.
	rLeft, ok := tt.Find("Content Pane")
	if !ok {
		t.Fatal("missing left leaf Content Pane bounds")
	}
	divX := rLeft.X + rLeft.W
	divY := rLeft.Y + rLeft.H/2
	tt.Press(divX, divY)
	tt.Move(divX+80, divY)
	tt.Release(divX+80, divY)

	if root.Percent <= 50 {
		t.Fatalf("expected split percent > 50 after dragging divider right, got %v", root.Percent)
	}
}

func TestSplitPaneFocusAndInactiveDistinction(t *testing.T) {
	for _, material := range []int{0, 1} {
		for _, dark := range []bool{false, true} {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.material = material
			if dark {
				a.prefs.Interface.Scheme = 2
			} else {
				a.prefs.Interface.Scheme = 1
			}
			tt := newTester(t, a)
			tt.SetDark(dark)
			tt.Frame()
			a.executeShortcut("pane.split.right")
			tt.Frame()

			win := a.layout.ActiveWindow()
			var ids []string
			kit.CollectLeafBlockIDs(win.Layers[0].Layout, &ids)
			if len(ids) != 2 {
				t.Fatalf("expected 2 split blocks, got %d", len(ids))
			}
			leftID, rightID := ids[0], ids[1]
			if win.FocusedBlockID != rightID {
				t.Fatalf("expected newly split right block %q focused, got %q", rightID, win.FocusedBlockID)
			}

			leftPane, rightPane := splitPaneBounds(t, tt, "Content Pane")

			luma := func(c [4]uint8) int {
				return int(c[0]) + int(c[1]) + int(c[2])
			}
			sampleAt := func(x, y int) [4]uint8 {
				c := tt.Image().RGBAAt(x, y)
				return [4]uint8{c.R, c.G, c.B, c.A}
			}

			// Sample all 3 regions below compact empty-state card: Sidebar, Left Pane (inactive), Right Pane (active).
			sidebarPx := sampleAt(int(a.sidebarWidth/2), 500)
			leftWhenRightActive := sampleAt(int(leftPane.X+20), int(leftPane.Y+260))
			rightWhenRightActive := sampleAt(int(rightPane.X+20), int(rightPane.Y+260))

			if material == 0 {
				// Glass keeps translucent desktop transmission across all three regions
				// and enforces the reference app's unified three-zone hierarchy in both schemes:
				// Active Pane > Sidebar > Inactive Pane.
				if sidebarPx == rightWhenRightActive || sidebarPx == leftWhenRightActive || leftWhenRightActive == rightWhenRightActive {
					t.Fatalf("material=%d dark=%v expected 3 distinct glass region colors, got sidebar=%v inactive=%v active=%v",
						material, dark, sidebarPx, leftWhenRightActive, rightWhenRightActive)
				}
				if luma(rightWhenRightActive)-luma(sidebarPx) < 15 {
					t.Fatalf("material=%d dark=%v insufficient separation between glass active pane %v and sidebar %v",
						material, dark, rightWhenRightActive, sidebarPx)
				}
				if luma(sidebarPx)-luma(leftWhenRightActive) < 10 {
					t.Fatalf("material=%d dark=%v insufficient separation between glass sidebar %v and inactive pane %v",
						material, dark, sidebarPx, leftWhenRightActive)
				}
			} else {
				if sidebarPx == rightWhenRightActive || sidebarPx == leftWhenRightActive || leftWhenRightActive == rightWhenRightActive {
					t.Fatalf("material=%d dark=%v expected 3 distinct region colors, got sidebar=%v inactive=%v active=%v",
						material, dark, sidebarPx, leftWhenRightActive, rightWhenRightActive)
				}
				// Classic keeps clear contrast between sidebar, active pane, and inactive pane
				// across themes, with the active split pane always brighter than the inactive pane.
				if math.Abs(float64(luma(rightWhenRightActive)-luma(sidebarPx))) < 10 {
					t.Fatalf("material=%d dark=%v insufficient separation between active pane %v and sidebar %v",
						material, dark, rightWhenRightActive, sidebarPx)
				}
				if math.Abs(float64(luma(sidebarPx)-luma(leftWhenRightActive))) < 8 {
					t.Fatalf("material=%d dark=%v insufficient separation between sidebar %v and inactive pane %v",
						material, dark, sidebarPx, leftWhenRightActive)
				}
				if luma(rightWhenRightActive)-luma(leftWhenRightActive) < 12 {
					t.Fatalf("material=%d dark=%v insufficient separation between active pane %v and inactive pane %v",
						material, dark, rightWhenRightActive, leftWhenRightActive)
				}
			}

			// Click inside the left pane body to focus it; surface colors must swap roles.
			tt.ClickAt(leftPane.X+20, leftPane.Y+260)
			tt.Frame()
			if win.FocusedBlockID != leftID {
				t.Fatalf("clicking left pane did not switch focus to %q, got %q", leftID, win.FocusedBlockID)
			}
			leftWhenLeftActive := sampleAt(int(leftPane.X+20), int(leftPane.Y+260))
			rightWhenLeftActive := sampleAt(int(rightPane.X+20), int(rightPane.Y+260))
			if leftWhenLeftActive == rightWhenLeftActive {
				t.Fatalf("expected distinct colors after focusing left pane, both were %v", leftWhenLeftActive)
			}
			if leftWhenLeftActive != rightWhenRightActive {
				t.Fatalf("expected newly active left surface %v to match previously active right surface %v", leftWhenLeftActive, rightWhenRightActive)
			}
		}
	}
}

func TestSplitPaneHeaderActionsVisibleOnlyWhenActiveOrHovered(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	a.executeShortcut("pane.split.right")
	tt.Move(10, 10)
	tt.Frame()

	leftPane, rightPane := splitPaneBounds(t, tt, "Content Pane")
	menuLabel := a.msg().WorkspaceMenuTooltip()

	// Only the active right pane shows Workspace & Git menu; inactive unhovered left pane does not.
	rSplit, ok := tt.Find(menuLabel)
	if !ok {
		t.Fatal("expected active pane header toolbar to be visible")
	}
	if rSplit.X < rightPane.X {
		t.Fatalf("expected %s button on active right pane (x>=%v), got x=%v", menuLabel, rightPane.X, rSplit.X)
	}

	// Hover over the inactive left pane: its header toolbar must appear.
	tt.Move(leftPane.X+20, leftPane.Y+260)
	tt.Frame()
	rLeftSplit, ok := tt.Find(menuLabel)
	if !ok || rLeftSplit.X >= rightPane.X {
		t.Fatalf("expected hovered left pane to reveal %s (x<%v), got ok=%v rect=%+v", menuLabel, rightPane.X, ok, rLeftSplit)
	}

	// Move pointer away and click left pane to activate it: left stays visible, right hides.
	tt.ClickAt(leftPane.X+20, leftPane.Y+260)
	tt.Move(10, 10)
	tt.Frame()
	rActiveLeft, ok := tt.Find(menuLabel)
	if !ok || rActiveLeft.X >= rightPane.X {
		t.Fatalf("expected newly active left pane to keep %s, got ok=%v rect=%+v", menuLabel, ok, rActiveLeft)
	}
	// When window becomes inactive and pointer is away, no header toolbar is shown.
	tt.SetWindowActive(false)
	tt.Frame()
	if _, ok := tt.Find(menuLabel); ok {
		t.Fatal("expected inactive window with no hover to hide header toolbars")
	}
}

func TestGlassSplitDividerAndThemeTinting(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Themes = prefs.DefaultThemePreferences()
	a.material = 0
	a.prefs.Interface.Scheme = 1

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.Frame()
	a.executeShortcut("pane.split.right")
	tt.Frame()

	leftPane, rightPane := splitPaneBounds(t, tt, "Content Pane")

	luma := func(c [4]uint8) int { return int(c[0]) + int(c[1]) + int(c[2]) }
	sampleAt := func(x, y int) [4]uint8 {
		c := tt.Image().RGBAAt(x, y)
		return [4]uint8{c.R, c.G, c.B, c.A}
	}

	sampleY := int(leftPane.Y + 260)
	sidebarPx := sampleAt(120, 500)
	inactivePx := sampleAt(int(leftPane.X+20), sampleY)
	activePx := sampleAt(int(rightPane.X+20), int(rightPane.Y+260))

	// Default lilac-study preserves cool lavender chroma (B > G) across all zones.
	for name, px := range map[string][4]uint8{
		"sidebar":  sidebarPx,
		"inactive": inactivePx,
		"active":   activePx,
	} {
		if px[2] <= px[1] {
			t.Fatalf("expected cool lavender chroma (B > G) on %s, got %v", name, px)
		}
	}

	// Sample the 1pt vertical split divider around leftPane's trailing edge: it should
	// form a subtle etched glass seam below inactive rather than a harsh trench.
	seamBase := int(leftPane.X + leftPane.W)
	divPx := sampleAt(seamBase, sampleY)
	for x := seamBase - 1; x <= seamBase+1; x++ {
		px := sampleAt(x, sampleY)
		if luma(px) < luma(divPx) {
			divPx = px
		}
	}
	if luma(divPx) >= luma(inactivePx) {
		t.Fatalf("expected split divider %v subtly darker than inactive pane %v", divPx, inactivePx)
	}
	if drop := luma(inactivePx) - luma(divPx); drop > 24 {
		t.Fatalf("split divider too dark below inactive pane: drop=%d div=%v inactive=%v", drop, divPx, inactivePx)
	}

	// Switching to a warm light theme must tint both active and inactive panes warm (R > B).
	warm, ok := a.findTheme("peach-ledger")
	if !ok {
		t.Fatal("missing peach-ledger theme")
	}
	a.selectTheme(warm)
	tt.Frame()
	warmInactive := sampleAt(int(leftPane.X+20), sampleY)
	warmActive := sampleAt(int(rightPane.X+20), int(rightPane.Y+260))
	if warmInactive[0] <= warmInactive[2] || warmActive[0] <= warmActive[2] {
		t.Fatalf("expected warm theme chroma (R > B) on split panes, got inactive=%v active=%v", warmInactive, warmActive)
	}
}

func TestSplitFloatingLayerCloseControls(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.Frame()

	assertRectInside := func(label string, inner, outer ui.Rect) {
		t.Helper()
		if inner.X < outer.X-0.5 || inner.Y < outer.Y-0.5 ||
			inner.X+inner.W > outer.X+outer.W+0.5 || inner.Y+inner.H > outer.Y+outer.H+0.5 {
			t.Fatalf("%s bounds %+v overflow outer bounds %+v", label, inner, outer)
		}
	}

	floatTermID := a.openNewTerminalInWorkspace("float", "")
	if floatTermID != "" {
		if blk := a.wsCtrl().EnsureLayout().Blocks[floatTermID]; blk != nil {
			blk.TerminalCommand = []string{"/bin/sh", "-c", "sleep 2"}
		}
	}
	tt.Frame()
	win := a.layout.ActiveWindow()
	if len(win.Layers) != 2 || win.Layers[1].Kind != layerKindFloating {
		t.Fatalf("expected floating layer created, got %+v", win.Layers)
	}

	// Split inside the floating terminal layer -> 2 split floating leaves must expose visible, in-bounds close controls.
	if !a.executeShortcut("pane.split.right") {
		t.Fatal("expected pane.split.right inside floating layer to succeed")
	}
	if blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == blockKindTerminal {
		blk.TerminalCommand = []string{"/bin/sh", "-c", "sleep 2"}
	}
	tt.Move(10, 10)
	tt.Frame()

	fl := win.Layers[1]
	var floatIDs []string
	kit.CollectLeafBlockIDs(fl.Layout, &floatIDs)
	if len(floatIDs) != 2 {
		t.Fatalf("expected 2 split leaves in floating layer, got %v", floatIDs)
	}

	m := a.msg()
	// Verify both right (floatIDs[1]) and left (floatIDs[0]) focused split floating leaves stay within bounds.
	for _, focusID := range []string{floatIDs[1], floatIDs[0]} {
		win.FocusedBlockID = focusID
		tt.Frame()

		if fl.LastBounds.W <= 0 || fl.LastBounds.H <= 0 {
			t.Fatalf("expected floating layer lastBounds to be populated, got %+v", fl.LastBounds)
		}
		for _, id := range floatIDs {
			blk := a.layout.Blocks[id]
			if blk == nil || blk.LastBounds.W <= 0 || blk.LastBounds.H <= 0 {
				t.Fatalf("expected split leaf %s lastBounds to be populated, got %+v", id, blk)
			}
		}

		focusedBlk := a.layout.Blocks[focusID]
		var floatClose, leafClose ui.AccessInfo
		var checkedActionCount int
		for _, info := range tt.AccessAll() {
			if info.Role != ui.RoleButton {
				continue
			}
			inFloatY := info.Bounds.Y >= fl.LastBounds.Y-0.5 && info.Bounds.Y+info.Bounds.H <= fl.LastBounds.Y+fl.LastBounds.H+0.5
			if !inFloatY {
				continue
			}
			if info.Name == m.LayoutAddFloat() {
				t.Fatalf("did not expect redundant %q action inside floating layer (bounds=%+v)", info.Name, info.Bounds)
			}
			switch info.Name {
			case m.LayoutMinimize(), m.LayoutClosePane(), m.LayoutSwapNext(), m.LayoutZoom():
				if math.Abs(float64(info.Bounds.W-24)) > 0.5 || math.Abs(float64(info.Bounds.H-24)) > 0.5 {
					t.Fatalf("floating action %q expected 24x24, got %+v", info.Name, info.Bounds)
				}
				assertRectInside("floating action "+info.Name, info.Bounds, fl.LastBounds)
				checkedActionCount++
				if info.Name == m.LayoutClosePane() {
					if floatClose.Name == "" || info.Bounds.Y < floatClose.Bounds.Y {
						floatClose = info
					}
					inFocusedX := focusedBlk != nil && info.Bounds.X >= focusedBlk.LastBounds.X-0.5 && info.Bounds.X+info.Bounds.W <= focusedBlk.LastBounds.X+focusedBlk.LastBounds.W+0.5
					if inFocusedX && (leafClose.Name == "" || info.Bounds.Y > leafClose.Bounds.Y) {
						leafClose = info
					}
				}
			}
		}
		if checkedActionCount < 4 {
			t.Fatalf("expected floating bar Minimize+Close and leaf actions inside float bounds, got %d actions", checkedActionCount)
		}
		if leafClose.Name == "" || floatClose.Name == "" || leafClose.Bounds.Y <= floatClose.Bounds.Y {
			t.Fatalf("expected distinct floating drag-bar close (%+v) and split leaf close (%+v)", floatClose, leafClose)
		}
		assertRectInside("focused leaf close ("+focusID+")", leafClose.Bounds, focusedBlk.LastBounds)
	}

	// Verify Zoom / Restore inside the split floating layer.
	win.FocusedBlockID = floatIDs[1]
	tt.Frame()
	var zoomBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.LayoutZoom() &&
			info.Bounds.Y >= fl.LastBounds.Y-0.5 && info.Bounds.Y+info.Bounds.H <= fl.LastBounds.Y+fl.LastBounds.H+0.5 {
			zoomBtn = info
			break
		}
	}
	if zoomBtn.Name == "" {
		t.Fatal("expected Zoom button inside split floating layer")
	}
	tt.ClickAt(zoomBtn.Bounds.X+zoomBtn.Bounds.W/2, zoomBtn.Bounds.Y+zoomBtn.Bounds.H/2)
	tt.Frame()
	if win.ZoomedBlockID != floatIDs[1] {
		t.Fatalf("expected ZoomedBlockID=%q in floating layer, got %q", floatIDs[1], win.ZoomedBlockID)
	}
	var restoreBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.LayoutUnzoom() &&
			info.Bounds.Y >= fl.LastBounds.Y-0.5 && info.Bounds.Y+info.Bounds.H <= fl.LastBounds.Y+fl.LastBounds.H+0.5 {
			restoreBtn = info
			break
		}
	}
	if restoreBtn.Name == "" {
		t.Fatal("expected Restore button after zooming split floating leaf")
	}
	assertRectInside("floating restore", restoreBtn.Bounds, fl.LastBounds)
	if a.layout.Blocks[floatIDs[0]].LastBounds.X == a.layout.Blocks[floatIDs[1]].LastBounds.X &&
		a.layout.Blocks[floatIDs[0]].LastBounds.W == a.layout.Blocks[floatIDs[1]].LastBounds.W {
		t.Fatal("did not expect zoomed leaf to share exact unzoomed bounds with sibling")
	}
	tt.ClickAt(restoreBtn.Bounds.X+restoreBtn.Bounds.W/2, restoreBtn.Bounds.Y+restoreBtn.Bounds.H/2)
	tt.Frame()
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected Restore to clear ZoomedBlockID, got %q", win.ZoomedBlockID)
	}

	// Click the lower (split leaf) Close Pane button to close just one split floating pane.
	var closeBtns []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.LayoutClosePane() &&
			info.Bounds.Y >= fl.LastBounds.Y-0.5 && info.Bounds.Y+info.Bounds.H <= fl.LastBounds.Y+fl.LastBounds.H+0.5 {
			closeBtns = append(closeBtns, info)
		}
	}
	if len(closeBtns) < 2 {
		t.Fatalf("expected close controls on both floating bar and split leaf header, got %d buttons", len(closeBtns))
	}
	leafClose := closeBtns[0]
	for _, b := range closeBtns[1:] {
		if b.Bounds.Y > leafClose.Bounds.Y {
			leafClose = b
		}
	}
	tt.ClickAt(leafClose.Bounds.X+leafClose.Bounds.W/2, leafClose.Bounds.Y+leafClose.Bounds.H/2)
	tt.Frame()

	floatIDs = nil
	kit.CollectLeafBlockIDs(win.Layers[1].Layout, &floatIDs)
	if len(win.Layers) != 2 || len(floatIDs) != 1 {
		t.Fatalf("expected closing one split floating leaf to leave 1 leaf in float, got layers=%d leaves=%v", len(win.Layers), floatIDs)
	}

	// Split again into 2 floating leaves, then click the top close-float button to close the whole floating layer.
	a.sidebarUI().ToggleQuickPalette(true)
	a.chatCtrl().State.PaletteNav.PaletteQuery = m.PaletteCmdSplitRight()
	tt.Frame()
	click(t, tt, m.PaletteCmdSplitRight())
	tt.Frame()
	floatIDs = nil
	kit.CollectLeafBlockIDs(win.Layers[1].Layout, &floatIDs)
	if len(floatIDs) != 2 {
		t.Fatalf("expected 2 leaves in split floating layer again, got %v", floatIDs)
	}
	closeBtns = nil
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == m.LayoutClosePane() &&
			info.Bounds.Y >= fl.LastBounds.Y-0.5 && info.Bounds.Y+info.Bounds.H <= fl.LastBounds.Y+fl.LastBounds.H+0.5 {
			closeBtns = append(closeBtns, info)
		}
	}
	floatClose := closeBtns[0]
	for _, b := range closeBtns[1:] {
		if b.Bounds.Y < floatClose.Bounds.Y {
			floatClose = b
		}
	}
	tt.ClickAt(floatClose.Bounds.X+floatClose.Bounds.W/2, floatClose.Bounds.Y+floatClose.Bounds.H/2)
	tt.Frame()

	if len(win.Layers) != 1 {
		t.Fatalf("expected closing split floating layer to dismiss entire floating window, got %d layers", len(win.Layers))
	}
}

func TestRightPanelArtideckLauncherEntry(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	chatID := win.FocusedBlockID
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatID)
	if rpID == "" {
		t.Fatal("expected right panel to open")
	}

	tt := testpreview.NewTester(t, a.view, 1280, 740)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Artideck"); ok {
		t.Fatal("did not expect Artideck entry before plugin is enabled")
	}

	// Enable Artideck plugin with its standard home sidebar action.
	ext := kongrpc.ExtensionStatusInfo{
		Record: kongrpc.ExtensionRecord{ID: "artideck", Enabled: true},
		Manifest: &kongrpc.ExtensionManifest{
			ID: "artideck",
			UI: &kongrpc.ExtensionUISpec{
				SidebarActions: []kongrpc.ExtensionSidebarAction{
					{ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub"},
				},
			},
		},
	}
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	tt.Frame()
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		savePhoneSnapshotPNG(t, renderDir, "rp-artideck-launcher", tt.Tester)
	}

	// Find the Artideck button inside the right panel (right half of the 1280px window).
	var launchBtn ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Artideck" && info.Bounds.X > 400 {
			launchBtn = info
			break
		}
	}
	if launchBtn.Name == "" {
		t.Fatalf("expected Artideck button in right-panel launcher")
	}
	if !tt.HasText("A") {
		t.Fatalf("expected shortcut badge 'A' in right-panel launcher")
	}

	// Click Artideck in the right-panel launcher: opens an Artideck tab inside the right panel.
	tt.ClickAt(launchBtn.Bounds.X+launchBtn.Bounds.W/2, launchBtn.Bounds.Y+launchBtn.Bounds.H/2)
	tt.Frame()
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		savePhoneSnapshotPNG(t, renderDir, "rp-artideck-tab", tt.Tester)
	}

	rp := a.wsCtrl().RightPanels[rpID]
	if rp == nil || len(rp.Surfaces) != 1 {
		t.Fatalf("expected 1 right-panel surface after clicking Artideck, got %+v", rp)
	}
	surf := rp.Surfaces[0]
	if surf.Kind != rpKindBrowser || surf.Title != "Artideck" || surf.RelPath != "ext:artideck" {
		t.Fatalf("unexpected Artideck right-panel surface: kind=%q title=%q rel=%q", surf.Kind, surf.Title, surf.RelPath)
	}
	tx := a.msg()
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpBrowserReload()); !ok {
		t.Fatalf("expected top-bar Reload button for Artideck right-panel tab")
	}

	// Opening Artideck again via the right-panel helper activates the existing tab without duplicating it.
	secondID := a.wsCtrl().OpenRightPanelExtensionAction(chatID, "artideck", "home")
	if secondID != surf.ID || len(rp.Surfaces) != 1 {
		t.Fatalf("expected existing Artideck tab %q to be reused, got %q len=%d", surf.ID, secondID, len(rp.Surfaces))
	}

	// Closing and reopening restores the Artideck tab cleanly.
	a.wsCtrl().CloseRightPanelSurface(rpID, rp, surf.ID)
	tt.Frame()
	if !a.wsCtrl().ReopenLastClosedRightPanelTab(chatID) {
		t.Fatal("expected ReopenLastClosedRightPanelTab to reopen Artideck")
	}
	tt.Frame()
	reopenedRPBlock := a.wsCtrl().FindOwnedRightPanelBlock(win, wl.Blocks[chatID])
	if reopenedRPBlock == nil {
		t.Fatal("expected right panel block after reopening closed Artideck tab")
	}
	reopenedRP := a.wsCtrl().RightPanels[reopenedRPBlock.ID]
	if reopenedRP == nil || len(reopenedRP.Surfaces) != 1 || reopenedRP.Surfaces[0].Title != "Artideck" {
		t.Fatalf("expected reopened Artideck tab, got %+v", reopenedRP)
	}

	// Disabling Artideck closes the right-panel tab and hides the launcher entry.
	ext.Record.Enabled = false
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	tt.Frame()
	if len(reopenedRP.Surfaces) != 0 {
		t.Fatalf("expected disabling Artideck to close its right-panel tab, got %d surfaces", len(reopenedRP.Surfaces))
	}
	a.wsCtrl().EnsureWorkspaceRightPanelOpen(chatID)
	tt.Frame()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Artideck" && info.Bounds.X > 400 {
			t.Fatal("expected Artideck entry to disappear from right-panel launcher after disable")
		}
	}
}
