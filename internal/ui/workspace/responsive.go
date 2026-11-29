package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"time"
)

func (w *Controller) IsDesktopPlatform() bool {
	if w != nil && w.NavB.PlatformDesktopOverride != nil {
		return *w.NavB.PlatformDesktopOverride
	}
	return kit.PlatformDesktop
}

// usesPhoneSessionRoot reports whether this viewport uses a standalone full-screen
// Session List root page instead of an overlay sidebar drawer (iOS/Android phone
// layouts, matching T3 Code's compact mobile navigation stack).
func (w *Controller) UsesPhoneSessionRoot() bool {
	return w != nil && !w.IsDesktopPlatform() && w.NavA.PhoneWorkspace
}

// enterPhoneThreadView navigates from the standalone mobile Session List page into
// the active thread/workspace screen.
func (w *Controller) EnterPhoneThreadView() {
	if w == nil {
		return
	}
	w.NavA.CompactSidebarOpen = false
	if w.UsesPhoneSessionRoot() || !w.IsDesktopPlatform() {
		w.NavA.PhoneOnSessionList = false
		w.NavB.PhoneRootPopOffset = ui.Point{}
		w.NavA.PhoneRootSkipAnim = false
	}
}

// returnToPhoneSessionList pops from the active thread view back to the standalone
// mobile Session List root page.
func (w *Controller) ReturnToPhoneSessionList(c *ui.Context) {
	if w == nil {
		return
	}
	if c != nil {
		w.BlurFocusedInputs(c)
	}
	w.NavA.CompactSidebarOpen = false
	w.NavB.PhoneRootPopOffset = ui.Point{}
	w.NavA.PhoneOnSessionList = true
	if c != nil {
		c.Invalidate()
	} else {
		w.host.InvalidateAllWindows()
	}
}

func (w *Controller) UpdateViewportProfile(c *ui.Context) kit.ViewportProfile {
	winW, winH := c.Size()
	safeTop, safeRight, safeBottom, safeLeft := c.SafeArea()
	hwBottom := safeBottom
	var imeHeight float32
	var kbOpen bool
	if safeBottom >= kit.KeyboardIMEThreshold {
		kbOpen = true
		if w != nil {
			hwBottom = w.NavB.HwSafeBottom
		} else {
			hwBottom = 0
		}
		imeHeight = max(float32(0), safeBottom-hwBottom)
	} else if w != nil {
		w.NavB.HwSafeBottom = safeBottom
	}
	usableW := max(float32(0), winW-safeLeft-safeRight)
	usableH := max(float32(0), winH-safeTop-hwBottom)

	wClass := kit.ViewportWidthExpanded
	if usableW > 0 {
		switch {
		case usableW < kit.PhoneWorkspaceWidth:
			wClass = kit.ViewportWidthCompact
		case usableW < kit.CompactTouchWorkspaceWidth:
			wClass = kit.ViewportWidthMedium
		default:
			wClass = kit.ViewportWidthExpanded
		}
	}
	hClass := kit.ViewportHeightRegular
	if usableH > 0 && usableH < kit.ShortViewportHeight {
		hClass = kit.ViewportHeightShort
	}

	desktop := w.IsDesktopPlatform()
	touchTargets := !desktop || kit.UsesTouchControls(c) || (w != nil && w.NavB.TouchInputActive)
	var compactShell bool
	if !desktop {
		// On iOS/Android/iPadOS keep shell classification strictly geometry-driven
		// so Magic Keyboard connect/disconnect pointer changes never flip layouts.
		compactShell = usableW > 0 && (wClass != kit.ViewportWidthExpanded || hClass == kit.ViewportHeightShort)
	} else if kit.UsesTouchControls(c) || (w != nil && w.NavB.TouchInputActive) {
		compactShell = usableW > 0 && (wClass != kit.ViewportWidthExpanded || hClass == kit.ViewportHeightShort)
	} else {
		compactShell = usableW > 0 && usableW < kit.CompactWorkspaceWidth
	}
	singlePane := usableW > 0 && (wClass == kit.ViewportWidthCompact || hClass == kit.ViewportHeightShort)
	slideOver := !singlePane && usableW > 0 && wClass == kit.ViewportWidthMedium
	dockedComposer := !desktop || compactShell

	vp := kit.ViewportProfile{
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
	if w != nil {
		w.host.SetViewport(vp)
		w.NavA.PhoneWorkspace = singlePane
		w.NavA.CompactWorkspace = compactShell
		kit.SetMobileGlassContext(c, kit.MobileLiquidGlassActive(c, w.IsDesktopPlatform(), w.host.Material() == 0))
	}
	return vp
}

func (w *Controller) UseTouchUI(c *ui.Context) bool {
	if kit.UsesTouchControls(c) || (w != nil && w.NavB.TouchInputActive) {
		return true
	}
	if c == nil && !w.IsDesktopPlatform() {
		return true
	}
	return false
}

func (w *Controller) TouchControlSize(c *ui.Context, standard float32) float32 {
	if w.UseTouchUI(c) {
		return max(standard, kit.MinTouchTarget)
	}
	return standard
}

func (w *Controller) CompactDrawerWidth(c *ui.Context, windowW float32) float32 {
	_, right, _, left := c.SafeArea()
	capW := float32(360)
	if !w.IsDesktopPlatform() || w.host.Viewport().IsMedium() || w.host.Viewport().IsCompactOrShort() {
		capW = 300
	}
	return min(max(w.host.SidebarWidth(), 280), capW, max(0, windowW-left-right-48))
}

func (w *Controller) CanPopCompactPane() bool {
	if w == nil || (!w.NavA.PhoneWorkspace && !w.host.Viewport().SlideOverInspector) {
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
		if primaryID == "" {
			return false
		}
		if w.host.Viewport().SlideOverInspector {
			return !w.NavB.CompactInspectorDismissed[win.ID]
		}
		return win.FocusedBlockID != "" && win.FocusedBlockID != primaryID
	}
	return false
}

func (w *Controller) PopToPrimaryPane() bool {
	if w == nil {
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
		primaryID := w.PhonePrimaryBlockID(win, layer)
		if primaryID == "" {
			return false
		}
		win.FocusedBlockID = primaryID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != primaryID {
			win.ZoomedBlockID = ""
		}
		if w.host.Viewport().SlideOverInspector {
			w.SetSlideOverInspectorOpen(win, false)
		}
		w.host.RecordWorkspaceNav()
		return true
	}
	return false
}

func (w *Controller) HandleCompactSidebarTouchOpen(c *ui.Context, touches []ui.Touch, windowW float32) {
	if len(touches) != 1 {
		if w.NavA.CompactDrawerDragMode == CompactDrawerDragOpen {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		}
		return
	}
	touch := touches[0]
	if touch.StartX < 0 || touch.StartX > kit.CompactSidebarEdge {
		if w.NavA.CompactDrawerDragMode == CompactDrawerDragOpen {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		}
		return
	}
	drawerW := max(1, w.CompactDrawerWidth(c, windowW))
	dx := touch.X - touch.StartX
	dy := touch.Y - touch.StartY
	absDY := max(dy, -dy)
	canPop := w.CanPopCompactPane()
	switch touch.Phase {
	case ui.TouchBegan:
		w.NavA.CompactTouchStartAt = c.Now()
		w.NavB.CompactSwipePopping = canPop
	case ui.TouchMoved, ui.TouchStationary:
		if w.NavA.CompactTouchStartAt.IsZero() {
			w.NavA.CompactTouchStartAt = c.Now()
		}
		if canPop || w.NavB.CompactSwipePopping {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
			return
		}
		if w.NavA.CompactDrawerDragMode == CompactDrawerDragOpen || (dx > 8 && dx > 1.5*absDY) {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragOpen
			w.NavA.CompactDrawerDragProgress = max(0, min(1, dx/drawerW))
		}
	case ui.TouchEnded:
		vel := kit.SwipeVelocityX(c, touch, w.NavA.CompactTouchStartAt)
		w.NavA.CompactTouchStartAt = time.Time{}
		wasDragging := w.NavA.CompactDrawerDragMode == CompactDrawerDragOpen
		wasPopping := w.NavB.CompactSwipePopping
		w.NavB.CompactSwipePopping = false
		w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		fastFlick := dx >= 28 && vel >= kit.CompactSwipeVelocityMin && dx > 1.5*absDY
		if canPop || wasPopping {
			if (dx >= kit.CompactSidebarTravel || fastFlick) && dx > 1.5*absDY {
				w.PopToPrimaryPane()
				c.Invalidate()
			}
			return
		}
		if kit.CompactSidebarSwipe(touch) || fastFlick || (wasDragging && (dx >= kit.CompactSidebarTravel || w.NavA.CompactDrawerDragProgress >= 0.35)) {
			w.NavA.CompactSidebarOpen = true
		}
		c.Invalidate()
	case ui.TouchCanceled:
		w.NavA.CompactTouchStartAt = time.Time{}
		w.NavB.CompactSwipePopping = false
		w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		c.Invalidate()
	}
}

func (w *Controller) handleCompactSidebarTouchClose(c *ui.Context, touches []ui.Touch, drawerW float32) {
	if len(touches) != 1 {
		if w.NavA.CompactDrawerDragMode == CompactDrawerDragClose {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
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
		w.NavA.CompactTouchStartAt = c.Now()
	case ui.TouchMoved, ui.TouchStationary:
		if w.NavA.CompactTouchStartAt.IsZero() {
			w.NavA.CompactTouchStartAt = c.Now()
		}
		if w.NavA.CompactDrawerDragMode == CompactDrawerDragClose || (-dx > 12 && -dx > 1.5*absDY) {
			w.NavA.CompactDrawerDragMode = CompactDrawerDragClose
			w.NavA.CompactDrawerDragProgress = max(0, min(1, 1+dx/drawerW))
		}
	case ui.TouchEnded:
		vel := kit.SwipeVelocityX(c, touch, w.NavA.CompactTouchStartAt)
		w.NavA.CompactTouchStartAt = time.Time{}
		wasDragging := w.NavA.CompactDrawerDragMode == CompactDrawerDragClose
		w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		fastFlick := -dx >= 28 && -vel >= kit.CompactSwipeVelocityMin && -dx > 1.5*absDY
		if (-dx >= kit.CompactSidebarTravel && -dx > 1.5*absDY) || fastFlick || (wasDragging && (-dx >= kit.CompactSidebarTravel || w.NavA.CompactDrawerDragProgress <= 0.65)) {
			w.NavA.CompactSidebarOpen = false
			w.host.MarkVisibleActiveSessionRead()
		}
		c.Invalidate()
	case ui.TouchCanceled:
		w.NavA.CompactTouchStartAt = time.Time{}
		w.NavA.CompactDrawerDragMode = CompactDrawerDragIdle
		c.Invalidate()
	}
}

func (w *Controller) IsCompactSidebarTrackpadSwipe(ev ui.InputEvent) bool {
	if w.NavB.TouchInputActive || !w.IsDesktopPlatform() {
		return false
	}
	f := w.host.InterfacePrefs()
	swipeDX := TrackpadSwipeDX(ev)
	if !w.NavA.CompactWorkspace || w.NavA.CompactSidebarOpen || !f.Trackpad || f.Gesture == "Off" ||
		ev.Kind != ui.InputScroll || !ev.Precise || ev.Momentum || ev.Mods != 0 ||
		-swipeDX <= 1.5*max(ev.DY, -ev.DY) {
		return false
	}
	return (ev.X >= 0 && ev.X <= kit.CompactSidebarEdge) || !w.host.CanNavigateHistory(-1)
}

func (w *Controller) isCompactSidebarTrackpadClose(ev ui.InputEvent) bool {
	if w.NavB.TouchInputActive || !w.IsDesktopPlatform() {
		return false
	}
	f := w.host.InterfacePrefs()
	swipeDX := TrackpadSwipeDX(ev)
	return w.NavA.CompactWorkspace && w.NavA.CompactSidebarOpen && f.Trackpad && f.Gesture != "Off" &&
		ev.Kind == ui.InputScroll && ev.Precise && !ev.Momentum && ev.Mods == 0 &&
		swipeDX > 1.5*max(ev.DY, -ev.DY)
}

func (w *Controller) BlurFocusedInputs(c *ui.Context) {
	if w == nil {
		return
	}
	w.host.BlurChatInputs(c)
	w.host.TerminalBlurAllViews(c)
	if c != nil {
		c.Invalidate()
	}
}

func (w *Controller) HandleCompactSidebarTrackpadSwipe(ev ui.InputEvent) bool {
	if !w.IsCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	gestX, lastGestTime, gestIgnored := w.host.GestureTrackpadState()
	if ev.Time.Sub(lastGestTime) > 300*time.Millisecond {
		gestX = 0
	}
	lastGestTime = ev.Time
	gestX += TrackpadSwipeDX(ev)
	if gestX <= -kit.CompactSidebarTravel {
		gestX = 0
		w.NavA.CompactSidebarOpen = true
	}
	w.host.SetGestureTrackpadState(gestX, lastGestTime, gestIgnored)
	return true
}

func (w *Controller) HandleCompactSidebarTrackpadSwipeWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if !w.IsCompactSidebarTrackpadSwipe(ev) {
		return false
	}
	if c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		return false
	}
	if w.HandleCompactSidebarTrackpadSwipe(ev) {
		if c != nil {
			c.Invalidate()
		}
		return true
	}
	return false
}

func (w *Controller) HandleCompactSidebarTrackpadCloseWithContext(c *ui.Context, ev ui.InputEvent) bool {
	if !w.isCompactSidebarTrackpadClose(ev) {
		return false
	}
	if c != nil && c.CanScrollUnderPointer(ev.DX, 0) {
		return false
	}
	gestX, lastGestTime, gestIgnored := w.host.GestureTrackpadState()
	if ev.Time.Sub(lastGestTime) > 300*time.Millisecond {
		gestX = 0
	}
	lastGestTime = ev.Time
	gestX += TrackpadSwipeDX(ev)
	if gestX >= kit.CompactSidebarTravel {
		gestX = 0
		w.NavA.CompactSidebarOpen = false
		w.host.MarkVisibleActiveSessionRead()
		if c != nil {
			c.Invalidate()
		}
	}
	w.host.SetGestureTrackpadState(gestX, lastGestTime, gestIgnored)
	return true
}

func (w *Controller) CompactSidebarToggle(c *ui.Context, p kit.Palette, closeDrawer bool) ui.Element {
	tx := w.host.Tx(c)
	key, label := "sidebar-toggle", tx.ShowSidebar()
	if closeDrawer {
		key = "compact-sidebar-close"
	}
	// The label describes the action. In a wide window the sidebar is opened
	// until the user collapses it, so the toggle reads "hide" while visible.
	if closeDrawer || (!w.NavA.CompactWorkspace && !w.host.Collapsed()) {
		label = tx.HideSidebar()
	}
	size := w.TouchControlSize(c, 28)
	btn := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).
		Radius(8).Center().Label(label).Tooltip(label)
	color := p.Muted
	if btn.Pressed() {
		btn.Background(p.Pressed)
		color = p.Text
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
		color = p.Text
	}
	kit.ApplyTouchPressScale(c, btn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	btn.Children(func() { kit.SidebarIcon.StandardView(c, color) })
	btn.OnClick(func() {
		if w.NavA.CompactWorkspace && !w.NavA.CompactSidebarOpen {
			w.BlurFocusedInputs(c)
		}
		w.TouchHapticSelection(c)
		w.ToggleSidebar()
	})
	return btn
}

func (w *Controller) CompactSidebarTogglePane() string {
	if w.host.InterfacePrefs().HeaderBehavior != "Always show" {
		return ""
	}
	wl := w.EnsureLayout()
	if win := wl.ActiveWindow(); win != nil {
		for _, layer := range win.Layers {
			if layer.Kind != kit.LayerKindTiled || layer.Layout == nil {
				continue
			}
			targetID := layer.Layout.BlockID
			if targetID == "" {
				var tiledIDs []string
				kit.CollectLeafBlockIDs(layer.Layout, &tiledIDs)
				if win.ZoomedBlockID != "" {
					for _, id := range tiledIDs {
						if id == win.ZoomedBlockID {
							targetID = id
							break
						}
					}
				} else if w.NavA.PhoneWorkspace && len(tiledIDs) > 0 {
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
			if sess, ok := w.host.FindSession(blk.SessionID); ok && sess.IsHiddenChild() {
				return ""
			}
			return blk.ID
		}
	}
	return ""
}

func (w *Controller) PhonePrimaryBlockID(win *kit.WorkspaceWindow, layer *kit.WindowLayer) string {
	if win == nil || layer == nil || layer.Layout == nil {
		return ""
	}
	var tiledIDs []string
	kit.CollectLeafBlockIDs(layer.Layout, &tiledIDs)
	if len(tiledIDs) == 0 {
		return ""
	}
	if chat := w.host.PrimaryChatBlockInWindow(win); chat != nil {
		for _, id := range tiledIDs {
			if id == chat.ID {
				return chat.ID
			}
		}
	}
	return tiledIDs[0]
}

func (w *Controller) IsSlideOverInspectorOpen(win *kit.WorkspaceWindow) bool {
	if w == nil || win == nil || !w.host.Viewport().SlideOverInspector {
		return false
	}
	return !w.NavB.CompactInspectorDismissed[win.ID]
}

func (w *Controller) SetSlideOverInspectorOpen(win *kit.WorkspaceWindow, open bool) {
	if w == nil || win == nil {
		return
	}
	if w.NavB.CompactInspectorDismissed == nil {
		w.NavB.CompactInspectorDismissed = make(map[string]bool)
	}
	if open {
		delete(w.NavB.CompactInspectorDismissed, win.ID)
	} else {
		w.NavB.CompactInspectorDismissed[win.ID] = true
	}
}

func (w *Controller) renderPhoneSessionListBack(c *ui.Context, p kit.Palette, blockID string) {
	tx := w.host.Tx(c)
	backSize := w.TouchControlSize(c, 28)
	backBtn := ui.ButtonBase(c.Key("phone-session-list-back-"+blockID)).
		Size(backSize, backSize).Shrink(0).Radius(10).Center().
		Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Text.Alpha(0.84)
	if backBtn.Pressed() {
		backBtn.Background(p.Pressed)
		backCol = p.Text
	} else if kit.TouchHover(c, backBtn) {
		backBtn.Background(p.Hover)
		backCol = p.Text
	}
	kit.ApplyTouchPressScale(c, backBtn, 0.92, kit.MotionDisabled(w.host.Motion(), c))
	backBtn.Children(func() { kit.NavBackIcon.StandardView(c, backCol) })
	backBtn.OnClick(func() {
		w.TouchHapticLight(c)
		w.NavA.PhoneRootSkipAnim = false
		w.ReturnToPhoneSessionList(c)
	})
}
