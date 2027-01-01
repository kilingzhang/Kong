package workspace

import (
	"math"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func (w *Controller) IsDesktopPlatform() bool {
	if w != nil && w.NavB.PlatformDesktopOverride != nil {
		return *w.NavB.PlatformDesktopOverride
	}
	return kit.PlatformDesktop
}

// UsesPhoneSessionRoot selects the same full-page session navigation on phones
// and phone-width desktop windows. It says nothing about OS capabilities.
func (w *Controller) UsesPhoneSessionRoot() bool {
	return w != nil && w.host.Viewport().PhoneLayout
}

// CanPopPhoneRoot reports whether a back gesture on the thread page leaves it
// for the screen that led there or the session list: the phone root is open, nothing overlays it, and no
// secondary pane is there to leave first.
func (w *Controller) CanPopPhoneRoot() bool {
	return w != nil && w.UsesPhoneSessionRoot() && !w.NavA.PhoneOnSessionList &&
		!w.CanPopCompactPane() && w.PhoneShell.ActiveModal == kit.PhoneModalNone &&
		!w.host.OverlaysBlockingNavigation()
}

// EnterPhoneThreadView navigates from the standalone mobile Session List page into
// the active thread/workspace screen.
func (w *Controller) EnterPhoneThreadView() {
	if w == nil {
		return
	}
	if w.NavA.PhoneOnSessionList {
		w.PhoneShell.Way = nil
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		if w.PhoneShell.Tab == kit.PhoneTabUsage {
			w.host.MobileDeactivateUsageTab()
		}
	}
	w.NavA.CompactSidebarOpen = false
	w.NavA.PhoneOnSessionList = false
}

// ReturnToPhoneSessionList goes from what the phone shows back to its home.
func (w *Controller) ReturnToPhoneSessionList() {
	if w == nil {
		return
	}
	w.NavA.CompactSidebarOpen = false
	w.NavA.PhoneOnSessionList = true
	w.PhoneShell.Way = nil
	w.PhoneShell.ActiveModal = kit.PhoneModalNone
	if w.PhoneShell.Tab == kit.PhoneTabUsage {
		w.host.MobileActivateUsageTab()
	}
	w.host.InvalidateAllWindows()
}

// phoneTabOfSide returns the tab of the phone's home with the list of the side
// the user is on.
func (w *Controller) phoneTabOfSide() kit.PhoneRootTab {
	switch w.EnsureLayout().Side() {
	case kit.WindowKindBots:
		return kit.PhoneTabBots
	case kit.WindowKindTasks, kit.WindowKindWorkflows:
		return kit.PhoneTabTasks
	}
	return kit.PhoneTabSessions
}

// FollowViewport keeps up with the window: its size, what of it is safe to draw
// on, and what points at it. The view of the window calls it above kit.InLook.
func (w *Controller) FollowViewport() {
	c := ui.Current()
	type window struct {
		size         ui.Size
		safe         ui.Insets
		bar          ui.TitleBar
		touch, still bool
	}
	live.Sync(func() { w.UpdateViewportProfile() })
	ui.Watch(func() window {
		prefs := c.Preferences()
		return window{c.Size().Get(), c.SafeArea().Get(), c.TitleBar().Get(), kit.HasTouchPointer(), prefs.ReduceMotion}
	}, func(_, _ window) { live.Changed() })
}

// UseLook tells the window whether it has the controls of a phone, its material,
// and whether a finger was on it last. It belongs in what kit.InLook sets.
func (w *Controller) UseLook() {
	kit.SetWorkspacePresentation(w.host.Viewport().PhoneLayout, w.IsDesktopPlatform(), w.host.Material() == 0)
	kit.SetTouchInput(w.NavB.TouchInputActive)
}

func (w *Controller) UpdateViewportProfile() kit.ViewportProfile {
	c := ui.Current()
	size, safe := c.Size().Peek(), c.SafeArea().Peek()
	hwBottom := safe.Bottom
	keyboard := safe.Bottom >= kit.KeyboardIMEThreshold
	if keyboard {
		hwBottom = w.NavB.HwSafeBottom
	} else {
		w.NavB.HwSafeBottom = safe.Bottom
	}
	usableW := max(float32(0), size.Width-safe.Left-safe.Right)
	usableH := max(float32(0), size.Height-safe.Top-hwBottom)

	wClass := kit.ViewportWidthExpanded
	switch {
	case usableW <= 0:
	case usableW < kit.PhoneWorkspaceWidth:
		wClass = kit.ViewportWidthCompact
	case usableW < kit.CompactTouchWorkspaceWidth:
		wClass = kit.ViewportWidthMedium
	}
	hClass := kit.ViewportHeightRegular
	if usableH > 0 && usableH < kit.ShortViewportHeight {
		hClass = kit.ViewportHeightShort
	}

	desktop := w.IsDesktopPlatform()
	// What points at the window counts here, never the phone controls it has now.
	// Leaving phone width with a mouse must immediately restore the desktop breakpoints.
	compactShell := usableW > 0 && usableW < kit.CompactWorkspaceWidth
	if !desktop || w.hasTouchInput() {
		compactShell = usableW > 0 && (wClass != kit.ViewportWidthExpanded || hClass == kit.ViewportHeightShort)
	}
	singlePane := usableW > 0 && (wClass == kit.ViewportWidthCompact || hClass == kit.ViewportHeightShort)

	vp := kit.ViewportProfile{
		WindowW:            size.Width,
		WindowH:            size.Height,
		SafeTop:            safe.Top,
		SafeRight:          safe.Right,
		SafeBottom:         safe.Bottom,
		SafeLeft:           safe.Left,
		HWBottom:           hwBottom,
		IMEHeight:          max(0, safe.Bottom-hwBottom),
		KeyboardOpen:       keyboard,
		UsableW:            usableW,
		UsableH:            usableH,
		WidthClass:         wClass,
		HeightClass:        hClass,
		CompactShell:       compactShell,
		SinglePane:         singlePane,
		SlideOverInspector: !singlePane && usableW > 0 && wClass == kit.ViewportWidthMedium,
		PhoneLayout:        singlePane && (wClass == kit.ViewportWidthCompact || !desktop),
		DockedComposer:     !desktop || compactShell,
	}
	prev := w.host.Viewport()
	turned := prev.UsableW > 0 && prev.PhoneLayout != vp.PhoneLayout
	hadUsage := prev.PhoneLayout && w.showsUsageTab()
	if turned {
		// Keep the visible page when resizing: an open drawer becomes the list;
		// a visible conversation (including an unsent draft) stays on screen.
		if vp.PhoneLayout {
			if w.NavA.PhoneOnSessionList = w.NavA.CompactSidebarOpen; w.NavA.CompactSidebarOpen {
				w.PhoneShell.Tab = w.phoneTabOfSide()
				w.PhoneShell.WorkflowsPage = w.EnsureLayout().InWorkflows()
			}
		} else {
			w.NavA.CompactSidebarOpen = compactShell && w.NavA.PhoneOnSessionList
		}
	}
	if vp.PhoneLayout || !compactShell {
		w.NavA.CompactSidebarOpen = false // only a narrow window has the drawer
	}
	w.host.SetViewport(vp)
	w.NavA.PhoneWorkspace = singlePane
	w.NavA.CompactWorkspace = compactShell
	if hasUsage := vp.PhoneLayout && w.showsUsageTab(); turned && hasUsage != hadUsage {
		if hasUsage {
			w.host.MobileActivateUsageTab()
		} else {
			w.host.MobileDeactivateUsageTab()
		}
	}
	return vp
}

// showsUsageTab reports whether the phone's home is on its Usage tab.
func (w *Controller) showsUsageTab() bool {
	return w.NavA.PhoneOnSessionList && w.PhoneShell.Tab == kit.PhoneTabUsage
}

func (w *Controller) hasTouchInput() bool { return kit.HasTouchPointer() || w.NavB.TouchInputActive }

// FollowPointer has the controls of the window fit what the user last had on it, a
// finger or a mouse, where both can point at it.
func (w *Controller) FollowPointer(root ui.Element) {
	note := func(by ui.PointerType) {
		live.Quiet()
		finger := by == ui.PointerTouch
		if by == ui.PointerPen || finger == w.NavB.TouchInputActive || kit.HasTouchPointer() {
			return
		}
		// The press that tells goes to what is under it as the window stands.
		ui.Current().Post(func() { w.NavB.TouchInputActive = finger })
	}
	root.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerUp {
			note(ev.Pointer)
			return
		}
		live.Quiet()
	})
	root.OnPointerMove(func(_, _ float32) { note(ui.Current().Pointer()) })
}

// CompactDrawerWidth is the width of the drawer of a narrow window, which holds
// the column of sides and, next to it, the list of the side the user is on.
func (w *Controller) CompactDrawerWidth() float32 {
	if w.EnsureLayout().InPage() {
		return max(SideColumnWidth, w.windowButtonsWidth()) // no list beside it
	}
	vp := w.host.Viewport()
	most := float32(360)
	if !w.IsDesktopPlatform() || vp.IsMedium() || vp.IsCompactOrShort() {
		most = 300
	}
	return min(SideColumnWidth+min(max(w.host.SidebarWidth(), 280), most), max(0, vp.UsableW-48))
}

// EstimatedCanvasWidth is about what the panes have of the window.
func (w *Controller) EstimatedCanvasWidth() float32 {
	winW := ui.Current().Size().Get().Width
	if winW <= 0 {
		return 900
	}
	return min(winW, max(320, winW-w.SideWidth(winW)))
}

// tiledPanes are the panes of a window that share it, and the layer they are in.
func tiledPanes(win *kit.WorkspaceWindow) (*kit.WindowLayer, []string) {
	if win != nil {
		for _, l := range win.Layers {
			if l.Kind == kit.LayerKindTiled && l.Layout != nil {
				return l, leafIDs(l.Layout)
			}
		}
	}
	return nil, nil
}

// CanPopCompactPane reports whether a pane lies over the first one, for a back
// gesture to leave.
func (w *Controller) CanPopCompactPane() bool {
	slideOver := w.host.Viewport().SlideOverInspector
	if !w.NavA.PhoneWorkspace && !slideOver {
		return false
	}
	win := w.EnsureLayout().ActiveWindow()
	layer, ids := tiledPanes(win)
	if len(ids) <= 1 {
		return false
	}
	primary := w.PhonePrimaryBlockID(win, layer)
	if slideOver {
		return !w.NavB.CompactInspectorDismissed[win.ID]
	}
	return win.FocusedBlockID != "" && win.FocusedBlockID != primary
}

// PopToPrimaryPane goes back to the first pane from the one over it.
func (w *Controller) PopToPrimaryPane() bool {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	layer, _ := tiledPanes(win)
	primary := w.PhonePrimaryBlockID(win, layer)
	if primary == "" {
		return false
	}
	prevID := win.FocusedBlockID
	win.FocusedBlockID = primary
	if win.ZoomedBlockID != primary {
		win.ZoomedBlockID = ""
	}
	if prev := wl.Blocks[prevID]; w.UsesPhoneSessionRoot() && prevID != primary && prev != nil && prev.Kind == kit.BlockKindRightPanel {
		// An empty one closes once it has slid away.
		w.PhoneShell.leftPanel = prevID
	}
	if w.host.Viewport().SlideOverInspector {
		w.SetSlideOverInspectorOpen(win, false)
	}
	w.host.SyncAgentAttachments()
	w.host.RecordWorkspaceNav()
	return true
}

// BlurFocusedInputs puts the keyboard away.
func (w *Controller) BlurFocusedInputs() {
	w.host.BlurChatInputs()
	w.host.TerminalBlurAllViews()
}

// trackpadSwipe is what two fingers on a trackpad have moved sideways so far.
type trackpadSwipe struct {
	x  float32
	at time.Time
	// ignored is set for the rest of a movement that scrolls something.
	ignored bool
}

// TrackpadSwipeDX is how far the fingers on a trackpad moved, negative to the
// right and positive to the left, whichever way the system scrolls.
func TrackpadSwipeDX(ev ui.ScrollEvent) float32 {
	if ev.Traditional {
		return -ev.DX
	}
	return ev.DX
}

// swipes adds ev to what the fingers have moved, and tells how far that is. It is
// not a swipe that goes up or down, or that scrolls what is under the pointer:
// wide code, a diff, or a table keeps it, also at its end.
func (g *trackpadSwipe) swipes(ev ui.ScrollEvent) (x float32, ok bool) {
	c := ui.Current()
	if !ev.Precise || ev.Momentum || ev.Mods&ui.Alt != 0 {
		return 0, false
	}
	now := c.Now()
	switch {
	case ev.Phase == ui.ScrollEnded || ev.Phase == ui.ScrollCanceled:
		*g = trackpadSwipe{}
		return 0, false
	case ev.Phase == ui.ScrollBegan || now.Sub(g.at) > 300*time.Millisecond:
		*g = trackpadSwipe{}
	}
	g.at = now
	if g.ignored || math.Abs(float64(ev.DX)) <= math.Abs(float64(ev.DY))*1.5 {
		return 0, false
	}
	if c.CanScrollUnderPointer(ev.DX, 0) {
		g.x, g.ignored = 0, ev.Phase != ui.ScrollNoPhase
		return 0, false
	}
	g.x += TrackpadSwipeDX(ev)
	return g.x, true
}

// swipeSidebar folds the list away and brings it back with two fingers on a
// trackpad. In a narrow window they open the drawer, from its edge, or from
// anywhere while there is no page to go back to.
func (w *Controller) swipeSidebar(ev ui.ScrollEvent) bool {
	live.Quiet()
	compact := w.NavA.CompactWorkspace
	if w.NavB.TouchInputActive || !w.IsDesktopPlatform() || compact && !w.opensDrawer(ev) {
		return false
	}
	x, ok := w.NavB.swipe.swipes(ev)
	if !ok {
		return false
	}
	toggle := x > 80 && !w.host.Collapsed() || x < -80 && w.host.Collapsed()
	if compact {
		toggle = x <= -kit.CompactSidebarTravel
	}
	if toggle || x > 80 || x < -80 {
		w.NavB.swipe.x = 0
	}
	if toggle {
		w.ToggleSidebar()
		live.Changed()
	}
	return true
}

// SwipesSidebar reports whether two fingers that move over the panes like ev
// bring the sidebar back, which then no pane takes.
func (w *Controller) SwipesSidebar(ev ui.ScrollEvent) bool {
	switch {
	case w.UsesPhoneSessionRoot():
		return false
	case w.NavA.CompactWorkspace:
		return w.opensDrawer(ev)
	}
	return w.host.Collapsed() && ev.X < 48 && !w.EnsureLayout().InPage() && TrackpadSwipeDX(ev) < 0
}

// opensDrawer reports whether two fingers that move like ev may open the drawer.
func (w *Controller) opensDrawer(ev ui.ScrollEvent) bool {
	return !w.NavA.CompactSidebarOpen && ev.Mods == 0 && (TrackpadSwipeDX(ev) < 0 || ev.DX == 0) &&
		(ev.X >= 0 && ev.X <= kit.CompactSidebarEdge || !w.host.CanNavigateHistory(-1))
}

// swipeDrawerShut closes the drawer with two fingers on a trackpad.
func (w *Controller) swipeDrawerShut(ev ui.ScrollEvent) bool {
	live.Quiet()
	if w.NavB.TouchInputActive || !w.IsDesktopPlatform() || ev.Mods != 0 || !w.NavA.CompactSidebarOpen {
		return false
	}
	x, ok := w.NavB.swipe.swipes(ev)
	if ok && x >= kit.CompactSidebarTravel {
		w.NavB.swipe.x = 0
		w.closeDrawer()
		live.Changed()
	}
	return ok
}

// renderSidebarToggle draws the button that opens the sidebar, or the one in the
// drawer that closes it.
func (d *pen) renderSidebarToggle(closes bool) ui.Element {
	key := "sidebar-toggle"
	if closes {
		key = "compact-sidebar-close"
	}
	// The label describes the action. In a wide window the sidebar is open until
	// the user folds it away, so the button says "hide" while it shows.
	label := live.Of(func() string {
		if closes || !d.NavA.CompactWorkspace && !d.host.Collapsed() {
			return d.tx.HideSidebar()
		}
		return d.tx.ShowSidebar()
	})
	return d.barButton(key, "", kit.SidebarIcon, kit.WorkspaceControlSize(28), d.p.Muted).Label(label).Tooltip(label).OnClick(func() {
		if d.NavA.CompactWorkspace && !d.NavA.CompactSidebarOpen {
			d.BlurFocusedInputs()
		}
		kit.PlayTouchHapticSelection()
		d.ToggleSidebar()
	})
}

// renderPaneBack draws the button that goes back from the pane blockID to the
// first one.
func (d *pen) renderPaneBack(blockID string) {
	radius, tone := float32(8), d.p.Muted
	if d.UsesPhoneSessionRoot() {
		radius, tone = 10, d.p.Text.Alpha(0.86)
	}
	d.backButton("phone-pane-back-"+blockID, radius, tone, func() { d.PopToPrimaryPane() })
}

// renderSessionListBack draws the button that goes back from what a phone shows.
func (d *pen) renderSessionListBack(blockID string) {
	d.backButton("phone-session-list-back-"+blockID, 10, d.p.Text.Alpha(0.84), d.PopPhoneScreen)
}

func (d *pen) backButton(key string, radius float32, tone s.Color, back func()) {
	size := kit.WorkspaceControlSize(28)
	btn := ui.ButtonBase().Key(key).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(radius), s.TextColor(tone),
		kit.Hovered(s.Background(d.p.Hover), s.TextColor(d.p.Text)), s.Pressed(s.Background(d.p.Pressed), s.TextColor(d.p.Text))).
		Label(d.tx.NavBack()).Tooltip(d.tx.NavBack())
	kit.ApplyTouchPressScale(btn, 0.92, d.still)
	btn.Children(func() { kit.NavBackIcon.StandardView(s.Color{}) })
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticLight()
		d.BlurFocusedInputs()
		back()
	})
}

// togglePane is the pane whose header has the button that opens the drawer of a
// narrow window, "" for none.
func (w *Controller) togglePane() string {
	if !w.NavA.CompactWorkspace {
		return ""
	}
	return w.CompactSidebarTogglePane()
}

func (w *Controller) CompactSidebarTogglePane() string {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	layer, ids := tiledPanes(win)
	if layer == nil {
		return ""
	}
	id := layer.Layout.BlockID
	switch {
	case id != "":
	case win.ZoomedBlockID != "":
		if slices.Contains(ids, win.ZoomedBlockID) {
			id = win.ZoomedBlockID
		}
	case w.NavA.PhoneWorkspace && len(ids) > 0:
		if id = ids[0]; slices.Contains(ids, win.FocusedBlockID) {
			id = win.FocusedBlockID
		}
	case w.host.Viewport().SlideOverInspector:
		// The others slide over the first.
		id = w.PhonePrimaryBlockID(win, layer)
	}
	if blk := wl.Blocks[id]; blk != nil && !w.IsCompanionBlock(blk) {
		return id
	}
	return ""
}

// PhonePrimaryBlockID is the pane of a layer that the others belong to: its chat,
// else the first one.
func (w *Controller) PhonePrimaryBlockID(win *kit.WorkspaceWindow, layer *kit.WindowLayer) string {
	if win == nil || layer == nil || layer.Layout == nil {
		return ""
	}
	ids := leafIDs(layer.Layout)
	if len(ids) == 0 {
		return ""
	}
	if chat := w.host.PrimaryChatBlockInWindow(win); chat != nil && slices.Contains(ids, chat.ID) {
		return chat.ID
	}
	return ids[0]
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
