package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"math"
)

type phoneRootNavState struct {
	inited     bool
	prevOnList bool
	animating  bool
	pushing    bool // true: Session List -> Thread; false: Thread -> Session List
}

func (w *Controller) renderPhoneSessionListPage(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) ui.Element {
	return w.RenderPhoneHomePage(c, t, p, m, barHeight)
}

func (w *Controller) RenderPhoneRootNavigationStack(c *ui.Context, bar ui.TitleBar, shell ui.Element, args PhoneRootNavArgs) {
	w.tickAfterSheet(c)
	t, p, m, vp, windowW, h := args.Theme, args.Pal, args.Met, args.VP, args.WindowW, args.H
	disableMotion := kit.MotionDisabled(w.host.Motion(), c) || c.Instant()
	nav := ui.Local(shell, "phone-root-nav", func() phoneRootNavState {
		return phoneRootNavState{
			inited:     true,
			prevOnList: w.NavA.PhoneOnSessionList,
		}
	})
	if !nav.inited {
		nav.inited = true
		nav.prevOnList = w.NavA.PhoneOnSessionList
	}
	targetPos := float32(1)
	if w.NavA.PhoneOnSessionList {
		targetPos = 0
	}
	if nav.prevOnList != w.NavA.PhoneOnSessionList {
		nav.prevOnList = w.NavA.PhoneOnSessionList
		if w.NavA.PhoneRootSkipAnim || disableMotion {
			w.NavA.PhoneRootSkipAnim = false
			nav.animating = false
			shell.Jump("phone-root-pos", targetPos)
		} else {
			wasAnimating := nav.animating
			nav.animating = true
			nav.pushing = !w.NavA.PhoneOnSessionList
			if !wasAnimating {
				shell.Jump("phone-root-pos", 1-targetPos)
			}
		}
	}

	var rootPos float32
	if disableMotion {
		nav.animating = false
		rootPos = shell.Jump("phone-root-pos", targetPos)
	} else {
		rootPos = shell.AnimateTo("phone-root-pos", targetPos, w.phoneNavProgressAnim(c))
		rootPos = max(float32(0), min(float32(1), rootPos))
		if nav.animating && (math.Abs(float64(rootPos-targetPos)) <= 0.004 || shell.Settled("phone-root-pos")) {
			nav.animating = false
			rootPos = shell.Jump("phone-root-pos", targetPos)
		}
	}

	_, activeSurface, _, _ := w.host.MainSurfaces(t, p)
	threadBg := activeSurface
	if threadBg.A < 255 {
		threadBg = p.Canvas
	}
	threadBg.A = 255

	bleedTop, bleedRight, bleedBottom, bleedLeft := kit.PhoneShellBleedInsets(vp)
	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	navBarH := max(h, kit.PhoneTopBarRowHeight)
	if vp.IsShort() && vp.KeyboardOpen {
		navBarH = min(navBarH, float32(36))
	}
	navTotalH := topInset + navBarH
	threadBotPad := float32(0)
	if !vp.KeyboardOpen && vp.HWBottom > 0 {
		threadBotPad = vp.HWBottom
	}
	renderThreadChromeAndContent := func(host ui.Element) {
		w.renderPhoneRootHostContent(c, bar, host, phoneWorkspacePageArgs{
			Theme:        t,
			Pal:          p,
			Met:          m,
			VP:           vp,
			WindowW:      windowW,
			NavBarH:      navBarH,
			TopInset:     topInset,
			ThreadBotPad: threadBotPad,
			ThreadBg:     threadBg,
		}, h)
	}

	shell.Children(func() {
		// At rest on Level 0 (Session List root page): zero workspace rendering overhead.
		if w.NavA.PhoneOnSessionList && !nav.animating {
			w.NavB.PhoneRootPopOffset = ui.Point{}
			if w.PhoneShell.Tab != kit.PhoneTabBots && w.PhoneShell.Tab != kit.PhoneTabTasks {
				// What the other tabs open belongs to the sessions, also after
				// the user came back from a bot's chat or a task.
				w.EnsureLayout().ShowSessions()
			}
			w.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0)
			return
		}

		// Live 1:1 left-edge swipe-back from Level 1 (Thread) to Level 0 (Session List).
		allowEdgePop := !w.NavA.PhoneOnSessionList && !nav.animating && w.UseTouchUI(c) &&
			!w.CanPopCompactPane() && w.PhoneShell.ActiveModal == kit.PhoneModalNone && !w.host.OverlaysBlockingNavigation()
		if !allowEdgePop {
			w.NavB.PhoneRootPopOffset = ui.Point{}
		}

		// Animated Push (Session List -> Thread) or Pop (Thread -> Session List).
		// Cache both translating pages into GPU bitmaps so 120Hz spring slides
		// move two textures instead of re-rasterizing both screens every frame.
		if nav.animating {
			w.renderPhoneRootTransition(c, phoneRootTransitionArgs{
				t: t, p: p, m: m, h: h, windowW: windowW, rootPos: rootPos, pushing: nav.pushing,
				bleedTop: bleedTop, bleedRight: bleedRight, bleedBottom: bleedBottom, bleedLeft: bleedLeft,
				threadBg: threadBg, renderThread: renderThreadChromeAndContent,
			})
			return
		}

		thread := phoneRootThreadHostArgs{
			bar: bar, t: t, p: p, m: m, h: h, vp: vp, windowW: windowW, navTotalH: navTotalH, botPad: threadBotPad,
			bleedTop: bleedTop, bleedRight: bleedRight, bleedBottom: bleedBottom, bleedLeft: bleedLeft,
			threadBg: threadBg, allowEdgePop: allowEdgePop,
			renderThread: renderThreadChromeAndContent,
		}
		if !w.renderPhoneSlide(c, shell, thread) {
			w.renderPhoneRootThreadHost(c, thread)
		}
	})
}

type phoneRootThreadHostArgs struct {
	bar          ui.TitleBar
	t            *ui.Theme
	p            kit.Palette
	m            kit.UIMetrics
	h            float32
	vp           kit.ViewportProfile
	windowW      float32
	navTotalH    float32
	botPad       float32
	bleedTop     float32
	bleedRight   float32
	bleedBottom  float32
	bleedLeft    float32
	threadBg     ui.Color
	allowEdgePop bool
	renderThread func(ui.Element)
}

func (w *Controller) renderPhoneRootHostContent(
	c *ui.Context,
	bar ui.TitleBar,
	host ui.Element,
	wsArgs phoneWorkspacePageArgs,
	h float32,
) {
	t, p, m, vp := wsArgs.Theme, wsArgs.Pal, wsArgs.Met, wsArgs.VP
	host.Children(func() {
		wsArgs.RenderThread = func(ignoreInput bool) ui.Element {
			kit.ResetPhoneModalUnderlayProgress(c)
			threadBody := ui.Column(c.Key("phone-thread-body")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).
				Padding(0, vp.SafeRight, wsArgs.ThreadBotPad, vp.SafeLeft)
			if ignoreInput {
				threadBody.IgnoreInput(true)
			}
			// A swipe from a chat opened over a task starts on the header too,
			// which stays as the chat below it leaves
			// (renderWorkspaceTiledSinglePane).
			w.NavB.PanePop = PanePopDrag{}
			if !ignoreInput && w.CanPopCompactPane() {
				x, left := kit.BackSwipe{Offset: &w.NavB.CompactPanePopOffset, Width: wsArgs.WindowW}.Follow(c, threadBody)
				threadBody.Translate(-x, 0)
				w.NavB.PanePop = PanePopDrag{X: x, Left: left}
			}
			threadBody.Children(func() {
				w.RenderPhoneThreadNavBar(c, bar, t, p, m, h)
				w.RenderContentSlot(c, t, p, m, h, 0)
			})
			if underlayProg := kit.MaxPhoneModalUnderlayProgress(c); underlayProg > 0.005 {
				host.Background(ui.Hex("#000000"))
				threadBody.Background(wsArgs.ThreadBg)
				kit.ApplyCupertinoUnderlayTransform(c, threadBody, underlayProg)
			}
			return threadBody
		}
		w.renderPhoneWorkspacePageStack(c, host, wsArgs)
	})
}

func (w *Controller) renderPhoneRootThreadHost(c *ui.Context, tr phoneRootThreadHostArgs) {
	vp := tr.vp
	// Level 1 (Thread) with optional live 1:1 peeking Session List underlay during swipe-back.
	// The whole page is Draggable (kit.BackSwipe) rather than an overlay on its edge, so
	// taps, vertical scrolling, and long-press text selection pass through unobstructed.
	threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).ZIndex(2).
		Background(tr.threadBg).Clip()
	var dragX, popFrac float32
	if tr.allowEdgePop {
		dragW := max(float32(1), tr.windowW)
		onward := w.phoneOnwardFrom(c)
		swipe := kit.BackSwipe{Offset: &w.NavB.PhoneRootPopOffset, Width: dragW, Onward: onward.leads()}
		dragOpts := swipe.Options(c)
		// A finger that moves picks threadHost itself, but a mouse press
		// belongs to the child under the pointer, so it never reaches
		// that Draggable. The mouse gets a left-edge strip that takes the
		// press, stays anchored while it drags, and moves the thread with it.
		// The strip takes every press it covers, so it stays below the header
		// rows (back button, window drag) and inside the page margin.
		dragSrc := threadHost
		var edge ui.Element
		if kit.HasTouchPointer(c) {
			threadHost.Draggable(&w.NavB.PhoneRootPopOffset, dragOpts)
		} else {
			edgeTop := tr.navTotalH - tr.bleedTop
			edge = ui.Box(c.Key("phone-thread-edge-back")).Absolute().
				Left(-tr.bleedLeft).Top(edgeTop).Bottom(-tr.bleedBottom).
				Width(kit.GestureMouseEdgeWidth).ZIndex(3)
			edge.Draggable(&w.NavB.PhoneRootPopOffset, dragOpts)
			dragSrc = edge
		}
		dragX = dragSrc.DragOffset().X
		if dragX < 0 {
			// The page itself stays: what is in it moves (renderPhoneOnward).
			threadHost.Translate(-dragX, 0)
			onward.x, onward.there = min(-dragX, dragW), swipe.Reached(c, dragSrc)
		}
		w.followPhoneOnward(onward)
		if swipe.Left(c, dragSrc) {
			w.NavA.PhoneRootSkipAnim = true
			w.TouchHapticLight(c)
			if step, ok := w.phoneUnder(); ok {
				w.renderPhoneScreen(c, tr, step.From) // as it was under the finger
				w.PopPhoneScreen(c)
				return
			}
			w.PopPhoneScreen(c)
			w.renderPhoneSessionListPage(c, tr.t, tr.p, tr.m, tr.h).ZIndex(0)
			return
		}
		if dragX > 16 && vp.KeyboardOpen {
			w.BlurFocusedInputs(c)
		}
		if edge.Valid() && dragX > 0 {
			threadHost.Translate(dragX, 0)
			edge.Translate(-dragX, 0)
		}
		popFrac = max(float32(0), min(float32(1), dragX/dragW))
	} else {
		w.followPhoneOnward(phoneOnward{made: w.PhoneShell.onward.made})
	}
	if popFrac > 0.005 {
		w.renderPhoneBelow(c, tr).ZIndex(0).
			Cache().Translate(-tr.windowW*0.30*(1-popFrac), 0).IgnoreInput(true)
		w.phoneScrim(c, tr, 1-popFrac)
		threadHost.BorderWidth(0, 0, 0, 0.5).BorderColor(tr.p.Border.Alpha(0.75)).
			Shadow(-12, 0, 28, 0, ui.RGBA(0, 0, 0, 0.26*(1-popFrac)))
	}
	threadHost.Children(func() {
		pageBody := ui.Column(c.Key("phone-thread-page-body")).Grow(1).MinHeight(0).FillWidth().
			Background(tr.threadBg).Clip()
		if popFrac > 0.005 {
			pageBody.Cache()
		}
		tr.renderThread(pageBody)
	})
}

type phoneRootTransitionArgs struct {
	t            *ui.Theme
	p            kit.Palette
	m            kit.UIMetrics
	h            float32
	windowW      float32
	rootPos      float32
	pushing      bool
	bleedTop     float32
	bleedRight   float32
	bleedBottom  float32
	bleedLeft    float32
	threadBg     ui.Color
	renderThread func(ui.Element)
}

func (w *Controller) renderPhoneRootTransition(c *ui.Context, tr phoneRootTransitionArgs) {
	edgeSep := tr.p.Border.Alpha(0.75)
	underlay := w.renderPhoneSessionListPage(c, tr.t, tr.p, tr.m, tr.h).ZIndex(0).
		Cache().Translate(-tr.windowW*0.30*tr.rootPos, 0)
	if tr.pushing {
		underlay.IgnoreInput(true)
	}
	ui.Box(c.Key("phone-root-scrim")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).ZIndex(1).
		Background(ui.RGBA(0, 0, 0, 0.18*tr.rootPos)).IgnoreInput(true)
	threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).ZIndex(2).
		Background(tr.threadBg).Clip().
		BorderWidth(0, 0, 0, 0.5).BorderColor(edgeSep).
		Translate(tr.windowW*(1-tr.rootPos), 0).
		Shadow(-12, 0, 28, 0, ui.RGBA(0, 0, 0, 0.26*tr.rootPos))
	if !tr.pushing {
		threadHost.IgnoreInput(true)
	}
	threadHost.Children(func() {
		pageBody := ui.Column(c.Key("phone-thread-page-body")).Grow(1).MinHeight(0).FillWidth().
			Background(tr.threadBg).Clip().Cache()
		tr.renderThread(pageBody)
	})
}

func (w *Controller) renderPhonePaneBack(c *ui.Context, p kit.Palette, win *kit.WorkspaceWindow, primaryID, blockID string) {
	tx := w.host.Tx(c)
	backSize := w.TouchControlSize(c, 28)
	radius := float32(8)
	backCol := p.Muted
	if w.UsesPhoneSessionRoot() {
		radius = 10
		backCol = p.Text.Alpha(0.86)
	}
	backBtn := ui.ButtonBase(c.Key("phone-pane-back-"+blockID)).
		Size(backSize, backSize).Shrink(0).Radius(radius).Center().
		Label(tx.NavBack()).Tooltip(tx.NavBack())
	if backBtn.Pressed() {
		backBtn.Background(p.Pressed)
		backCol = p.Text
	} else if kit.TouchHover(c, backBtn) {
		backBtn.Background(p.Hover)
		backCol = p.Text
	}
	kit.ApplyTouchPressScale(c, backBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	backBtn.Children(func() { kit.NavBackIcon.StandardView(c, backCol) })
	kit.BindTouchClick(c, backBtn, func() {
		w.TouchHapticLight(c)
		w.BlurFocusedInputs(c)
		w.PopToPrimaryPane()
		c.Services().Invalidate()
	})
}

func (w *Controller) RenderPhoneCompactChromeBack(c *ui.Context, p kit.Palette) bool {
	if !w.NavA.PhoneWorkspace {
		return false
	}
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return false
	}
	for _, layer := range win.Layers {
		if layer.Kind != kit.LayerKindTiled || layer.Layout == nil {
			continue
		}
		var tiledIDs []string
		kit.CollectLeafBlockIDs(layer.Layout, &tiledIDs)
		if len(tiledIDs) <= 1 {
			return false
		}
		primaryID := w.PhonePrimaryBlockID(win, layer)
		if primaryID != "" && win.FocusedBlockID != "" && win.FocusedBlockID != primaryID {
			w.renderPhonePaneBack(c, p, win, primaryID, win.FocusedBlockID)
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
func (w *Controller) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	vp := w.host.Viewport()
	if vp.WindowW == 0 || vp.WindowH == 0 {
		vp = w.UpdateViewportProfile(c)
	}
	_, winH := c.Size()
	top, right, bottom, left := c.SafeArea()
	sheetMode := vp.IsCompactOrShort()
	if sheetMode {
		imeOpen := vp.KeyboardOpen || bottom >= kit.KeyboardIMEThreshold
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
		// Keep modal focus anchored on the sheet container instead of the first
		// text input so dismissing the iOS keyboard (SurfaceTextInputEnded)
		// cannot bounce focus straight back into a TextInput on the next frame.
		panel.FillWidth().MaxWidth(max(float32(240), vp.UsableW)).MaxHeight(maxH).Radius(18, 18, 0, 0).TabStop(false).FocusRing(false)
		extraBottom := float32(0)
		if !imeOpen {
			extraBottom = bottom
		}
		kit.ApplyAdaptiveDialogMotion(c, backdrop, panel, true, false)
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
	if w.UseTouchUI(c) {
		// Keep modal focus anchored on the dialog panel on touch devices (such as
		// iPad wide viewports) so dismissing the software keyboard cannot bounce
		// focus straight back into the first TextInput on the next frame.
		panel.TabStop(false).FocusRing(false)
	}
	kit.ApplyAdaptiveDialogMotion(c, backdrop, panel, false, false)
	return false, max(float32(160), availH-136)
}

// styleAdaptiveDialogPanel applies surface framing for centered dialogs versus
// flush mobile bottom sheets after configureAdaptiveDialog, keeping controls above
// the Home Indicator when no software keyboard is open.
func (w *Controller) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	sheet, borderColor, desktopRadius, topPad, horizPad, bottomPad :=
		opts.Sheet, opts.BorderColor, opts.DesktopRadius, opts.TopPad, opts.HorizPad, opts.BottomPad
	if !sheet {
		if desktopRadius > 0 {
			panel.Radius(desktopRadius)
		}
		panel.Border(1, borderColor).Padding(topPad, horizPad, bottomPad, horizPad)
		return
	}
	vp := w.host.Viewport()
	if vp.WindowW == 0 || vp.WindowH == 0 {
		vp = w.UpdateViewportProfile(c)
	}
	_, _, bottom, _ := c.SafeArea()
	imeOpen := vp.KeyboardOpen || bottom >= kit.KeyboardIMEThreshold
	extraBottom := float32(0)
	if !imeOpen && bottom > 0 {
		extraBottom = bottom
	}
	effectiveTop := max(float32(22), topPad)
	panel.Radius(20, 20, 0, 0).
		Padding(effectiveTop, horizPad, bottomPad+extraBottom, horizPad)
	kit.DrawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderColor)
}

func (w *Controller) RenderCompactSidebar(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, shell ui.Element, windowW, barHeight float32) {
	if w.UsesPhoneSessionRoot() {
		return
	}
	target := kit.BoolToFloat(w.NavA.CompactSidebarOpen)
	mode := kit.MotionMode(w.host.Motion())
	vp := w.host.Viewport()
	top, left, bottom := vp.SafeTop, vp.SafeLeft, vp.HWBottom
	drawerWidth := w.CompactDrawerWidth(c, windowW)
	sheetWidth := left + drawerWidth
	var progress float32
	if w.NavA.CompactDrawerDragMode != CompactDrawerDragIdle {
		progress = shell.Jump("compact-drawer", w.NavA.CompactDrawerDragProgress)
	} else if mode == kit.MotionOff || c.Preferences().ReduceMotion {
		progress = shell.Jump("compact-drawer", target)
	} else {
		progress = shell.AnimateTo("compact-drawer", target, kit.SidebarAnimation(mode))
	}
	if progress <= 0.001 && !w.NavA.CompactSidebarOpen && w.NavA.CompactDrawerDragMode == CompactDrawerDragIdle {
		return
	}
	progress = max(0, min(progress, 1))
	// Dismiss any active software keyboard once the drawer begins entering so
	// the keyboard never lingers over the mobile sidebar list.
	if w.UseTouchUI(c) && progress > 0.08 && vp.KeyboardOpen {
		w.BlurFocusedInputs(c)
	}
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("compact-sidebar-overlay")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Background(ui.RGBA(0, 0, 0, 0.44*progress)).Modal().Clip()
		if w.NavA.CompactSidebarOpen {
			if w.IsDesktopPlatform() && !w.NavB.TouchInputActive && !kit.UsesTouchControls(c) {
				backdrop.HandleInput(func(ev ui.InputEvent) bool {
					return w.HandleCompactSidebarTrackpadCloseWithContext(c, ev)
				})
			}
			backdropDragging := false
			var closeX float32
			if w.UseTouchUI(c) {
				dragOpts := ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{X: -sheetWidth, W: sheetWidth},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: -sheetWidth}),
					Animation: w.GestureNavAnim(c),
				}
				backdrop.Draggable(&w.NavB.CompactDrawerCloseOffset, dragOpts)
				backdropDragging = backdrop.Dragging()
				closeX = backdrop.DragOffset().X
				backdrop.Translate(-closeX, 0)
				disableMotion := mode == kit.MotionOff || c.Preferences().ReduceMotion || c.Instant()
				if !backdropDragging && w.NavB.CompactDrawerCloseOffset.X <= -sheetWidth*0.5 &&
					(disableMotion || !backdrop.Transitioning() || closeX <= -sheetWidth*0.92) {
					w.NavA.CompactSidebarOpen = false
					w.NavB.CompactDrawerCloseOffset = ui.Point{}
					w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
					shell.Jump("compact-drawer", 0)
					w.host.MarkVisibleActiveSessionRead()
					w.TouchHapticLight(c)
					c.Invalidate()
					return
				}
				if backdropDragging || closeX < -0.5 {
					progress = max(0, min(1, 1+closeX/max(1, sheetWidth)))
					progress = shell.Jump("compact-drawer", progress)
					w.NavA.CompactDrawerDragMode = CompactDrawerDragClose
					w.NavA.CompactDrawerDragProgress = progress
					backdrop.Background(ui.RGBA(0, 0, 0, 0.44*progress))
				} else if w.NavB.CompactDrawerCloseOffset.X == 0 && !backdropDragging && w.NavA.CompactDrawerDragMode == CompactDrawerDragClose {
					w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
				}
			}
		} else {
			w.NavB.CompactDrawerCloseOffset = ui.Point{}
		}
		mods, key, haveKey := w.host.SidebarToggleShortcut()
		if backdrop.OverlayShortcut(0, ui.KeyEscape) || (haveKey && backdrop.OverlayShortcut(mods, key)) {
			w.NavA.CompactSidebarOpen = false
			w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
			w.host.MarkVisibleActiveSessionRead()
		}
		backdrop.Children(func() {
			ui.ButtonBase(c.Key("compact-sidebar-mask")).Absolute().Top(0).Right(0).Bottom(0).
				Left(sheetWidth * progress).AccessHidden(true).TabStop(false).KeepFocus().
				OnClick(func() {
					w.TouchHapticLight(c)
					w.NavA.CompactSidebarOpen = false
					w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
					w.host.MarkVisibleActiveSessionRead()
				})
			_, surface, _, _ := w.host.MainSurfaces(t, p)
			if surface.A < 255 {
				surface = p.Canvas.Mix(surface, float32(surface.A)/255)
			}
			surface.A = 255
			edge, edgeWidth := w.host.SidebarEdgeColor(t.Dark, p)
			drawer := ui.Column(c.Key("sidebar-slot")).Bind(w.host.SidebarGuideHandle()).Absolute().
				Top(0).Bottom(0).Left(0).Width(sheetWidth).
				Translate((progress-1)*sheetWidth, 0).
				Shadow(10, 0, 24, 0, ui.RGBA(0, 0, 0, 0.28*progress)).
				Clip().IgnoreInput(!w.NavA.CompactSidebarOpen && w.NavA.CompactDrawerDragMode == CompactDrawerDragIdle)
			kit.ApplyMobileOverlayPaneGlass(c, drawer, surface, w.IsDesktopPlatform(), w.host.Material() == 0)
			if edge.A > 0 {
				drawer.BorderWidth(0, edgeWidth, 0, 0).BorderColor(edge)
			}
			drawer.Children(func() {
				drawerBody := ui.Column(c.Key("sidebar-slot-body")).Fill().Padding(0, 0, 0, left).Clip()
				if progress > 0.001 && progress < 0.999 {
					drawerBody.Cache()
				}
				drawerBody.Children(func() {
					ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
						column := sideColumnArgs{barH: barHeight, width: SideColumnWidth, over: top, under: bottom}
						if w.EnsureLayout().InPage() {
							column.width = w.CompactDrawerWidth(c, windowW)
						}
						w.renderSideColumn(c, t, p, column)
						if !w.EnsureLayout().InPage() {
							ui.Column(c.Key("sidebar-list")).Grow(1).MinWidth(0).FillHeight().Padding(top, 0, bottom, 0).Children(func() { w.Sidebar(c, t, p, m, barHeight) })
						}
					})
				})
			})
			w.host.TrackLayoutGuide(w.host.Tx(c).LayoutGuidesSidebar(), w.host.SidebarGuideHandle())
		})
	})
}
