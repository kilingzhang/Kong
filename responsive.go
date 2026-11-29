package main

import (
	"flag"
	"github.com/egoist/mygo/ui"
	"runtime"
	"time"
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

func (p ViewportProfile) IsMedium() bool { return p.WidthClass == viewportWidthMedium }

func (p ViewportProfile) IsShort() bool { return p.HeightClass == viewportHeightShort }

func (p ViewportProfile) IsCompactOrShort() bool {
	return p.SinglePane
}

func (a *app) isDesktopPlatform() bool {
	if a != nil && a.compactNavB.platformDesktopOverride != nil {
		return *a.compactNavB.platformDesktopOverride
	}
	return platformDesktop
}

// usesPhoneSessionRoot reports whether this viewport uses a standalone full-screen
// Session List root page instead of an overlay sidebar drawer (iOS/Android phone
// layouts, matching T3 Code's compact mobile navigation stack).
func (a *app) usesPhoneSessionRoot() bool {
	return a != nil && !a.isDesktopPlatform() && a.compactNavA.phoneWorkspace
}

// enterPhoneThreadView navigates from the standalone mobile Session List page into
// the active thread/workspace screen.
func (a *app) enterPhoneThreadView() {
	if a == nil {
		return
	}
	a.compactNavA.compactSidebarOpen = false
	if a.usesPhoneSessionRoot() || !a.isDesktopPlatform() {
		a.compactNavA.phoneOnSessionList = false
		a.compactNavB.phoneRootPopOffset = ui.Point{}
		a.compactNavA.phoneRootSkipAnim = false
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
	a.compactNavA.compactSidebarOpen = false
	a.compactNavB.phoneRootPopOffset = ui.Point{}
	a.compactNavA.phoneOnSessionList = true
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
			hwBottom = a.compactNavB.hwSafeBottom
		} else {
			hwBottom = 0
		}
		imeHeight = max(float32(0), safeBottom-hwBottom)
	} else if a != nil {
		a.compactNavB.hwSafeBottom = safeBottom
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
	touchTargets := !desktop || usesTouchControls(c) || (a != nil && a.compactNavB.touchInputActive)
	var compactShell bool
	if !desktop {
		// On iOS/Android/iPadOS keep shell classification strictly geometry-driven
		// so Magic Keyboard connect/disconnect pointer changes never flip layouts.
		compactShell = usableW > 0 && (wClass != viewportWidthExpanded || hClass == viewportHeightShort)
	} else if usesTouchControls(c) || (a != nil && a.compactNavB.touchInputActive) {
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
		a.compactNavA.phoneWorkspace = singlePane
		a.compactNavA.compactWorkspace = compactShell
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
	if usesTouchControls(c) || (a != nil && a.compactNavB.touchInputActive) {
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
	if a == nil || (!a.compactNavA.phoneWorkspace && !a.viewport.SlideOverInspector) {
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
			return !a.compactNavB.compactInspectorDismissed[win.ID]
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
		if a.compactNavA.compactDrawerDragMode == compactDrawerDragOpen {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		}
		return
	}
	touch := touches[0]
	if touch.StartX < 0 || touch.StartX > compactSidebarEdge {
		if a.compactNavA.compactDrawerDragMode == compactDrawerDragOpen {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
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
		a.compactNavA.compactTouchStartAt = c.Now()
		a.compactNavB.compactSwipePopping = canPop
	case ui.TouchMoved, ui.TouchStationary:
		if a.compactNavA.compactTouchStartAt.IsZero() {
			a.compactNavA.compactTouchStartAt = c.Now()
		}
		if canPop || a.compactNavB.compactSwipePopping {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
			return
		}
		if a.compactNavA.compactDrawerDragMode == compactDrawerDragOpen || (dx > 8 && dx > 1.5*absDY) {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragOpen
			a.compactNavA.compactDrawerDragProgress = max(0, min(1, dx/drawerW))
		}
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactNavA.compactTouchStartAt)
		a.compactNavA.compactTouchStartAt = time.Time{}
		wasDragging := a.compactNavA.compactDrawerDragMode == compactDrawerDragOpen
		wasPopping := a.compactNavB.compactSwipePopping
		a.compactNavB.compactSwipePopping = false
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		fastFlick := dx >= 28 && vel >= compactSwipeVelocityMin && dx > 1.5*absDY
		if canPop || wasPopping {
			if (dx >= compactSidebarTravel || fastFlick) && dx > 1.5*absDY {
				a.popToPrimaryPane()
				c.Invalidate()
			}
			return
		}
		if compactSidebarSwipe(touch) || fastFlick || (wasDragging && (dx >= compactSidebarTravel || a.compactNavA.compactDrawerDragProgress >= 0.35)) {
			a.compactNavA.compactSidebarOpen = true
		}
		c.Invalidate()
	case ui.TouchCanceled:
		a.compactNavA.compactTouchStartAt = time.Time{}
		a.compactNavB.compactSwipePopping = false
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		c.Invalidate()
	}
}

func (a *app) handleCompactSidebarTouchClose(c *ui.Context, touches []ui.Touch, drawerW float32) {
	if len(touches) != 1 {
		if a.compactNavA.compactDrawerDragMode == compactDrawerDragClose {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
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
		a.compactNavA.compactTouchStartAt = c.Now()
	case ui.TouchMoved, ui.TouchStationary:
		if a.compactNavA.compactTouchStartAt.IsZero() {
			a.compactNavA.compactTouchStartAt = c.Now()
		}
		if a.compactNavA.compactDrawerDragMode == compactDrawerDragClose || (-dx > 12 && -dx > 1.5*absDY) {
			a.compactNavA.compactDrawerDragMode = compactDrawerDragClose
			a.compactNavA.compactDrawerDragProgress = max(0, min(1, 1+dx/drawerW))
		}
	case ui.TouchEnded:
		vel := swipeVelocityX(c, touch, a.compactNavA.compactTouchStartAt)
		a.compactNavA.compactTouchStartAt = time.Time{}
		wasDragging := a.compactNavA.compactDrawerDragMode == compactDrawerDragClose
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		fastFlick := -dx >= 28 && -vel >= compactSwipeVelocityMin && -dx > 1.5*absDY
		if (-dx >= compactSidebarTravel && -dx > 1.5*absDY) || fastFlick || (wasDragging && (-dx >= compactSidebarTravel || a.compactNavA.compactDrawerDragProgress <= 0.65)) {
			a.compactNavA.compactSidebarOpen = false
			a.markVisibleActiveSessionRead()
		}
		c.Invalidate()
	case ui.TouchCanceled:
		a.compactNavA.compactTouchStartAt = time.Time{}
		a.compactNavA.compactDrawerDragMode = compactDrawerDragIdle
		c.Invalidate()
	}
}

func (a *app) isCompactSidebarTrackpadSwipe(ev ui.InputEvent) bool {
	if a.compactNavB.touchInputActive || !a.isDesktopPlatform() {
		return false
	}
	f := &a.prefs.Interface
	swipeDX := trackpadSwipeDX(ev)
	if !a.compactNavA.compactWorkspace || a.compactNavA.compactSidebarOpen || !f.Trackpad || f.Gesture == "Off" ||
		ev.Kind != ui.InputScroll || !ev.Precise || ev.Momentum || ev.Mods != 0 ||
		-swipeDX <= 1.5*max(ev.DY, -ev.DY) {
		return false
	}
	return (ev.X >= 0 && ev.X <= compactSidebarEdge) || !a.canNavigateHistory(-1)
}

func (a *app) isCompactSidebarTrackpadClose(ev ui.InputEvent) bool {
	if a.compactNavB.touchInputActive || !a.isDesktopPlatform() {
		return false
	}
	f := &a.prefs.Interface
	swipeDX := trackpadSwipeDX(ev)
	return a.compactNavA.compactWorkspace && a.compactNavA.compactSidebarOpen && f.Trackpad && f.Gesture != "Off" &&
		ev.Kind == ui.InputScroll && ev.Precise && !ev.Momentum && ev.Mods == 0 &&
		swipeDX > 1.5*max(ev.DY, -ev.DY)
}

func (a *app) blurFocusedInputs(c *ui.Context) {
	if a == nil {
		return
	}
	for _, pv := range a.agent.panes {
		if pv != nil {
			pv.compFocus.composerFocusBind = false
			pv.compFocus.composerFocused = false
			pv.compFocus.composerHandle.CancelFocus(c)
		}
	}
	for _, tv := range a.term.views {
		if tv != nil {
			tv.staging.focusBind = false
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
	if ev.Time.Sub(a.winLifecycle.gestureTime) > 300*time.Millisecond {
		a.winLifecycle.gestureX = 0
	}
	a.winLifecycle.gestureTime = ev.Time
	a.winLifecycle.gestureX += trackpadSwipeDX(ev)
	if a.winLifecycle.gestureX <= -compactSidebarTravel {
		a.winLifecycle.gestureX = 0
		a.compactNavA.compactSidebarOpen = true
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
	if ev.Time.Sub(a.winLifecycle.gestureTime) > 300*time.Millisecond {
		a.winLifecycle.gestureX = 0
	}
	a.winLifecycle.gestureTime = ev.Time
	a.winLifecycle.gestureX += trackpadSwipeDX(ev)
	if a.winLifecycle.gestureX >= compactSidebarTravel {
		a.winLifecycle.gestureX = 0
		a.compactNavA.compactSidebarOpen = false
		a.markVisibleActiveSessionRead()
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
	if closeDrawer || (!a.compactNavA.compactWorkspace && !a.collapsed) {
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
		if a.compactNavA.compactWorkspace && !a.compactNavA.compactSidebarOpen {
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
				} else if a.compactNavA.phoneWorkspace && len(tiledIDs) > 0 {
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
	return !a.compactNavB.compactInspectorDismissed[win.ID]
}

func (a *app) setSlideOverInspectorOpen(win *WorkspaceWindow, open bool) {
	if a == nil || win == nil {
		return
	}
	if a.compactNavB.compactInspectorDismissed == nil {
		a.compactNavB.compactInspectorDismissed = make(map[string]bool)
	}
	if open {
		delete(a.compactNavB.compactInspectorDismissed, win.ID)
	} else {
		a.compactNavB.compactInspectorDismissed[win.ID] = true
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
		a.compactNavA.phoneRootSkipAnim = false
		a.returnToPhoneSessionList(c)
	})
}
