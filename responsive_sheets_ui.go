package main

import (
	"github.com/egoist/mygo/ui"
	"math"
	"time"
)

func (a *app) handlePhoneRootTouchPop(c *ui.Context, touches []ui.Touch, windowW float32) {
	if len(touches) != 1 || a.canPopCompactPane() || a.subsystems.onboarding.open || a.subsystems.screensaver.open || a.usage.open || a.settings.inWindowOpen {
		return
	}
	touch := touches[0]
	if touch.StartX < 0 || touch.StartX > compactSidebarEdge {
		return
	}
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	absDY := max(dy, -dy)
	switch touch.Phase {
	case ui.TouchBegan:
		a.compactNavA.compactTouchStartAt = c.Now()
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactNavA.compactTouchStartAt)
		a.compactNavA.compactTouchStartAt = time.Time{}
		fastFlick := dx >= 28 && vel >= compactSwipeVelocityMin && dx > 1.5*absDY
		if (dx >= compactSidebarTravel && dx > 1.5*absDY) || fastFlick {
			a.touchHapticLight(c)
			a.compactNavA.phoneRootSkipAnim = false
			a.returnToPhoneSessionList(c)
		}
	case ui.TouchCanceled:
		a.compactNavA.compactTouchStartAt = time.Time{}
	}
}

type phoneRootNavState struct {
	inited     bool
	prevOnList bool
	animating  bool
	pushing    bool // true: Session List -> Thread; false: Thread -> Session List
	primed     bool
}

func (a *app) renderPhoneSessionListPage(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, barHeight float32) ui.Element {
	page := ui.Column(c.Key("phone-session-list-page")).Absolute().Fill().Clip()
	page.Children(func() {
		a.sidebar(c, t, p, m, max(barHeight, 54))
	})
	return page
}

func (a *app) renderPhoneRootNavigationStack(c *ui.Context, bar ui.TitleBar, shell ui.Element, args phoneRootNavArgs) {
	t, p, m, vp, windowW, h := args.t, args.p, args.m, args.vp, args.windowW, args.h
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	nav := ui.Local(shell, "phone-root-nav", func() phoneRootNavState {
		return phoneRootNavState{
			inited:     true,
			prevOnList: a.compactNavA.phoneOnSessionList,
		}
	})
	if !nav.inited {
		nav.inited = true
		nav.prevOnList = a.compactNavA.phoneOnSessionList
	}
	targetPos := float32(1)
	if a.compactNavA.phoneOnSessionList {
		targetPos = 0
	}
	if nav.prevOnList != a.compactNavA.phoneOnSessionList {
		nav.prevOnList = a.compactNavA.phoneOnSessionList
		if a.compactNavA.phoneRootSkipAnim || disableMotion {
			a.compactNavA.phoneRootSkipAnim = false
			nav.animating = false
			nav.primed = false
			shell.Jump("phone-root-pos", targetPos)
		} else {
			nav.animating = true
			nav.pushing = !a.compactNavA.phoneOnSessionList
			nav.primed = true
			c.AnimationFrame()
		}
	}

	var rootPos float32
	if disableMotion {
		nav.animating = false
		rootPos = shell.Jump("phone-root-pos", targetPos)
	} else {
		rootPos = shell.AnimateTo("phone-root-pos", targetPos, a.gestureNavAnim(c))
		rootPos = max(float32(0), min(float32(1), rootPos))
		if nav.animating && (math.Abs(float64(rootPos-targetPos)) <= 0.004 || shell.Settled("phone-root-pos")) {
			nav.animating = false
			rootPos = shell.Jump("phone-root-pos", targetPos)
		}
	}

	renderThreadChromeAndContent := func(host ui.Element) {
		host.Children(func() {
			if a.compactNavA.compactTogglePane == "" {
				chrome := ui.Row(c.Key("compact-chrome")).FillWidth().Height(h).Shrink(0).
					Padding(0, 8, 0, max(8, float32(bar.Left)+8)).AlignItems(ui.Center)
				chrome.Children(func() {
					if !a.renderPhoneCompactChromeBack(c, p) {
						a.renderPhoneSessionListBack(c, p, "chrome")
					}
				})
			}
			a.renderContentSlot(c, t, p, m, h, 1)
		})
	}

	_, activeSurface, _, _ := a.mainSurfaces(t, p)
	threadBg := activeSurface
	if threadBg.A < 255 {
		threadBg = p.Canvas
	}
	threadBg.A = 255

	shell.Children(func() {
		// At rest on Level 0 (Session List root page): zero workspace rendering overhead.
		if a.compactNavA.phoneOnSessionList && !nav.animating {
			a.compactNavB.phoneRootPopOffset = ui.Point{}
			a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0)
			return
		}

		// Live 1:1 left-edge swipe-back from Level 1 (Thread) to Level 0 (Session List).
		allowEdgePop := !a.compactNavA.phoneOnSessionList && !nav.animating && a.useTouchUI(c) &&
			!a.canPopCompactPane() && !a.subsystems.onboarding.open && !a.subsystems.screensaver.open && !a.usage.open && !a.settings.inWindowOpen
		if !allowEdgePop {
			a.compactNavB.phoneRootPopOffset = ui.Point{}
		}

		// Animated Push (Session List -> Thread) or Pop (Thread -> Session List).
		// Cache both translating pages into GPU bitmaps so 120Hz spring slides
		// move two textures instead of re-rasterizing both screens every frame.
		if nav.animating {
			edgeSep := p.Border.Alpha(0.75)
			underlay := a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0).
				Cache().Translate(-windowW*0.22*rootPos, 0)
			if nav.pushing {
				underlay.IgnoreInput(true)
			}
			ui.Box(c.Key("phone-root-scrim")).Absolute().Fill().ZIndex(1).
				Background(ui.RGBA(0, 0, 0, 0.16*rootPos)).IgnoreInput(true)
			threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().Fill().ZIndex(2).
				Background(threadBg).Clip().Cache().
				BorderWidth(0, 0, 0, 0.5).BorderColor(edgeSep).
				Translate(windowW*(1-rootPos), 0).
				Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24*rootPos))
			if !nav.pushing {
				threadHost.IgnoreInput(true)
			}
			renderThreadChromeAndContent(threadHost)
			return
		}

		// Level 1 (Thread) with optional live 1:1 peeking Session List underlay during swipe-back.
		// Attach left-edge Draggable directly on threadHost (via StartBounds) rather than
		// a ZIndex overlay so taps, vertical scrolling, and long-press text selection at
		// the start of every line pass through unobstructed.
		threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().Fill().ZIndex(2).
			Background(threadBg).Clip()
		var dragX, popFrac float32
		if allowEdgePop {
			dragW := max(float32(1), windowW)
			dragOpts := ui.DraggableOptions{
				Axis:        ui.Horizontal,
				Bounds:      &ui.Rect{W: dragW},
				Rigid:       true,
				StartBounds: &ui.Rect{X: 0, Y: h, W: 28, H: 100000},
				Snap:        ui.Nearest(ui.Point{}, ui.Point{X: dragW}),
				Animation:   a.gestureNavAnim(c),
			}
			threadHost.Draggable(&a.compactNavB.phoneRootPopOffset, dragOpts)
			dragX = threadHost.DragOffset().X
			if !threadHost.Dragging() && a.compactNavB.phoneRootPopOffset.X >= dragW*0.5 &&
				(disableMotion || !threadHost.Transitioning() || dragX >= dragW*0.92) {
				a.compactNavA.phoneRootSkipAnim = true
				a.compactNavB.phoneRootPopOffset = ui.Point{}
				a.touchHapticLight(c)
				a.returnToPhoneSessionList(c)
				a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0)
				return
			}
			if dragX > 16 && vp.KeyboardOpen {
				a.blurFocusedInputs(c)
			}
			popFrac = max(float32(0), min(float32(1), dragX/dragW))
		}
		if popFrac > 0.005 {
			a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0).
				Cache().Translate(-windowW*0.22*(1-popFrac), 0).IgnoreInput(true)
			ui.Box(c.Key("phone-root-scrim")).Absolute().Fill().ZIndex(1).
				Background(ui.RGBA(0, 0, 0, 0.16*(1-popFrac))).IgnoreInput(true)
			threadHost.Cache().BorderWidth(0, 0, 0, 0.5).BorderColor(p.Border.Alpha(0.75)).
				Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24*(1-popFrac)))
		}
		renderThreadChromeAndContent(threadHost)
	})
}

func (a *app) renderPhonePaneBack(c *ui.Context, p uiPalette, win *WorkspaceWindow, primaryID, blockID string) {
	tx := a.tx(c)
	backSize := a.touchControlSize(c, 28)
	backBtn := ui.ButtonBase(c.Key("phone-pane-back-"+blockID)).
		Size(backSize, backSize).Shrink(0).Radius(8).Center().
		Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Muted
	if backBtn.Pressed() {
		backBtn.Background(p.Pressed)
		backCol = p.Text
	} else if touchHover(c, backBtn) {
		backBtn.Background(p.Hover)
		backCol = p.Text
	}
	applyTouchPressScale(c, backBtn, 0.92, a.agentMotionDisabled(c))
	backBtn.Children(func() { navBackIcon.standardView(c, backCol) })
	backBtn.OnClick(func() {
		a.touchHapticLight(c)
		win.FocusedBlockID = primaryID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != primaryID {
			win.ZoomedBlockID = ""
		}
		if a.viewport.SlideOverInspector {
			a.setSlideOverInspectorOpen(win, false)
		}
		a.recordWorkspaceNav()
		c.Services().Invalidate()
	})
}

func (a *app) renderPhoneCompactChromeBack(c *ui.Context, p uiPalette) bool {
	if !a.compactNavA.phoneWorkspace {
		return false
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return false
	}
	for _, layer := range win.Layers {
		if layer.Kind != layerKindTiled || layer.Layout == nil {
			continue
		}
		var tiledIDs []string
		collectLeafBlockIDs(layer.Layout, &tiledIDs)
		if len(tiledIDs) <= 1 {
			return false
		}
		primaryID := a.phonePrimaryBlockID(win, layer)
		if primaryID != "" && win.FocusedBlockID != "" && win.FocusedBlockID != primaryID {
			a.renderPhonePaneBack(c, p, win, primaryID, win.FocusedBlockID)
			return true
		}
		return false
	}
	return false
}

// configureAdaptiveDialog sizes and aligns DialogBase backdrops and panels across
// compact sheets (short or narrow screens, including when an IME is visible) and
// tablet/desktop centered modals. Returns whether sheet mode is active and the
// safe maximum scroll-body height so primary actions remain reachable.
func (a *app) configureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	vp := a.viewport
	if vp.WindowW == 0 || vp.WindowH == 0 {
		vp = a.updateViewportProfile(c)
	}
	_, winH := c.Size()
	top, right, bottom, left := c.SafeArea()
	sheetMode := vp.IsCompactOrShort()
	if sheetMode {
		imeOpen := vp.KeyboardOpen || bottom >= keyboardIMEThreshold
		backdropBottom := float32(0)
		if imeOpen {
			backdropBottom = bottom
		}
		topPad := max(float32(12), top)
		backdrop.Padding(topPad, right, backdropBottom, left).AlignItems(ui.Stretch).Justify(ui.End)
		maxH := max(float32(200), winH-topPad-backdropBottom)
		if imeOpen {
			maxH = max(float32(180), winH-topPad-backdropBottom-8)
		}
		panel.FillWidth().MaxWidth(max(float32(240), vp.UsableW)).MaxHeight(maxH).Radius(18, 18, 0, 0)
		extraBottom := float32(0)
		if !imeOpen {
			extraBottom = bottom
		}
		applyAdaptiveDialogMotion(c, backdrop, panel, true, false)
		return true, max(float32(140), maxH-128-extraBottom)
	}
	sidePad := float32(16)
	topPad := max(float32(20), top+8)
	botPad := max(float32(16), bottom+8)
	backdrop.Padding(topPad, max(sidePad, right+8), botPad, max(sidePad, left+8)).
		AlignItems(ui.Center).Justify(ui.Center)
	availW := max(float32(280), vp.UsableW-sidePad*2)
	availH := max(float32(240), winH-topPad-botPad)
	targetW := availW
	if maxDesktopW > 0 {
		targetW = min(maxDesktopW, availW)
	}
	panel.Width(targetW).MaxHeight(availH)
	applyAdaptiveDialogMotion(c, backdrop, panel, false, false)
	return false, max(float32(160), availH-136)
}

// styleAdaptiveDialogPanel applies surface framing for centered dialogs versus
// flush mobile bottom sheets after configureAdaptiveDialog, keeping controls above
// the Home Indicator when no software keyboard is open.
func (a *app) styleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts adaptiveDialogPanelOpts) {
	sheet, borderColor, desktopRadius, topPad, horizPad, bottomPad :=
		opts.sheet, opts.borderColor, opts.desktopRadius, opts.topPad, opts.horizPad, opts.bottomPad
	if !sheet {
		if desktopRadius > 0 {
			panel.Radius(desktopRadius)
		}
		panel.Border(1, borderColor).Padding(topPad, horizPad, bottomPad, horizPad)
		return
	}
	vp := a.viewport
	if vp.WindowW == 0 || vp.WindowH == 0 {
		vp = a.updateViewportProfile(c)
	}
	_, _, bottom, _ := c.SafeArea()
	imeOpen := vp.KeyboardOpen || bottom >= keyboardIMEThreshold
	extraBottom := float32(0)
	if !imeOpen && bottom > 0 {
		extraBottom = bottom
	}
	effectiveTop := max(float32(22), topPad)
	panel.Radius(20, 20, 0, 0).
		Padding(effectiveTop, horizPad, bottomPad+extraBottom, horizPad)
	drawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderColor)
}

type adaptiveSheetDragKey struct{ key string }

type adaptiveSheetDragState struct {
	offset     ui.Point
	expanded   bool
	prevOpen   bool
	shown      bool
	opened     bool
	lastPanelH float32
}

func phoneSheetActive(c *ui.Context, key string) bool {
	if c == nil || !isPhoneWorkspace(c) || motionContextDisabled(c) {
		return false
	}
	st := ui.Local(c.Root(), adaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	return st.shown
}

// phonePopoverOrSheet presents build as a viewport-clamped popover on larger
// screens and as a true iOS-grade spring bottom sheet with velocity-preserving
// drag-to-dismiss, detent expansion, and synchronized scrim fade on compact or
// short screens.
type phoneSheetOverlayFrame struct {
	born     bool
	closedY  float32
	dragOpts ui.DraggableOptions
}

func phonePopoverOrSheet(c *ui.Context, anchor ui.Element, opts phonePopoverSheetOpts, build func(panel ui.Element, sheet bool)) {
	key, open, onOpenSheet := opts.key, opts.open, opts.onOpenSheet
	if !isPhoneWorkspace(c) {
		winW, winH := c.Size()
		top, right, bottom, left := c.SafeArea()
		ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
			panel.MaxWidth(max(240, winW-left-right-24)).
				MaxHeight(max(220, winH-top-bottom-28))
			applyAttachedPopoverMotion(c, panel)
			build(panel, false)
		})
		return
	}
	st := ui.Local(c.Root(), adaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	isOpen := open != nil && *open
	disableMotion := motionContextDisabled(c)
	if !isOpen {
		if !st.shown {
			st.offset = ui.Point{}
			st.prevOpen = false
			st.opened = false
			return
		}
		if disableMotion {
			st.shown = false
			st.opened = false
			st.prevOpen = false
			st.offset = ui.Point{}
			c.Invalidate()
			return
		}
	}
	_, winH := c.Size()
	panelH := st.lastPanelH
	if panelH < 180 {
		panelH = min(max(float32(240), winH*0.52), 420)
	}
	closedY := max(gestureSheetDismissDist*1.5, panelH+24)

	born := false
	if isOpen && !st.prevOpen {
		st.prevOpen = true
		if onOpenSheet != nil {
			onOpenSheet()
		}
		if !st.shown {
			born = true
			st.shown = true
			if disableMotion {
				st.opened = true
				st.offset = ui.Point{}
			} else {
				st.opened = false
				st.offset = ui.Point{Y: closedY}
			}
		} else {
			// Reopened mid-dismiss: catch the sheet smoothly back to rest.
			st.opened = true
			st.offset = ui.Point{}
		}
	} else if !isOpen && st.prevOpen {
		st.prevOpen = false
		st.opened = false
		st.offset = ui.Point{Y: closedY}
	}

	bounds := ui.Rect{Y: -72, H: closedY + 72}
	if st.expanded {
		bounds = ui.Rect{Y: -20, H: closedY + 20}
	}
	dragOpts := ui.DraggableOptions{
		Axis:      ui.Vertical,
		Bounds:    &bounds,
		Animation: mobileSheetAnim(c),
		Snap: func(pt ui.Point) ui.Point {
			if pt.Y <= -gestureSheetExpandThreshold && !st.expanded {
				st.expanded = true
				playTouchHapticSelection(c)
				c.Invalidate()
				return ui.Point{}
			}
			if pt.Y >= gestureSheetDismissDist*0.5 {
				return ui.Point{Y: closedY}
			}
			return ui.Point{}
		},
	}

	renderPhoneSheetOverlay(c, opts, st, phoneSheetOverlayFrame{born: born, closedY: closedY, dragOpts: dragOpts}, build)
}

func renderPhoneSheetOverlay(c *ui.Context, opts phonePopoverSheetOpts, st *adaptiveSheetDragState, frame phoneSheetOverlayFrame, build func(panel ui.Element, sheet bool)) {
	key, open, title, sheetBg, borderCol := opts.key, opts.open, opts.title, opts.sheetBg, opts.borderCol
	born, closedY, dragOpts := frame.born, frame.closedY, frame.dragOpts
	isOpen := open != nil && *open
	disableMotion := motionContextDisabled(c)
	top, right, bottom, left := c.SafeArea()
	maxPct := float32(82)
	if st.expanded || bottom >= keyboardIMEThreshold {
		maxPct = 92
	}

	ui.Overlay(c, func() {
		imeOpen := bottom >= keyboardIMEThreshold
		backdropBottom := float32(0)
		panelPadBottom := max(float32(14), bottom+8)
		if imeOpen {
			backdropBottom = bottom
			panelPadBottom = 12
		}
		backdrop := ui.Box(c.Key(key+"-backdrop")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Modal().IgnoreInput(!isOpen).
			AlignItems(ui.Stretch).Justify(ui.End).
			Padding(max(24, top+12), right, backdropBottom, left)
		if isOpen && (backdrop.Clicked() || backdrop.OverlayShortcut(0, ui.KeyEscape)) {
			*open = false
			st.prevOpen = false
			st.opened = false
			playTouchHapticLight(c)
			if disableMotion {
				st.shown = false
				st.offset = ui.Point{}
				c.Invalidate()
				return
			}
			st.offset = ui.Point{Y: closedY}
			isOpen = false
		}
		var panel ui.Element
		backdrop.Children(func() {
			bg := sheetBg
			bg.A = 255
			panel = ui.Column(c.Key(key)).FillWidth().MaxHeightPercent(maxPct).
				Padding(4, 14, panelPadBottom, 14).Gap(8).
				Radius(20, 20, 0, 0).Clip().
				Shadow(0, -8, 28, 0, ui.RGBA(0, 0, 0, 0.28)).
				Role(ui.RoleDialog).Label(title).IgnoreInput(!isOpen)
			applyMobileSheetGlass(c, panel, bg)
			// Absorb clicks inside the sheet so they don't dismiss the backdrop.
			panel.Clicked()
			if !born && isOpen && !st.opened {
				st.opened = true
				st.offset = ui.Point{}
			}
			panel.Draggable(&st.offset, dragOpts)
			if h := panel.LayoutBounds().H; h > 80 {
				st.lastPanelH = h
			}
			drawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderCol)

			switch {
			case born && !disableMotion:
				c.AnimationFrame()
			case !isOpen:
				st.offset = ui.Point{Y: closedY}
				st.opened = false
			case !panel.Dragging() && st.offset.Y >= closedY*0.5:
				*open = false
				st.prevOpen = false
				st.opened = false
				playTouchHapticLight(c)
				if disableMotion {
					st.shown = false
					st.offset = ui.Point{}
					backdrop.Background(ui.RGBA(0, 0, 0, 0))
					panel.Opacity(0)
					c.Invalidate()
					return
				}
				isOpen = false
			}

			shown := panel.DragOffset()
			dragFrac := max(float32(0), min(float32(1), shown.Y/max(float32(1), closedY)))
			backdrop.Background(ui.RGBA(0, 0, 0, 0.44*(1-dragFrac)))
			if shown.Y < -0.5 {
				up := -shown.Y
				// Keep the bottom edge glued to the keyboard/screen floor while stretching upward.
				panel.Translate(0, up)
				stretchedPct := min(float32(94), maxPct+(up/72)*12)
				panel.MaxHeightPercent(stretchedPct)
			}
			if !isOpen && !born && (!panel.Transitioning() || shown.Y >= closedY-2) {
				st.shown = false
				st.opened = false
				st.offset = ui.Point{}
				c.Invalidate()
				return
			}
			panel.Children(func() {
				grab := ui.ButtonBase(c.Key(key + "-grabber")).FillWidth().Height(22).
					Center().Shrink(0).TabStop(false).FocusRing(false).Label(title)
				grab.OnClick(func() {
					st.expanded = !st.expanded
					playTouchHapticSelection(c)
				})
				grabW := float32(36)
				grabCol := borderCol.Alpha(0.85)
				if panel.Dragging() || grab.Pressed() {
					grabW = 44
					grabCol = c.Theme().Text.Alpha(0.42)
				}
				if !disableMotion {
					grabW = grab.AnimateTo("sheet-grab-w", grabW, ui.Animation{Duration: 140 * time.Millisecond, Ease: pixelEaseOut})
				}
				grab.Children(func() {
					ui.Box(c).Size(grabW, 4.5).Radius(2.25).Background(grabCol)
				})
				build(panel, true)
			})
		})
	})
}

func (a *app) renderCompactSidebar(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, shell ui.Element, windowW, barHeight float32) {
	if a.usesPhoneSessionRoot() {
		return
	}
	target := boolToFloat(a.compactNavA.compactSidebarOpen)
	mode := motionMode(a.motion)
	vp := a.viewport
	top, left, bottom := vp.SafeTop, vp.SafeLeft, vp.HWBottom
	drawerWidth := a.compactDrawerWidth(c, windowW)
	sheetWidth := left + drawerWidth
	var progress float32
	if a.compactNavA.compactDrawerDragMode != compactDrawerDragIdle {
		progress = shell.Jump("compact-drawer", a.compactNavA.compactDrawerDragProgress)
	} else if mode == motionOff || c.Preferences().ReduceMotion {
		progress = shell.Jump("compact-drawer", target)
	} else {
		progress = shell.AnimateTo("compact-drawer", target, sidebarAnimation(mode))
	}
	if progress <= 0.001 && !a.compactNavA.compactSidebarOpen && a.compactNavA.compactDrawerDragMode == compactDrawerDragIdle {
		return
	}
	progress = max(0, min(progress, 1))
	// Dismiss any active software keyboard once the drawer begins entering so
	// the keyboard never lingers over the mobile sidebar list.
	if a.useTouchUI(c) && progress > 0.08 && vp.KeyboardOpen {
		a.blurFocusedInputs(c)
	}
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("compact-sidebar-overlay")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Background(ui.RGBA(0, 0, 0, 0.44*progress)).Modal().Clip()
		if a.compactNavA.compactSidebarOpen {
			if a.isDesktopPlatform() && !a.compactNavB.touchInputActive && !usesTouchControls(c) {
				backdrop.HandleInput(func(ev ui.InputEvent) bool {
					return a.handleCompactSidebarTrackpadCloseWithContext(c, ev)
				})
			}
			touches := backdrop.Touches()
			backdropDragging := false
			var closeX float32
			if a.useTouchUI(c) {
				dragOpts := ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{X: -sheetWidth, W: sheetWidth},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: -sheetWidth}),
					Animation: a.gestureNavAnim(c),
				}
				backdrop.Draggable(&a.compactNavB.compactDrawerCloseOffset, dragOpts)
				backdropDragging = backdrop.Dragging()
				closeX = backdrop.DragOffset().X
				backdrop.Translate(-closeX, 0)
				disableMotion := mode == motionOff || c.Preferences().ReduceMotion || c.Instant()
				if !backdropDragging && a.compactNavB.compactDrawerCloseOffset.X <= -sheetWidth*0.5 &&
					(disableMotion || !backdrop.Transitioning() || closeX <= -sheetWidth*0.92) {
					a.compactNavA.compactSidebarOpen = false
					a.compactNavB.compactDrawerCloseOffset = ui.Point{}
					a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
					shell.Jump("compact-drawer", 0)
					a.markVisibleActiveSessionRead()
					a.touchHapticLight(c)
					c.Invalidate()
					return
				}
				if backdropDragging || closeX < -0.5 {
					progress = max(0, min(1, 1+closeX/max(1, sheetWidth)))
					progress = shell.Jump("compact-drawer", progress)
					a.compactNavA.compactDrawerDragMode = compactDrawerDragClose
					a.compactNavA.compactDrawerDragProgress = progress
					backdrop.Background(ui.RGBA(0, 0, 0, 0.44*progress))
				} else if a.compactNavB.compactDrawerCloseOffset.X == 0 && len(touches) == 0 && a.compactNavA.compactDrawerDragMode == compactDrawerDragClose {
					a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
				}
			}
			if len(touches) > 0 && !backdropDragging && closeX >= -0.5 {
				a.handleCompactSidebarTouchClose(c, touches, drawerWidth)
				if a.compactNavA.compactDrawerDragMode == compactDrawerDragClose {
					progress = shell.Jump("compact-drawer", a.compactNavA.compactDrawerDragProgress)
					backdrop.Background(ui.RGBA(0, 0, 0, 0.44*progress))
				}
			}
		} else {
			a.compactNavB.compactDrawerCloseOffset = ui.Point{}
		}
		keys := a.prefs.Shortcuts.key("client.sidebar.toggle")
		mods, key, haveKey := parseShortcut(keys)
		if backdrop.OverlayShortcut(0, ui.KeyEscape) ||
			(haveKey && a.prefs.Shortcuts.executableWinner(keys) == "client.sidebar.toggle" && backdrop.OverlayShortcut(mods, key)) {
			a.compactNavA.compactSidebarOpen = false
			a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
			a.markVisibleActiveSessionRead()
		}
		backdrop.Children(func() {
			ui.ButtonBase(c.Key("compact-sidebar-mask")).Absolute().Top(0).Right(0).Bottom(0).
				Left(sheetWidth * progress).AccessHidden(true).TabStop(false).KeepFocus().
				OnClick(func() {
					a.touchHapticLight(c)
					a.compactNavA.compactSidebarOpen = false
					a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
					a.markVisibleActiveSessionRead()
				})
			_, surface, _, _ := a.mainSurfaces(t, p)
			if surface.A < 255 {
				surface = p.Canvas.Mix(surface, float32(surface.A)/255)
			}
			surface.A = 255
			edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
			drawer := ui.Column(c.Key("sidebar-slot")).Bind(&a.subsystems.layoutGuides.sidebar).Absolute().
				Top(0).Bottom(0).Left(0).Width(sheetWidth).Padding(top, 0, bottom, left).
				Translate((progress-1)*sheetWidth, 0).
				Shadow(10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.28*progress)).
				Clip().IgnoreInput(!a.compactNavA.compactSidebarOpen && a.compactNavA.compactDrawerDragMode == compactDrawerDragIdle)
			if progress > 0.001 && progress < 0.999 {
				drawer.Cache()
			}
			a.applyMobileOverlayPaneGlass(c, drawer, surface)
			if edge.A > 0 {
				drawer.BorderWidth(0, edgeWidth, 0, 0).BorderColor(edge)
			}
			drawer.Children(func() { a.sidebar(c, t, p, m, barHeight) })
			a.trackLayoutGuide(a.tx(c).LayoutGuidesSidebar(), &a.subsystems.layoutGuides.sidebar)
		})
	})
}

func agentComposerSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == 0 || k.Mods == ui.Cmd || k.Mods == ui.Super
}

// agentComposerAlternateSubmitKey reports whether k requests the alternate
// running-turn follow-up mode (Steer when default is Queue, or Queue when
// default is Steer). On desktop, ⌘↩ / Super+↩ overrides plain ↩; on touch
// devices with a hardware keyboard (where ⌘↩ is primary submit), ⌘⇧↩, ⌘⌥↩,
// or Ctrl+↩ triggers the alternate mode.
func agentComposerAlternateSubmitKey(k ui.TextKey, touchControls bool) bool {
	if k.Key != ui.KeyEnter {
		return false
	}
	if !touchControls {
		return k.Mods == ui.Cmd || k.Mods == ui.Super
	}
	return k.Mods == (ui.Cmd|ui.Shift) ||
		k.Mods == (ui.Super|ui.Shift) ||
		k.Mods == (ui.Cmd|ui.Alt) ||
		k.Mods == (ui.Super|ui.Alt) ||
		(ui.Cmd != ui.Ctrl && k.Mods == ui.Ctrl)
}

func agentComposerSubmitHint(c *ui.Context) string {
	if usesTouchControls(c) {
		return " (⌘↩)"
	}
	return " (↩)"
}
