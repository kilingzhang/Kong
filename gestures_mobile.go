package main

import (
	"context"
	"kong/internal/agentproto"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func (a *app) touchHapticSelection(c *ui.Context) {
	if a != nil && a.winLifecycle.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Selection()
	}
}

func (a *app) touchHapticLight(c *ui.Context) {
	if a != nil && a.winLifecycle.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Light()
	}
}

func (a *app) touchHapticMedium(c *ui.Context) {
	if a != nil && a.winLifecycle.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Medium()
	}
}

func (a *app) touchHapticSuccess(c *ui.Context) {
	if a != nil && a.winLifecycle.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Success()
	}
}

func (a *app) touchHapticWarning(c *ui.Context) {
	if a != nil && a.winLifecycle.runtimeReady && a.useTouchUI(c) {
		mygo.Haptics.Warning()
	}
}

func (a *app) gestureDragAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionDragSettleAnimForMode(kit.MotionMode(a.motion))
}

func (a *app) gestureSheetAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionSheetAnimForMode(kit.MotionMode(a.motion))
}

func (a *app) gestureNavAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) || (c != nil && c.Instant()) {
		return kit.MotionInstantDrag
	}
	return kit.MotionNavPushAnimForMode(kit.MotionMode(a.motion))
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
func (a *app) bindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, args adaptiveSheetGestureArgs) bool {
	key, sheet, open, onDismiss, baseAlpha, borderColor :=
		args.key, args.sheet, args.open, args.onDismiss, args.baseAlpha, args.borderColor
	st := ui.Local(c.Root(), kit.AdaptiveSheetDragKey{Key: "dlg:" + key}, func() adaptiveDialogDragState {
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
	dismissTargetY := max(kit.GestureSheetDismissDist*1.4, panelH)

	panelMounted := ui.Local(panel, "sheet-panel-mounted", func() bool { return false })
	if !*panelMounted {
		*panelMounted = true
		st.prevOpen = false
		st.enterPrimed = false
	}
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
		Axis:   ui.Vertical,
		Bounds: &ui.Rect{Y: -20, H: dismissTargetY + 20},
		Snap: func(pt ui.Point) ui.Point {
			if pt.Y >= kit.GestureSheetDismissDist*0.5 {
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
		backdrop.Background(ui.RGBA(0, 0, 0, 0)).Transition(ui.ElementTransition{Duration: -1})
		panel.Opacity(0).Transition(ui.ElementTransition{Duration: -1})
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
	kit.DrawSheetCrystalRim(panel, c.Theme().Dark, c.Preferences().HighContrast, borderColor)

	grabW := float32(36)
	grabCol := borderColor.Alpha(0.85)
	if panel.Dragging() {
		grabW = 44
		grabCol = c.Theme().Text.Alpha(0.42)
	}
	if !disableMotion {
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

func (a *app) isMediaScrubberPreview(blk *UIBlock) bool {
	if a == nil || blk == nil || blk.Kind != blockKindFilePreview {
		return false
	}
	return a.explorer().IsMediaScrubberPreview(blk.ID)
}

func (a *app) triggerSidebarPullRefresh() {
	if a == nil {
		return
	}
	a.agent.sidebarShelves.SidebarRefreshSeq++
	a.gwMgr().RefreshServerStatus()
	a.refreshCodexStatusAsync()
	if a.winLifecycle.runtimeReady {
		a.cloudMesh().TriggerSync()
	}

	type refreshTarget struct {
		sid string
		gen uint64
	}
	var targets []refreshTarget
	if a.gwMgr().HasControlBackendFor(localServerID) {
		targets = append(targets, refreshTarget{sid: localServerID, gen: a.gwMgr().ServerGenFor(localServerID)})
	}
	a.gw.Mu.RLock()
	for sid, st := range a.gw.Nodes {
		if st == nil || st.Summary.IsIngress || !st.Connected || st.Record.Disabled {
			continue
		}
		targets = append(targets, refreshTarget{sid: sid, gen: st.Gen})
	}
	a.gw.Mu.RUnlock()

	if len(targets) == 0 {
		a.agent.sidebarShelves.SidebarRefresh.Refreshing = false
		a.invalidateAllWindows()
		return
	}

	a.gwMgr().RunAgentRPC(func() {
		type refreshResult struct {
			sid  string
			gen  uint64
			snap agentproto.IndexSnapshot
		}
		var (
			mu      sync.Mutex
			wg      sync.WaitGroup
			results []refreshResult
		)
		fetchOne := func(t refreshTarget) {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var snap agentproto.IndexSnapshot
			if _, err := a.gwMgr().CallAgentRPC(ctx, t.sid, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &snap); err == nil {
				mu.Lock()
				results = append(results, refreshResult{sid: t.sid, gen: t.gen, snap: snap})
				mu.Unlock()
			}
		}
		if a.gwMgr().IsInlineTestGateway() {
			for _, target := range targets {
				fetchOne(target)
			}
		} else {
			for _, target := range targets {
				wg.Add(1)
				go func(t refreshTarget) {
					defer wg.Done()
					fetchOne(t)
				}(target)
			}
			wg.Wait()
		}
		a.agentRunMain(func() {
			for _, res := range results {
				if a.gwMgr().ServerGenFor(res.sid) == res.gen {
					a.gwMgr().RecordServerAgentIndex(res.sid, res.snap)
				}
			}
			a.agent.sidebarShelves.SidebarRefresh.Refreshing = false
			a.invalidateAllWindows()
		})
	})
}
