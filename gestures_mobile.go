package main

import (
	"context"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

const (
	gestureSheetDismissDist     = float32(110)
	gestureSheetExpandThreshold = float32(44)
	gestureHeaderSwipeStep      = float32(44)
	gestureSettingsEdgeWidth    = float32(28)
)

func playTouchHapticSelection(c *ui.Context) {
	if !platformDesktop && c != nil && usesTouchControls(c) {
		mygo.Haptics.Selection()
	}
}

func playTouchHapticLight(c *ui.Context) {
	if !platformDesktop && c != nil && usesTouchControls(c) {
		mygo.Haptics.Light()
	}
}

func playTouchHapticMedium(c *ui.Context) {
	if !platformDesktop && c != nil && usesTouchControls(c) {
		mygo.Haptics.Medium()
	}
}

func playTouchHapticSuccess(c *ui.Context) {
	if !platformDesktop && c != nil && usesTouchControls(c) {
		mygo.Haptics.Success()
	}
}

func playTouchHapticWarning(c *ui.Context) {
	if !platformDesktop && c != nil && usesTouchControls(c) {
		mygo.Haptics.Warning()
	}
}

func (a *app) touchHapticSelection(c *ui.Context) {
	if a != nil && a.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Selection()
	}
}

func (a *app) touchHapticLight(c *ui.Context) {
	if a != nil && a.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Light()
	}
}

func (a *app) touchHapticMedium(c *ui.Context) {
	if a != nil && a.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Medium()
	}
}

func (a *app) touchHapticSuccess(c *ui.Context) {
	if a != nil && a.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Success()
	}
}

func (a *app) touchHapticWarning(c *ui.Context) {
	if a != nil && a.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Warning()
	}
}

func (a *app) gestureDragAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return ui.Animation{Duration: time.Millisecond}
	}
	switch motionMode(a.motion) {
	case motionSnappy:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  210 * time.Millisecond,
			Bounce:    0.02,
			Precision: 0.25,
		}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  255 * time.Millisecond,
			Bounce:    0.12,
			Precision: 0.25,
		}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  270 * time.Millisecond,
			Bounce:    0.04,
			Precision: 0.25,
		}}
	}
}

func (a *app) gestureSheetAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return ui.Animation{Duration: time.Millisecond}
	}
	switch motionMode(a.motion) {
	case motionSnappy:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  240 * time.Millisecond,
			Bounce:    0.02,
			Precision: 0.25,
		}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  280 * time.Millisecond,
			Bounce:    0.12,
			Precision: 0.25,
		}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  300 * time.Millisecond,
			Bounce:    0.04,
			Precision: 0.25,
		}}
	}
}

func (a *app) gestureNavAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return ui.Animation{Duration: time.Millisecond}
	}
	switch motionMode(a.motion) {
	case motionSnappy:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  235 * time.Millisecond,
			Bounce:    0.0,
			Precision: 0.25,
		}}
	case motionOverdrive:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  275 * time.Millisecond,
			Bounce:    0.06,
			Precision: 0.25,
		}}
	default:
		return ui.Animation{Spring: ui.SpringOptions{
			Duration:  305 * time.Millisecond,
			Bounce:    0.0,
			Precision: 0.25,
		}}
	}
}

func mobileSheetAnim(c *ui.Context) ui.Animation {
	if c == nil || c.Preferences().ReduceMotion || c.Instant() {
		return ui.Animation{Duration: time.Millisecond}
	}
	return ui.Animation{Spring: ui.SpringOptions{
		Duration:  290 * time.Millisecond,
		Bounce:    0.04,
		Precision: 0.25,
	}}
}

// touchHover reports hover only on non-touch pointers so mobile taps never
// leave sticky hover highlights behind.
func touchHover(c *ui.Context, el ui.Element) bool {
	if c != nil && usesTouchControls(c) {
		return false
	}
	return el.Hovered()
}

type touchPressActiveKey struct{}

// applyTouchPressScale gives pressable mobile controls tactile spring
// compression on pointer-down and a crisp damped recovery on release, settling
// to zero transform overhead and zero idle frames or animation channel lookups
// at rest.
func applyTouchPressScale(c *ui.Context, el ui.Element, pressedScale float32, disableMotion bool) {
	if c == nil || !usesTouchControls(c) || disableMotion || c.Instant() {
		return
	}
	pressed := el.Pressed()
	active := ui.Local(c.Root(), touchPressActiveKey{}, func() map[uint64]struct{} {
		return nil
	})
	id := el.ID()
	if !pressed {
		if len(*active) == 0 {
			return
		}
		if _, ok := (*active)[id]; !ok {
			return
		}
	}
	if pressedScale <= 0 || pressedScale >= 1 {
		pressedScale = 0.96
	}
	target := float32(1)
	anim := ui.Animation{Spring: ui.SpringOptions{
		Duration:  210 * time.Millisecond,
		Bounce:    0.10,
		Precision: 0.002,
	}}
	if pressed {
		if *active == nil {
			*active = make(map[uint64]struct{}, 4)
		}
		(*active)[id] = struct{}{}
		target = pressedScale
		anim = ui.Animation{Duration: 85 * time.Millisecond, Ease: pixelEaseOut}
	}
	sc := el.AnimateTo("touch-press-scale", target, anim)
	if sc < 0.9995 {
		el.Scale(sc, sc)
	} else if !pressed {
		delete(*active, id)
	}
}

// applyHorizontalScrollFadeMask is intentionally a no-op: MaskLinearGradient
// on scroll containers forces CPU software ClipMask rasterization on every
// nested rounded control across both mobile and desktop frames.
func applyHorizontalScrollFadeMask(_ ui.Element, _ *ui.ScrollState) {}

// drawSheetCrystalRim paints a corner-following rounded top border plus a subtle
// top-edge specular hairline along a mobile bottom sheet's 20pt rounded crown,
// avoiding the straight-edge corner bleed produced by single-side BorderWidth.
func drawSheetCrystalRim(panel ui.Element, dark bool, highContrast bool, borderCol ui.Color) {
	panel.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if r.W < 40 {
			return
		}
		if borderCol.A > 0 {
			pt.Clip(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 24}, 0, func() {
				pt.Stroke(ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: r.W - 1, H: r.H + 24}, borderCol, 20, 1)
			})
		}
		if highContrast {
			return
		}
		rimA := float32(0.75)
		if dark {
			rimA = 0.14
		}
		pt.Fill(ui.Rect{X: r.X + 20, Y: r.Y + 1.0, W: max(0, r.W-40), H: 0.85}, ui.RGBA(255, 255, 255, rimA), 0.425)
	})
}

type adaptiveDialogDragState struct {
	offset      ui.Point
	prevOpen    bool
	enterPrimed bool
	lastPanelH  float32
}

// bindAdaptiveSheetGesture attaches spring slide-up entrance, 1:1 downward
// velocity-preserving drag-to-dismiss, top rubber-banding, proportional scrim
// fading, haptic feedback, and a dynamic top grabber pill to compact
// bottom-sheet dialogs. It returns true when the sheet dismissed this frame so
// callers can return before building panel children.
func (a *app) bindAdaptiveSheetGesture(
	c *ui.Context,
	key string,
	sheet bool,
	open *bool,
	onDismiss func(),
	backdrop, panel ui.Element,
	baseAlpha float32,
	borderColor ui.Color,
) bool {
	st := ui.Local(c.Root(), adaptiveSheetDragKey{"dlg:" + key}, func() adaptiveDialogDragState {
		return adaptiveDialogDragState{}
	})
	isOpen := open == nil || *open
	if !sheet || !isOpen {
		st.offset = ui.Point{}
		st.prevOpen = false
		st.enterPrimed = false
		return false
	}
	disableMotion := a.agentMotionDisabled(c) || c.Instant() || !a.useTouchUI(c)
	_, winH := c.Size()
	if h := panel.LayoutBounds().H; h > 80 {
		st.lastPanelH = h
	}
	panelH := st.lastPanelH
	if panelH < 160 {
		panelH = min(max(float32(220), winH*0.52), 380)
	}
	dismissTargetY := max(gestureSheetDismissDist*1.4, panelH)

	if !st.prevOpen {
		st.offset = ui.Point{}
		st.prevOpen = true
		st.enterPrimed = disableMotion
		if !disableMotion {
			panel.Jump("sheet-enter-y", min(panelH, 320))
			c.AnimationFrame()
		} else {
			panel.Jump("sheet-enter-y", 0)
		}
	}
	var enterY float32
	if disableMotion {
		enterY = panel.Jump("sheet-enter-y", 0)
		st.enterPrimed = true
	} else if !st.enterPrimed {
		enterY = min(panelH, 320)
		st.enterPrimed = true
		c.AnimationFrame()
	} else {
		enterY = panel.AnimateTo("sheet-enter-y", 0, a.gestureSheetAnim(c))
	}
	if enterY > 0.5 {
		panel.Translate(0, enterY)
	}

	dragOpts := ui.DraggableOptions{
		Axis:      ui.Vertical,
		Bounds:    &ui.Rect{Y: -20, H: dismissTargetY + 20},
		Snap: func(pt ui.Point) ui.Point {
			if pt.Y >= gestureSheetDismissDist*0.5 {
				return ui.Point{Y: dismissTargetY}
			}
			return ui.Point{}
		},
		Animation: a.gestureSheetAnim(c),
	}
	panel.Draggable(&st.offset, dragOpts)

	shown := panel.DragOffset()
	dismissReady := !panel.Dragging() && st.offset.Y >= dismissTargetY*0.5 &&
		(disableMotion || !panel.Transitioning() || shown.Y >= dismissTargetY*0.86)
	if dismissReady {
		st.offset = ui.Point{}
		st.prevOpen = false
		st.enterPrimed = false
		a.touchHapticLight(c)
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
	backdrop.Background(ui.RGBA(0, 0, 0, baseAlpha*enterFrac*(1-dragFrac)))
	drawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderColor)

	grabW := float32(36)
	grabCol := borderColor.Alpha(0.85)
	if panel.Dragging() {
		grabW = 44
		grabCol = c.Theme().Text.Alpha(0.42)
	}
	if !disableMotion {
		grabW = panel.AnimateTo("sheet-grab-w", grabW, ui.Animation{Duration: 140 * time.Millisecond, Ease: pixelEaseOut})
	}
	panel.Children(func() {
		ui.Row(c.Key(key + "-sheet-grabber")).Absolute().Top(8).Left(0).Right(0).Height(6).
			Center().IgnoreInput(true).Children(func() {
			ui.Box(c).Size(grabW, 4.5).Radius(2.25).Background(grabCol)
		})
	})
	return false
}

func (a *app) isMediaScrubberPreview(blk *UIBlock) bool {
	if a == nil || blk == nil || blk.Kind != blockKindFilePreview {
		return false
	}
	fp := a.ensureFilePreviewPane(blk.ID)
	return fp != nil && (fp.kind == fileKindAudio || fp.kind == fileKindVideo)
}

func (a *app) triggerSidebarPullRefresh() {
	if a == nil {
		return
	}
	a.agent.sidebarRefreshSeq++
	a.refreshServerStatus()
	a.refreshCodexStatusAsync()
	if a.runtimeReady {
		a.triggerCloudMeshSync()
	}

	type refreshTarget struct {
		sid string
		gen uint64
	}
	var targets []refreshTarget
	if a.server.connected && a.server.client != nil {
		targets = append(targets, refreshTarget{sid: localServerID, gen: a.serverGenFor(localServerID)})
	}
	a.hub.mu.RLock()
	for _, h := range a.hub.hosts {
		if h.Disabled {
			continue
		}
		if st := a.hub.conns[h.ID]; st != nil && st.connected && st.client != nil {
			targets = append(targets, refreshTarget{sid: h.ID, gen: st.gen})
		}
	}
	a.hub.mu.RUnlock()

	if len(targets) == 0 {
		if a.agentUseLocalFallback(localServerID) {
			if svc := a.ensureLocalAgentSvc(); svc != nil {
				a.recordLocalAgentIndex(svc.Index())
			}
		}
		a.agent.sidebarRefresh.Refreshing = false
		a.invalidateAllWindows()
		return
	}

	go func() {
		type refreshResult struct {
			sid  string
			gen  uint64
			snap agentsvc.IndexSnapshot
		}
		var (
			mu      sync.Mutex
			wg      sync.WaitGroup
			results []refreshResult
		)
		for _, target := range targets {
			wg.Add(1)
			go func(t refreshTarget) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				var snap agentsvc.IndexSnapshot
				if _, err := a.callAgentRPC(ctx, t.sid, "agent.index.list", nil, &snap); err == nil {
					mu.Lock()
					results = append(results, refreshResult{sid: t.sid, gen: t.gen, snap: snap})
					mu.Unlock()
				}
			}(target)
		}
		wg.Wait()
		a.agentRunOnMain(func() {
			for _, res := range results {
				if a.serverGenFor(res.sid) == res.gen {
					a.recordServerAgentIndex(res.sid, res.snap)
				}
			}
			a.agent.sidebarRefresh.Refreshing = false
			a.invalidateAllWindows()
		})
	}()
}
