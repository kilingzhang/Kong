package main

import (
	"flag"
	"runtime"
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

// usesPhoneSessionRoot reports whether this viewport uses a standalone full-screen
// Session List root page instead of an overlay sidebar drawer (iOS/Android phone
// layouts, matching T3 Code's compact mobile navigation stack).
func (a *app) usesPhoneSessionRoot() bool {
	return a != nil && !a.isDesktopPlatform() && a.phoneWorkspace
}

// enterPhoneThreadView navigates from the standalone mobile Session List page into
// the active thread/workspace screen.
func (a *app) enterPhoneThreadView() {
	if a == nil {
		return
	}
	a.compactSidebarOpen = false
	if a.usesPhoneSessionRoot() || !a.isDesktopPlatform() {
		a.phoneOnSessionList = false
		a.phoneRootPopOffset = ui.Point{}
		a.phoneRootSkipAnim = false
	}
}

// returnToPhoneSessionList pops from the active thread view back to the standalone
// mobile Session List root page.
func (a *app) returnToPhoneSessionList(c *ui.Context) {
	if a == nil {
		return
	}
	if c != nil {
		a.blurFocusedInputs(c)
	}
	a.compactSidebarOpen = false
	a.phoneRootPopOffset = ui.Point{}
	a.phoneOnSessionList = true
	if c != nil {
		c.Invalidate()
	} else {
		a.invalidateAllWindows()
	}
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
		setMobileGlassContext(c, a.mobileLiquidGlassActive(c))
	}
	return vp
}

const (
	compactDrawerDragIdle uint8 = iota
	compactDrawerDragOpen
	compactDrawerDragClose
)

func windowsHasHoverMouse(prefs ui.Preferences) bool {
	return runtime.GOOS == "windows" &&
		flag.Lookup("test.timeout") == nil &&
		prefs.AnyPointer == ui.PointerFine &&
		!prefs.NoAnyHover
}

func effectiveNoHover(c *ui.Context) bool {
	if c == nil {
		return false
	}
	prefs := c.Preferences()
	if windowsHasHoverMouse(prefs) {
		return false
	}
	return prefs.NoHover
}

func usesTouchControls(c *ui.Context) bool {
	prefs := c.Preferences()
	if windowsHasHoverMouse(prefs) {
		return false
	}
	return prefs.Pointer == ui.PointerCoarse || prefs.NoHover
}

func platformCmdKeyText(macText, nonDarwinText string) string {
	if runtime.GOOS == "darwin" {
		return macText
	}
	return nonDarwinText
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
		Radius(8).Center().Label(label).Tooltip(label)
	color := p.Muted
	if btn.Pressed() {
		btn.Background(p.Pressed)
		color = p.Text
	} else if touchHover(c, btn) {
		btn.Background(p.Hover)
		color = p.Text
	}
	applyTouchPressScale(c, btn, 0.92, a.agentMotionDisabled(c))
	btn.Children(func() { sidebarIcon.standardView(c, color) })
	btn.OnClick(func() {
		if a.compactWorkspace && !a.compactSidebarOpen {
			a.blurFocusedInputs(c)
		}
		a.touchHapticSelection(c)
		a.toggleSidebar()
	})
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

func (a *app) renderPhoneSessionListBack(c *ui.Context, p uiPalette, blockID string) {
	tx := a.tx(c)
	backSize := a.touchControlSize(c, 28)
	backBtn := ui.ButtonBase(c.Key("phone-session-list-back-"+blockID)).
		Size(backSize, backSize).Shrink(0).Radius(10).Center().
		Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Text.Alpha(0.84)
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
		a.phoneRootSkipAnim = false
		a.returnToPhoneSessionList(c)
	})
}

func (a *app) handlePhoneRootTouchPop(c *ui.Context, touches []ui.Touch, windowW float32) {
	if len(touches) != 1 || a.canPopCompactPane() || a.onboarding.open || a.screensaver.open || a.usage.open || a.settings.inWindowOpen {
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
		a.compactTouchStartAt = c.Now()
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactTouchStartAt)
		a.compactTouchStartAt = time.Time{}
		fastFlick := dx >= 28 && vel >= compactSwipeVelocityMin && dx > 1.5*absDY
		if (dx >= compactSidebarTravel && dx > 1.5*absDY) || fastFlick {
			a.touchHapticLight(c)
			a.phoneRootSkipAnim = false
			a.returnToPhoneSessionList(c)
		}
	case ui.TouchCanceled:
		a.compactTouchStartAt = time.Time{}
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

func (a *app) renderPhoneRootNavigationStack(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics,
	bar ui.TitleBar, shell ui.Element, vp ViewportProfile, windowW, h float32,
) {
	disableMotion := a.agentMotionDisabled(c) || c.Instant()
	nav := ui.Local(shell, "phone-root-nav", func() phoneRootNavState {
		return phoneRootNavState{
			inited:     true,
			prevOnList: a.phoneOnSessionList,
		}
	})
	if !nav.inited {
		nav.inited = true
		nav.prevOnList = a.phoneOnSessionList
	}
	if nav.prevOnList != a.phoneOnSessionList {
		nav.prevOnList = a.phoneOnSessionList
		if a.phoneRootSkipAnim || disableMotion {
			a.phoneRootSkipAnim = false
			nav.animating = false
			nav.primed = false
			shell.Jump("phone-root-t", 1)
		} else {
			nav.animating = true
			nav.pushing = !a.phoneOnSessionList
			nav.primed = false
			shell.Jump("phone-root-t", 0)
			c.AnimationFrame()
		}
	}

	navT := float32(1)
	if nav.animating {
		if disableMotion {
			nav.animating = false
			navT = shell.Jump("phone-root-t", 1)
		} else if !nav.primed {
			nav.primed = true
			navT = shell.AnimateTo("phone-root-t", 1, a.gestureNavAnim(c))
		} else {
			navT = shell.AnimateTo("phone-root-t", 1, a.gestureNavAnim(c))
		}
		navT = max(float32(0), min(float32(1), navT))
		if navT >= 0.996 {
			nav.animating = false
			navT = 1
		}
	}

	renderThreadChromeAndContent := func(host ui.Element) {
		host.Children(func() {
			if a.compactTogglePane == "" {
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
		if a.phoneOnSessionList && !nav.animating {
			a.phoneRootPopOffset = ui.Point{}
			a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0)
			return
		}

		// Live 1:1 left-edge swipe-back from Level 1 (Thread) to Level 0 (Session List).
		allowEdgePop := !a.phoneOnSessionList && !nav.animating && a.useTouchUI(c) &&
			!a.canPopCompactPane() && !a.onboarding.open && !a.screensaver.open && !a.usage.open && !a.settings.inWindowOpen
		if !allowEdgePop {
			a.phoneRootPopOffset = ui.Point{}
		}

		// Animated Push (Session List -> Thread) or Pop (Thread -> Session List).
		// Cache both translating pages into GPU bitmaps so 120Hz spring slides
		// move two textures instead of re-rasterizing both screens every frame.
		if nav.animating {
			edgeSep := p.Border.Alpha(0.75)
			if nav.pushing {
				underlay := a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0).
					Cache().Translate(-windowW*0.22*navT, 0).IgnoreInput(true)
				_ = underlay
				ui.Box(c.Key("phone-root-scrim")).Absolute().Fill().ZIndex(1).
					Background(ui.RGBA(0, 0, 0, 0.16*navT)).IgnoreInput(true)
				threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().Fill().ZIndex(2).
					Background(threadBg).Clip().Cache().
					BorderWidth(0, 0, 0, 0.5).BorderColor(edgeSep).
					Translate(windowW*(1-navT), 0).
					Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24*(1-navT*0.6)))
				renderThreadChromeAndContent(threadHost)
			} else {
				a.renderPhoneSessionListPage(c, t, p, m, h).ZIndex(0).
					Cache().Translate(-windowW*0.22*(1-navT), 0)
				ui.Box(c.Key("phone-root-scrim")).Absolute().Fill().ZIndex(1).
					Background(ui.RGBA(0, 0, 0, 0.16*(1-navT))).IgnoreInput(true)
				threadHost := ui.Column(c.Key("phone-thread-host")).Absolute().Fill().ZIndex(2).
					Background(threadBg).Clip().Cache().IgnoreInput(true).
					BorderWidth(0, 0, 0, 0.5).BorderColor(edgeSep).
					Translate(windowW*navT, 0).
					Shadow(-10, 0, 26, 0, ui.RGBA(0, 0, 0, 0.24*(1-navT)))
				renderThreadChromeAndContent(threadHost)
			}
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
			threadHost.Draggable(&a.phoneRootPopOffset, dragOpts)
			dragX = threadHost.DragOffset().X
			if !threadHost.Dragging() && a.phoneRootPopOffset.X >= dragW*0.5 &&
				(disableMotion || !threadHost.Transitioning() || dragX >= dragW*0.92) {
				a.phoneRootSkipAnim = true
				a.phoneRootPopOffset = ui.Point{}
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
	if c == nil || !isPhoneWorkspace(c) || c.Preferences().ReduceMotion || c.Instant() {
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
	st := ui.Local(c.Root(), adaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
		return adaptiveSheetDragState{}
	})
	isOpen := open != nil && *open
	disableMotion := c.Preferences().ReduceMotion || c.Instant()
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
	top, right, bottom, left := c.SafeArea()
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

	maxPct := float32(82)
	if st.expanded || bottom >= keyboardIMEThreshold {
		maxPct = 92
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
	// Dismiss any active software keyboard once the drawer begins entering so
	// the keyboard never lingers over the mobile sidebar list.
	if a.useTouchUI(c) && progress > 0.08 && vp.KeyboardOpen {
		a.blurFocusedInputs(c)
	}
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("compact-sidebar-overlay")).Absolute().Top(0).Right(0).Bottom(0).Left(0).
			Background(ui.RGBA(0, 0, 0, 0.44*progress)).Modal().Clip()
		if a.compactSidebarOpen {
			if a.isDesktopPlatform() && !a.touchInputActive && !usesTouchControls(c) {
				backdrop.HandleInput(func(ev ui.InputEvent) bool {
					return a.handleCompactSidebarTrackpadCloseWithContext(c, ev)
				})
			}
			touches := backdrop.Touches()
			if len(touches) > 0 {
				a.handleCompactSidebarTouchClose(c, touches, drawerWidth)
				if a.compactDrawerDragMode == compactDrawerDragClose {
					progress = shell.Jump("compact-drawer", a.compactDrawerDragProgress)
				}
			}
			if a.useTouchUI(c) {
				dragOpts := ui.DraggableOptions{
					Axis:      ui.Horizontal,
					Bounds:    &ui.Rect{X: -sheetWidth, W: sheetWidth},
					Rigid:     true,
					Snap:      ui.Nearest(ui.Point{}, ui.Point{X: -sheetWidth}),
					Animation: a.gestureNavAnim(c),
				}
				backdrop.Draggable(&a.compactDrawerCloseOffset, dragOpts)
				closeX := backdrop.DragOffset().X
				backdrop.Translate(-closeX, 0)
				disableMotion := mode == motionOff || c.Preferences().ReduceMotion || c.Instant()
				if !backdrop.Dragging() && a.compactDrawerCloseOffset.X <= -sheetWidth*0.5 &&
					(disableMotion || !backdrop.Transitioning() || closeX <= -sheetWidth*0.92) {
					a.compactSidebarOpen = false
					a.compactDrawerCloseOffset = ui.Point{}
					a.compactDrawerDragMode = compactDrawerDragIdle
					shell.Jump("compact-drawer", 0)
					a.touchHapticLight(c)
					c.Invalidate()
					return
				}
				if backdrop.Dragging() || closeX < -0.5 {
					progress = max(0, min(1, 1+closeX/max(1, sheetWidth)))
					progress = shell.Jump("compact-drawer", progress)
					a.compactDrawerDragMode = compactDrawerDragClose
					a.compactDrawerDragProgress = progress
					backdrop.Background(ui.RGBA(0, 0, 0, 0.44*progress))
				} else if a.compactDrawerCloseOffset.X == 0 && len(touches) == 0 && a.compactDrawerDragMode == compactDrawerDragClose {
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
					a.touchHapticLight(c)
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
				Shadow(10, 0, 28, 0, ui.RGBA(0, 0, 0, 0.28*progress)).
				Clip().IgnoreInput(!a.compactSidebarOpen && a.compactDrawerDragMode == compactDrawerDragIdle)
			if progress > 0.001 && progress < 0.999 {
				drawer.Cache()
			}
			a.applyMobileOverlayPaneGlass(c, drawer, surface)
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
