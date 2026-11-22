package main

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	phoneWorkspaceWidth        = 600
	compactWorkspaceWidth      = 760
	compactTouchWorkspaceWidth = 960
	shortViewportHeight        = 480
	keyboardIMEThreshold       = 120
	compactSidebarEdge         = 28
	compactSidebarTravel       = 64
	compactSwipeVelocityMin    = 450
	minTouchTarget             = 44
)

type viewportWidthClass uint8

const (
	viewportWidthCompact viewportWidthClass = iota
	viewportWidthMedium
	viewportWidthExpanded
)

type viewportHeightClass uint8

const (
	viewportHeightRegular viewportHeightClass = iota
	viewportHeightShort
)

// ViewportProfile captures window dimensions, hardware vs IME bottom insets,
// and responsive navigation flags for the current frame.
type ViewportProfile struct {
	WindowW, WindowH               float32
	SafeTop, SafeRight, SafeBottom float32
	SafeLeft                       float32
	HWBottom                       float32
	IMEHeight                      float32
	KeyboardOpen                   bool
	UsableW, UsableH               float32
	WidthClass                     viewportWidthClass
	HeightClass                    viewportHeightClass
	CompactShell                   bool
	SinglePane                     bool
	SlideOverInspector             bool
	UseTouchTargets                bool
	DockedComposer                 bool
}

func (p ViewportProfile) IsCompact() bool { return p.WidthClass == viewportWidthCompact }
func (p ViewportProfile) IsMedium() bool  { return p.WidthClass == viewportWidthMedium }
func (p ViewportProfile) IsExpanded() bool {
	return p.WidthClass == viewportWidthExpanded
}
func (p ViewportProfile) IsShort() bool { return p.HeightClass == viewportHeightShort }
func (p ViewportProfile) IsCompactOrShort() bool {
	return p.SinglePane
}

func (a *app) isDesktopPlatform() bool {
	if a != nil && a.platformDesktopOverride != nil {
		return *a.platformDesktopOverride
	}
	return platformDesktop
}

func (a *app) updateViewportProfile(c *ui.Context) ViewportProfile {
	winW, winH := c.Size()
	safeTop, safeRight, safeBottom, safeLeft := c.SafeArea()
	hwBottom := safeBottom
	var imeHeight float32
	var kbOpen bool
	if safeBottom >= keyboardIMEThreshold {
		kbOpen = true
		if a != nil {
			hwBottom = a.hwSafeBottom
		} else {
			hwBottom = 0
		}
		imeHeight = max(float32(0), safeBottom-hwBottom)
	} else if a != nil {
		a.hwSafeBottom = safeBottom
	}
	usableW := max(float32(0), winW-safeLeft-safeRight)
	usableH := max(float32(0), winH-safeTop-hwBottom)

	wClass := viewportWidthExpanded
	if usableW > 0 {
		switch {
		case usableW < phoneWorkspaceWidth:
			wClass = viewportWidthCompact
		case usableW < compactTouchWorkspaceWidth:
			wClass = viewportWidthMedium
		default:
			wClass = viewportWidthExpanded
		}
	}
	hClass := viewportHeightRegular
	if usableH > 0 && usableH < shortViewportHeight {
		hClass = viewportHeightShort
	}

	desktop := a.isDesktopPlatform()
	touchTargets := !desktop || usesTouchControls(c) || (a != nil && a.touchInputActive)
	var compactShell bool
	if !desktop {
		// On iOS/Android/iPadOS keep shell classification strictly geometry-driven
		// so Magic Keyboard connect/disconnect pointer changes never flip layouts.
		compactShell = usableW > 0 && (wClass != viewportWidthExpanded || hClass == viewportHeightShort)
	} else if usesTouchControls(c) || (a != nil && a.touchInputActive) {
		compactShell = usableW > 0 && (wClass != viewportWidthExpanded || hClass == viewportHeightShort)
	} else {
		compactShell = usableW > 0 && usableW < compactWorkspaceWidth
	}
	singlePane := usableW > 0 && (wClass == viewportWidthCompact || hClass == viewportHeightShort)
	slideOver := !singlePane && usableW > 0 && wClass == viewportWidthMedium
	dockedComposer := !desktop || compactShell

	vp := ViewportProfile{
		WindowW:            winW,
		WindowH:            winH,
		SafeTop:            safeTop,
		SafeRight:          safeRight,
		SafeBottom:         safeBottom,
		SafeLeft:           safeLeft,
		HWBottom:           hwBottom,
		IMEHeight:          imeHeight,
		KeyboardOpen:       kbOpen,
		UsableW:            usableW,
		UsableH:            usableH,
		WidthClass:         wClass,
		HeightClass:        hClass,
		CompactShell:       compactShell,
		SinglePane:         singlePane,
		SlideOverInspector: slideOver,
		UseTouchTargets:    touchTargets,
		DockedComposer:     dockedComposer,
	}
	if a != nil {
		a.viewport = vp
		a.phoneWorkspace = singlePane
		a.compactWorkspace = compactShell
	}
	return vp
}

const (
	compactDrawerDragIdle uint8 = iota
	compactDrawerDragOpen
	compactDrawerDragClose
)

func usesTouchControls(c *ui.Context) bool {
	prefs := c.Preferences()
	return prefs.Pointer == ui.PointerCoarse || prefs.NoHover
}

func (a *app) useTouchUI(c *ui.Context) bool {
	if usesTouchControls(c) || (a != nil && a.touchInputActive) {
		return true
	}
	if c == nil && !a.isDesktopPlatform() {
		return true
	}
	return false
}

func isPhoneWorkspace(c *ui.Context) bool {
	windowW, windowH := c.Size()
	top, right, bottom, left := c.SafeArea()
	hwBottom := bottom
	if bottom >= keyboardIMEThreshold {
		hwBottom = 0
	}
	contentW := windowW - left - right
	contentH := windowH - top - hwBottom
	return (contentW > 0 && contentW < phoneWorkspaceWidth) || (contentH > 0 && contentH < shortViewportHeight)
}

func compactWorkspaceThreshold(c *ui.Context) float32 {
	if usesTouchControls(c) {
		return compactTouchWorkspaceWidth
	}
	return compactWorkspaceWidth
}

func workspaceControlSize(c *ui.Context, standard float32) float32 {
	if usesTouchControls(c) {
		return max(standard, minTouchTarget)
	}
	return standard
}

func (a *app) touchControlSize(c *ui.Context, standard float32) float32 {
	if a.useTouchUI(c) {
		return max(standard, minTouchTarget)
	}
	return standard
}

func (a *app) compactDrawerWidth(c *ui.Context, windowW float32) float32 {
	_, right, _, left := c.SafeArea()
	capW := float32(360)
	if !a.isDesktopPlatform() || a.viewport.IsMedium() || a.viewport.IsCompactOrShort() {
		capW = 300
	}
	return min(max(a.sidebarWidth, 280), capW, max(0, windowW-left-right-48))
}

func swipeVelocityX(c *ui.Context, touch ui.Touch, startT time.Time) float32 {
	if c == nil || startT.IsZero() {
		return 0
	}
	dt := c.Now().Sub(startT).Seconds()
	if dt <= 0 || dt > 0.6 {
		return 0
	}
	return (touch.X - touch.StartX) / float32(dt)
}

func (a *app) canPopCompactPane() bool {
	if a == nil || (!a.phoneWorkspace && !a.viewport.SlideOverInspector) {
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
		if primaryID == "" {
			return false
		}
		if a.viewport.SlideOverInspector {
			return !a.compactInspectorDismissed[win.ID]
		}
		return win.FocusedBlockID != "" && win.FocusedBlockID != primaryID
	}
	return false
}

func (a *app) popToPrimaryPane() bool {
	if a == nil {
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
		primaryID := a.phonePrimaryBlockID(win, layer)
		if primaryID == "" {
			return false
		}
		win.FocusedBlockID = primaryID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != primaryID {
			win.ZoomedBlockID = ""
		}
		if a.viewport.SlideOverInspector {
			a.setSlideOverInspectorOpen(win, false)
		}
		a.recordWorkspaceNav()
		return true
	}
	return false
}

func compactSidebarSwipe(touch ui.Touch) bool {
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	return touch.Phase == ui.TouchEnded && touch.StartX >= 0 && touch.StartX <= compactSidebarEdge &&
		dx >= compactSidebarTravel && dx > 1.5*max(dy, -dy)
}

func (a *app) handleCompactSidebarTouchOpen(c *ui.Context, touches []ui.Touch, windowW float32) {
	if len(touches) != 1 {
		if a.compactDrawerDragMode == compactDrawerDragOpen {
			a.compactDrawerDragMode = compactDrawerDragIdle
		}
		return
	}
	touch := touches[0]
	if touch.StartX < 0 || touch.StartX > compactSidebarEdge {
		if a.compactDrawerDragMode == compactDrawerDragOpen {
			a.compactDrawerDragMode = compactDrawerDragIdle
		}
		return
	}
	drawerW := max(1, a.compactDrawerWidth(c, windowW))
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	absDY := max(dy, -dy)
	canPop := a.canPopCompactPane()
	switch touch.Phase {
	case ui.TouchBegan:
		a.compactTouchStartAt = c.Now()
		a.compactSwipePopping = canPop
	case ui.TouchMoved, ui.TouchStationary:
		if a.compactTouchStartAt.IsZero() {
			a.compactTouchStartAt = c.Now()
		}
		if canPop || a.compactSwipePopping {
			a.compactDrawerDragMode = compactDrawerDragIdle
			return
		}
		if a.compactDrawerDragMode == compactDrawerDragOpen || (dx > 8 && dx > 1.5*absDY) {
			a.compactDrawerDragMode = compactDrawerDragOpen
			a.compactDrawerDragProgress = max(0, min(1, dx/drawerW))
		}
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactTouchStartAt)
		a.compactTouchStartAt = time.Time{}
		wasDragging := a.compactDrawerDragMode == compactDrawerDragOpen
		wasPopping := a.compactSwipePopping
		a.compactSwipePopping = false
		a.compactDrawerDragMode = compactDrawerDragIdle
		fastFlick := dx >= 28 && vel >= compactSwipeVelocityMin && dx > 1.5*absDY
		if canPop || wasPopping {
			if (dx >= compactSidebarTravel || fastFlick) && dx > 1.5*absDY {
				a.popToPrimaryPane()
				c.Invalidate()
			}
			return
		}
		if compactSidebarSwipe(touch) || fastFlick || (wasDragging && (dx >= compactSidebarTravel || a.compactDrawerDragProgress >= 0.35)) {
			a.compactSidebarOpen = true
		}
		c.Invalidate()
	case ui.TouchCanceled:
		a.compactTouchStartAt = time.Time{}
		a.compactSwipePopping = false
		a.compactDrawerDragMode = compactDrawerDragIdle
		c.Invalidate()
	}
}

func (a *app) handleCompactSidebarTouchClose(c *ui.Context, touches []ui.Touch, drawerW float32) {
	if len(touches) != 1 {
		if a.compactDrawerDragMode == compactDrawerDragClose {
			a.compactDrawerDragMode = compactDrawerDragIdle
		}
		return
	}
	touch := touches[0]
	drawerW = max(1, drawerW)
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	absDY := max(dy, -dy)
	switch touch.Phase {
	case ui.TouchBegan:
		a.compactTouchStartAt = c.Now()
	case ui.TouchMoved, ui.TouchStationary:
		if a.compactTouchStartAt.IsZero() {
			a.compactTouchStartAt = c.Now()
		}
		if a.compactDrawerDragMode == compactDrawerDragClose || (-dx > 12 && -dx > 1.5*absDY) {
			a.compactDrawerDragMode = compactDrawerDragClose
			a.compactDrawerDragProgress = max(0, min(1, 1+dx/drawerW))
		}
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactTouchStartAt)
		a.compactTouchStartAt = time.Time{}
		wasDragging := a.compactDrawerDragMode == compactDrawerDragClose
		a.compactDrawerDragMode = compactDrawerDragIdle
		fastFlick := -dx >= 28 && -vel >= compactSwipeVelocityMin && -dx > 1.5*absDY
		if (-dx >= compactSidebarTravel && -dx > 1.5*absDY) || fastFlick || (wasDragging && (-dx >= compactSidebarTravel || a.compactDrawerDragProgress <= 0.65)) {
			a.compactSidebarOpen = false
		}
		c.Invalidate()
	case ui.TouchCanceled:
		a.compactTouchStartAt = time.Time{}
		a.compactDrawerDragMode = compactDrawerDragIdle
		c.Invalidate()
	}
}

func (a *app) isCompactSidebarTrackpadSwipe(ev ui.InputEvent) bool {
	if a.touchInputActive || !a.isDesktopPlatform() {
		return false
	}
	f := &a.prefs.Interface
	swipeDX := trackpadSwipeDX(ev)
	if !a.compactWorkspace || a.compactSidebarOpen || !f.Trackpad || f.Gesture == "Off" ||
		ev.Kind != ui.InputScroll || !ev.Precise || ev.Momentum || ev.Mods != 0 ||
		-swipeDX <= 1.5*max(ev.DY, -ev.DY) {
		return false
	}
	return (ev.X >= 0 && ev.X <= compactSidebarEdge) || !a.canNavigateHistory(-1)
}

func (a *app) isCompactSidebarTrackpadClose(ev ui.InputEvent) bool {
	if a.touchInputActive || !a.isDesktopPlatform() {
		return false
	}
	f := &a.prefs.Interface
	swipeDX := trackpadSwipeDX(ev)
	return a.compactWorkspace && a.compactSidebarOpen && f.Trackpad && f.Gesture != "Off" &&
		ev.Kind == ui.InputScroll && ev.Precise && !ev.Momentum && ev.Mods == 0 &&
		swipeDX > 1.5*max(ev.DY, -ev.DY)
}

func (a *app) blurFocusedInputs(c *ui.Context) {
	if a == nil {
		return
	}
	for _, pv := range a.agent.panes {
		if pv != nil {
			pv.composerFocusBind = false
			pv.composerFocused = false
			pv.composerHandle.CancelFocus(c)
		}
	}
	for _, tv := range a.term.views {
		if tv != nil {
			tv.focusBind = false
			tv.pendingFocus = false
			tv.hoverFocused = false
			tv.viewHandle.CancelFocus(c)
		}
	}
	if c != nil {
		c.Invalidate()
	}
}

func (a *app) handleCompactSidebarTrackpadSwipe(ev ui.InputEvent) bool {
	if !a.isCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	if ev.Time.Sub(a.gestureTime) > 300*time.Millisecond {
		a.gestureX = 0
	}
	a.gestureTime = ev.Time
	a.gestureX += trackpadSwipeDX(ev)
	if a.gestureX <= -compactSidebarTravel {
		a.gestureX = 0
		a.compactSidebarOpen = true
	}
	return true
}

func (a *app) handleCompactSidebarTrackpadSwipeWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if !a.isCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	if c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		return false
	}
	if a.handleCompactSidebarTrackpadSwipe(ev) {
		if c != nil {
			c.Invalidate()
		}
		return true
	}
	return false
}

func (a *app) handleCompactSidebarTrackpadCloseWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if !a.isCompactSidebarTrackpadClose(ev) {
		return false
	}
	if c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		return false
	}
	if ev.Time.Sub(a.gestureTime) > 300*time.Millisecond {
		a.gestureX = 0
	}
	a.gestureTime = ev.Time
	a.gestureX += trackpadSwipeDX(ev)
	if a.gestureX >= compactSidebarTravel {
		a.gestureX = 0
		a.compactSidebarOpen = false
		if c != nil {
			c.Invalidate()
		}
	}
	return true
}

func (a *app) compactSidebarToggle(c *ui.Context, p uiPalette, closeDrawer bool) ui.Element {
	tx := a.tx(c)
	key, label := "sidebar-toggle", tx.ShowSidebar()
	if closeDrawer {
		key = "compact-sidebar-close"
	}
	// The label describes the action. In a wide window the sidebar is opened
	// until the user collapses it, so the toggle reads "hide" while visible.
	if closeDrawer || (!a.compactWorkspace && !a.collapsed) {
		label = tx.HideSidebar()
	}
	size := a.touchControlSize(c, 28)
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).
		Radius(6).Center().Label(label).Tooltip(label)
	color := p.Muted
	if btn.Pressed() {
		btn.Background(p.Pressed)
		color = p.Text
	} else if btn.Hovered() {
		btn.Background(p.Hover)
		color = p.Text
	}
	btn.Children(func() { sidebarIcon.standardView(c, color) })
	btn.OnClick(a.toggleSidebar)
	return btn
}

func (a *app) compactSidebarTogglePane() string {
	if a.prefs.Interface.HeaderBehavior != "Always show" {
		return ""
	}
	wl := a.ensureLayout()
	if win := wl.activeWindow(); win != nil {
		for _, layer := range win.Layers {
			if layer.Kind != layerKindTiled || layer.Layout == nil {
				continue
			}
			targetID := layer.Layout.BlockID
			if targetID == "" {
				var tiledIDs []string
				collectLeafBlockIDs(layer.Layout, &tiledIDs)
				if win.ZoomedBlockID != "" {
					for _, id := range tiledIDs {
						if id == win.ZoomedBlockID {
							targetID = id
							break
						}
					}
				} else if a.phoneWorkspace && len(tiledIDs) > 0 {
					targetID = tiledIDs[0]
					for _, id := range tiledIDs {
						if id == win.FocusedBlockID {
							targetID = id
							break
						}
					}
				}
			}
			if targetID == "" {
				return ""
			}
			blk := wl.Blocks[targetID]
			if blk == nil {
				return ""
			}
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
				return ""
			}
			return blk.ID
		}
	}
	return ""
}

func (a *app) phonePrimaryBlockID(win *WorkspaceWindow, layer *WindowLayer) string {
	if win == nil || layer == nil || layer.Layout == nil {
		return ""
	}
	var tiledIDs []string
	collectLeafBlockIDs(layer.Layout, &tiledIDs)
	if len(tiledIDs) == 0 {
		return ""
	}
	if chat := a.primaryChatBlockInWindow(win); chat != nil {
		for _, id := range tiledIDs {
			if id == chat.ID {
				return chat.ID
			}
		}
	}
	return tiledIDs[0]
}

func (a *app) isSlideOverInspectorOpen(win *WorkspaceWindow) bool {
	if a == nil || win == nil || !a.viewport.SlideOverInspector {
		return false
	}
	return !a.compactInspectorDismissed[win.ID]
}

func (a *app) setSlideOverInspectorOpen(win *WorkspaceWindow, open bool) {
	if a == nil || win == nil {
		return
	}
	if a.compactInspectorDismissed == nil {
		a.compactInspectorDismissed = make(map[string]bool)
	}
	if open {
		delete(a.compactInspectorDismissed, win.ID)
	} else {
		a.compactInspectorDismissed[win.ID] = true
	}
}

func (a *app) renderPhonePaneBack(c *ui.Context, p uiPalette, win *WorkspaceWindow, primaryID, blockID string) {
	tx := a.tx(c)
	backSize := a.touchControlSize(c, 28)
	backBtn := ui.ButtonBase(c.Key("phone-pane-back-"+blockID)).
		Size(backSize, backSize).Shrink(0).Radius(6).Center().
		Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Muted
	if backBtn.Pressed() {
		backBtn.Background(p.Pressed)
		backCol = p.Text
	} else if backBtn.Hovered() {
		backBtn.Background(p.Hover)
		backCol = p.Text
	}
	backBtn.Children(func() { navBackIcon.standardView(c, backCol) })
	backBtn.OnClick(func() {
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
	if !a.phoneWorkspace {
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
	return false, max(float32(160), availH-136)
}

// styleAdaptiveDialogPanel applies surface framing for centered dialogs versus
// flush mobile bottom sheets after configureAdaptiveDialog, keeping controls above
// the Home Indicator when no software keyboard is open.
func (a *app) styleAdaptiveDialogPanel(
	c *ui.Context,
	panel ui.Element,
	sheet bool,
	borderColor ui.Color,
	desktopRadius, topPad, horizPad, bottomPad float32,
) {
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
	panel.Radius(20, 20, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(borderColor).
		Padding(effectiveTop, horizPad, bottomPad+extraBottom, horizPad)
}

type adaptiveSheetDragKey struct{ key string }

type adaptiveSheetDragState struct {
	offset   ui.Point
	expanded bool
	prevOpen bool
}

// phonePopoverOrSheet presents build as a viewport-clamped popover on larger
// screens and as a drag-to-dismiss / detent-expandable sheet on compact or
// short screens.
func phonePopoverOrSheet(
	c *ui.Context, key string, anchor ui.Element, open *bool, title string,
	sheetBg, borderCol ui.Color, onOpenSheet func(), build func(panel ui.Element, sheet bool),
) {
	if !isPhoneWorkspace(c) {
		winW, winH := c.Size()
		top, right, bottom, left := c.SafeArea()
		ui.PopoverBase(c, anchor, open, func(panel ui.Element) {
			panel.MaxWidth(max(240, winW-left-right-24)).
				MaxHeight(max(220, winH-top-bottom-28))
			build(panel, false)
		})
		return
	}
	if open != nil && *open && onOpenSheet != nil {
		onOpenSheet()
	}
	st := ui.Local(c.Root(), adaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	isOpen := open != nil && *open
	if !isOpen {
		st.offset = ui.Point{}
		st.prevOpen = false
	} else if !st.prevOpen {
		st.offset = ui.Point{}
		st.prevOpen = true
	}
	top, right, bottom, left := c.SafeArea()
	const dismissDist = float32(110)
	maxPct := float32(82)
	if st.expanded || bottom >= keyboardIMEThreshold {
		maxPct = 92
	}
	bounds := ui.Rect{Y: -72, H: dismissDist*1.8 + 72}
	if st.expanded {
		bounds = ui.Rect{H: dismissDist * 1.8}
	}
	dragOpts := ui.DraggableOptions{
		Axis:   ui.Vertical,
		Bounds: &bounds,
		Snap: func(p ui.Point) ui.Point {
			if p.Y <= -gestureSheetExpandThreshold && !st.expanded {
				st.expanded = true
				playTouchHapticSelection(c)
				c.Invalidate()
				return ui.Point{}
			}
			if p.Y >= dismissDist*0.5 {
				return ui.Point{Y: dismissDist}
			}
			return ui.Point{}
		},
	}
	if c.Preferences().ReduceMotion {
		dragOpts.Animation = ui.Animation{Duration: time.Millisecond}
	} else {
		dragOpts.Animation = ui.Animation{Spring: ui.SpringOptions{
			Duration:  240 * time.Millisecond,
			Bounce:    0.04,
			Precision: 0.25,
		}}
	}
	ui.DialogBase(c.Key(key), open, func(backdrop, panel ui.Element) {
		imeOpen := bottom >= keyboardIMEThreshold
		backdropBottom := float32(0)
		panelPadBottom := max(float32(14), bottom+8)
		if imeOpen {
			backdropBottom = bottom
			panelPadBottom = 12
		}
		backdrop.Background(ui.RGBA(0, 0, 0, 0.44)).
			AlignItems(ui.Stretch).Justify(ui.End).
			Padding(max(24, top+12), right, backdropBottom, left)
		bg := sheetBg
		bg.A = 255
		panel.Column().FillWidth().MaxHeightPercent(maxPct).
			Padding(4, 14, panelPadBottom, 14).Gap(8).
			Radius(20, 20, 0, 0).Clip().
			Background(bg).BorderWidth(1, 0, 0, 0).BorderColor(borderCol).
			Shadow(0, -8, 28, 0, ui.RGBA(0, 0, 0, 0.28)).
			Label(title)
		if !isOpen {
			return
		}
		panel.Draggable(&st.offset, dragOpts)
		shown := panel.DragOffset()
		if !panel.Dragging() && st.offset.Y >= dismissDist*0.82 && (!panel.Transitioning() || shown.Y >= dismissDist*0.78) {
			*open = false
			st.offset = ui.Point{}
			st.prevOpen = false
			playTouchHapticLight(c)
			c.Invalidate()
			return
		}
		dragFrac := max(float32(0), min(float32(1), shown.Y/dismissDist))
		backdrop.Background(ui.RGBA(0, 0, 0, 0.44*(1-dragFrac)))
		if shown.Y < -0.5 {
			up := -shown.Y
			// Keep the bottom edge glued to the keyboard/screen floor while stretching upward.
			panel.Translate(0, up)
			stretchedPct := min(float32(94), maxPct+(up/72)*12)
			panel.MaxHeightPercent(stretchedPct)
		}
		panel.Children(func() {
			grab := ui.ButtonBase(c.Key(key + "-grabber")).FillWidth().Height(22).
				Center().Shrink(0).TabStop(false).FocusRing(false).Label(title)
			grab.OnClick(func() {
				st.expanded = !st.expanded
			})
			grab.Children(func() {
				ui.Box(c).Size(36, 4).Radius(2).Background(borderCol.Alpha(0.85))
			})
			build(panel, true)
		})
	})
}

func (a *app) renderCompactSidebar(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics, shell ui.Element, windowW, barHeight float32) {
	target := boolToFloat(a.compactSidebarOpen)
	mode := motionMode(a.motion)
	vp := a.viewport
	top, left, bottom := vp.SafeTop, vp.SafeLeft, vp.HWBottom
	drawerWidth := a.compactDrawerWidth(c, windowW)
	sheetWidth := left + drawerWidth
	var progress float32
	if a.compactDrawerDragMode != compactDrawerDragIdle {
		progress = shell.Jump("compact-drawer", a.compactDrawerDragProgress)
	} else if mode == motionOff || c.Preferences().ReduceMotion {
		progress = shell.Jump("compact-drawer", target)
	} else {
		progress = shell.AnimateTo("compact-drawer", target, sidebarAnimation(mode))
	}
	if progress <= 0.001 && !a.compactSidebarOpen && a.compactDrawerDragMode == compactDrawerDragIdle {
		return
	}
	progress = max(0, min(progress, 1))
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("compact-sidebar-overlay")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Background(ui.RGBA(0, 0, 0, 0.42*progress)).Modal().Clip()
		if a.compactSidebarOpen {
			if a.isDesktopPlatform() && !a.touchInputActive && !usesTouchControls(c) {
				backdrop.HandleInput(func(ev ui.InputEvent) bool {
					return a.handleCompactSidebarTrackpadCloseWithContext(c, ev)
				})
			}
			a.handleCompactSidebarTouchClose(c, backdrop.Touches(), drawerWidth)
			if a.compactDrawerDragMode == compactDrawerDragClose {
				progress = shell.Jump("compact-drawer", a.compactDrawerDragProgress)
			}
			if a.useTouchUI(c) {
				dragOpts := ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{X: -sheetWidth, W: sheetWidth},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: -sheetWidth}),
					Animation: a.gestureDragAnim(c),
				}
				backdrop.Draggable(&a.compactDrawerCloseOffset, dragOpts)
				closeX := backdrop.DragOffset().X
				backdrop.Translate(-closeX, 0)
				if !backdrop.Dragging() && a.compactDrawerCloseOffset.X <= -sheetWidth*0.5 &&
					(!backdrop.Transitioning() || closeX <= -sheetWidth*0.78) {
					a.compactSidebarOpen = false
					a.compactDrawerCloseOffset = ui.Point{}
					a.compactDrawerDragMode = compactDrawerDragIdle
					a.touchHapticLight(c)
					c.Invalidate()
					return
				}
				if backdrop.Dragging() || closeX < -0.5 {
					progress = max(0, min(1, 1+closeX/max(1, sheetWidth)))
					progress = shell.Jump("compact-drawer", progress)
					a.compactDrawerDragMode = compactDrawerDragClose
					a.compactDrawerDragProgress = progress
					backdrop.Background(ui.RGBA(0, 0, 0, 0.42*progress))
				} else if a.compactDrawerCloseOffset.X == 0 && len(backdrop.Touches()) == 0 && a.compactDrawerDragMode == compactDrawerDragClose {
					a.compactDrawerDragMode = compactDrawerDragIdle
				}
			}
		} else {
			a.compactDrawerCloseOffset = ui.Point{}
		}
		keys := a.prefs.Shortcuts.key("client.sidebar.toggle")
		mods, key, haveKey := parseShortcut(keys)
		if backdrop.OverlayShortcut(0, ui.KeyEscape) ||
			(haveKey && a.prefs.Shortcuts.executableWinner(keys) == "client.sidebar.toggle" && backdrop.OverlayShortcut(mods, key)) {
			a.compactSidebarOpen = false
			a.compactDrawerDragMode = compactDrawerDragIdle
		}
		backdrop.Children(func() {
			ui.ButtonBase(c.Key("compact-sidebar-mask")).Absolute().Top(0).Right(0).Bottom(0).
				Left(sheetWidth * progress).AccessHidden(true).TabStop(false).KeepFocus().
				OnClick(func() {
					a.compactSidebarOpen = false
					a.compactDrawerDragMode = compactDrawerDragIdle
				})
			_, surface, _, _ := a.mainSurfaces(t, p)
			if surface.A < 255 {
				surface = p.Canvas.Mix(surface, float32(surface.A)/255)
			}
			surface.A = 255
			edge, edgeWidth := a.sidebarEdgeColor(t.Dark, p)
			drawer := ui.Column(c.Key("sidebar-slot")).Bind(&a.layoutGuides.sidebar).Absolute().
				Top(0).Bottom(0).Left(0).Width(sheetWidth).Padding(top, 0, bottom, left).
				Translate((progress-1)*sheetWidth, 0).
				Background(surface).Clip().IgnoreInput(!a.compactSidebarOpen && a.compactDrawerDragMode == compactDrawerDragIdle)
			if edge.A > 0 {
				drawer.BorderWidth(0, edgeWidth, 0, 0).BorderColor(edge)
			}
			drawer.Children(func() { a.sidebar(c, t, p, m, barHeight) })
			a.trackLayoutGuide(a.tx(c).LayoutGuidesSidebar(), &a.layoutGuides.sidebar)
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

func agentComposerSteerKey(k ui.TextKey) bool {
	return k.Key == ui.KeyEnter && (k.Mods == ui.Cmd || k.Mods == ui.Super)
}

func agentComposerSubmitHint(c *ui.Context) string {
	if usesTouchControls(c) {
		return " (⌘↩)"
	}
	return " (↩)"
}
