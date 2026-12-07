package workspace

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"time"
)

func (w *Controller) TouchHapticSelection(c *ui.Context) {
	if w != nil && w.host.RuntimeReady() && w.hasTouchInput(c) {
		mygo.Haptics.Selection()
	}
}

func (w *Controller) TouchHapticLight(c *ui.Context) {
	if w != nil && w.host.RuntimeReady() && w.hasTouchInput(c) {
		mygo.Haptics.Light()
	}
}

func (w *Controller) TouchHapticMedium(c *ui.Context) {
	if w != nil && w.host.RuntimeReady() && w.hasTouchInput(c) {
		mygo.Haptics.Medium()
	}
}

func (w *Controller) TouchHapticSuccess(c *ui.Context) {
	if w != nil && w.host.RuntimeReady() && w.hasTouchInput(c) {
		mygo.Haptics.Success()
	}
}

func (w *Controller) TouchHapticWarning(c *ui.Context) {
	if w != nil && w.host.RuntimeReady() && w.hasTouchInput(c) {
		mygo.Haptics.Warning()
	}
}

func (w *Controller) GestureDragAnim(c *ui.Context) ui.Animation {
	if kit.MotionDisabled(w.host.Motion(), c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionDragSettleAnimForMode(kit.MotionMode(w.host.Motion()))
}

func (w *Controller) GestureSheetAnim(c *ui.Context) ui.Animation {
	if kit.MotionDisabled(w.host.Motion(), c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionSheetAnimForMode(kit.MotionMode(w.host.Motion()))
}

func (w *Controller) GestureNavAnim(c *ui.Context) ui.Animation {
	if kit.MotionDisabled(w.host.Motion(), c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionNavPushAnimForMode(kit.MotionMode(w.host.Motion()))
}

type adaptiveDialogDragState struct {
	offset     ui.Point
	prevOpen   bool
	lastPanelH float32
}

// bindAdaptiveSheetGesture attaches spring slide-up entrance, 1:1 downward
// velocity-preserving drag-to-dismiss, top rubber-banding, proportional scrim
// fading, haptic feedback, and a dynamic top grabber pill to compact
// bottom-sheet dialogs. It returns true when the sheet dismissed this frame so
// callers can return before building panel children.
func (w *Controller) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, args kit.AdaptiveSheetGestureOpts) bool {
	key, sheet, open, onDismiss, baseAlpha, borderColor :=
		args.Key, args.Sheet, args.Open, args.OnDismiss, args.BaseAlpha, args.BorderColor
	st := ui.Local(c.Root(), kit.AdaptiveSheetDragKey{Key: "dlg:" + key}, func() adaptiveDialogDragState {
		return adaptiveDialogDragState{}
	})
	trackUnderlay := args.TrackUnderlay || kit.IsPhoneWorkspace(c)
	isOpen := open == nil || *open
	if !sheet || !isOpen {
		if trackUnderlay {
			kit.ClearPhoneModalUnderlayProgress(c, "dlg:"+key)
		}
		st.offset = ui.Point{}
		st.prevOpen = false
		return false
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c) || c.Instant() || !w.UseTouchUI(c)
	_, winH := c.Size()
	if h := panel.LayoutBounds().H; h > 80 {
		st.lastPanelH = h
	}
	panelH := st.lastPanelH
	if panelH < 160 {
		panelH = min(max(float32(220), winH*0.52), 380)
	}
	dismissTargetY := max(kit.GestureSheetDismissDist*1.4, panelH)

	panelMounted := ui.Local(panel, "sheet-panel-mounted", func() bool { return false })
	if !*panelMounted {
		*panelMounted = true
		st.prevOpen = false
	}
	if !st.prevOpen {
		st.offset = ui.Point{}
		st.prevOpen = true
		if !disableMotion {
			panel.Jump("sheet-enter-y", min(panelH, 320))
		} else {
			panel.Jump("sheet-enter-y", 0)
		}
	}
	var enterY float32
	if disableMotion {
		enterY = panel.Jump("sheet-enter-y", 0)
	} else {
		enterY = panel.AnimateTo("sheet-enter-y", 0, w.GestureSheetAnim(c))
	}
	if enterY > 0.5 {
		panel.Translate(0, enterY)
	}

	dragHdrH := args.DragHeaderHeight
	if dragHdrH == 0 {
		dragHdrH = 56
	}
	var startBounds *ui.Rect
	if dragHdrH > 0 {
		b := ui.Rect{X: 0, Y: 0, W: 10000, H: dragHdrH}
		startBounds = &b
	}
	dragOpts := ui.DraggableOptions{
		Axis:        ui.Vertical,
		Bounds:      &ui.Rect{Y: -20, H: dismissTargetY + 20},
		StartBounds: startBounds,
		Snap: func(pt ui.Point) ui.Point {
			if pt.Y >= kit.GestureSheetDismissDist*0.5 {
				return ui.Point{Y: dismissTargetY}
			}
			return ui.Point{}
		},
		Animation: w.GestureSheetAnim(c),
	}
	panel.Draggable(&st.offset, dragOpts)

	dragging := panel.Dragging()
	var shown ui.Point
	if dragging || panel.Transitioning() || st.offset.Y != 0 {
		shown = panel.DragOffset()
	}
	dismissReady := !dragging && st.offset.Y >= dismissTargetY*0.5 &&
		(disableMotion || !panel.Transitioning() || shown.Y >= dismissTargetY*0.86)
	if dismissReady {
		if trackUnderlay {
			kit.ClearPhoneModalUnderlayProgress(c, "dlg:"+key)
		}
		st.offset = ui.Point{}
		st.prevOpen = false
		backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
		panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
		w.TouchHapticLight(c)
		if onDismiss != nil {
			onDismiss()
		} else if open != nil {
			*open = false
		}
		c.Invalidate()
		return true
	}

	enterFrac := float32(1)
	if enterY > 0.5 {
		enterFrac = max(0, min(1, 1-enterY/max(float32(1), min(panelH, 320))))
	}
	dragFrac := max(float32(0), min(float32(1), shown.Y/max(float32(1), dismissTargetY)))
	if trackUnderlay {
		kit.SetPhoneOverlayUnderlayProgress(c, "dlg:"+key, max(float32(0), min(float32(1), enterFrac*(1-dragFrac))))
	}
	backdrop.Background(ui.RGBA(0, 0, 0, baseAlpha*enterFrac*(1-dragFrac)))
	kit.DrawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderColor)

	grabW := float32(36)
	grabCol := borderColor.Alpha(0.85)
	if dragging {
		grabW = 44
		grabCol = c.Theme().Text.Alpha(0.42)
	}
	if !disableMotion && (dragging || !panel.Settled("sheet-grab-w")) {
		grabW = panel.AnimateTo("sheet-grab-w", grabW, ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut})
	}
	panel.Children(func() {
		ui.Row(c.Key(key + "-sheet-grabber")).Absolute().Top(8).Left(0).Right(0).Height(6).
			Center().IgnoreInput(true).Children(func() {
			ui.Box(c).Size(grabW, 4.5).Radius(2.25).Background(grabCol)
		})
	})
	return false
}

func (w *Controller) IsMediaScrubberPreview(blk *kit.UIBlock) bool {
	if w == nil {
		return false
	}
	if blk = w.ActiveRightPanelSubBlock(blk); blk == nil || blk.Kind != kit.BlockKindFilePreview {
		return false
	}
	return w.host.IsMediaScrubberPreview(blk.ID)
}

