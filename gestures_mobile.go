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

func (a *app) gestureDragAnim(c *ui.Context) ui.Animation {
	if a.agentMotionDisabled(c) {
		return ui.Animation{Duration: time.Millisecond}
	}
	return ui.Animation{Spring: ui.SpringOptions{
		Duration:  240 * time.Millisecond,
		Bounce:    0.04,
		Precision: 0.25,
	}}
}

type adaptiveDialogDragState struct {
	offset   ui.Point
	prevOpen bool
}

// bindAdaptiveSheetGesture attaches 1:1 downward drag-to-dismiss, proportional
// scrim fading, haptic feedback, and a subtle top grabber pill to compact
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
		return false
	}
	if !st.prevOpen {
		st.offset = ui.Point{}
		st.prevOpen = true
	}

	dragOpts := ui.DraggableOptions{
		Axis:      ui.Vertical,
		Bounds:    &ui.Rect{H: gestureSheetDismissDist * 1.8},
		Snap:      ui.Nearest(ui.Point{}, ui.Point{Y: gestureSheetDismissDist}),
		Animation: a.gestureDragAnim(c),
	}
	panel.Draggable(&st.offset, dragOpts)

	shown := panel.DragOffset()
	if !panel.Dragging() && st.offset.Y >= gestureSheetDismissDist*0.82 &&
		(!panel.Transitioning() || shown.Y >= gestureSheetDismissDist*0.78) {
		st.offset = ui.Point{}
		st.prevOpen = false
		a.touchHapticLight(c)
		if onDismiss != nil {
			onDismiss()
		} else if open != nil {
			*open = false
		}
		c.Invalidate()
		return true
	}

	dragFrac := max(float32(0), min(float32(1), shown.Y/gestureSheetDismissDist))
	backdrop.Background(ui.RGBA(0, 0, 0, baseAlpha*(1-dragFrac)))
	panel.Children(func() {
		ui.Row(c.Key(key + "-sheet-grabber")).Absolute().Top(8).Left(0).Right(0).Height(6).
			Center().IgnoreInput(true).Children(func() {
			ui.Box(c).Size(36, 4).Radius(2).Background(borderColor.Alpha(0.85))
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
