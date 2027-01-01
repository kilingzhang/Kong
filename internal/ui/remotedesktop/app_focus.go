package remotedesktop

import (
	"context"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"math"
	"strings"
	"time"
)

type rdFocusWindowPlan struct {
	win            kongproto.RemoteHostWindow
	client         *kongrpc.Client
	gen            uint64
	opGen          uint64
	canUseVirtual  bool
	desiredBaseW   int
	desiredBaseH   int
	prevVDOn       bool
	prevVDID       uint32
	prevVDW        int
	prevVDH        int
	prevBaseW      int
	prevBaseH      int
	samePlaced     bool
	prevPlacedW    int
	fallbackDispID uint32
}

// remoteDesktopIsAppOpCurrent checks on the UI loop whether the given session
// and app operation generation are still active. PostHubUIUpdate is async, so
// this waits on a buffered result channel instead of reading a shared local bool.
func (r *Controller) remoteDesktopIsAppOpCurrent(ctx context.Context, gen, opGen uint64, client *kongrpc.Client) bool {
	done := make(chan bool, 1)
	r.host.PostHubUIUpdate(func() {
		cur := r.sessionByGen(gen)
		if cur == nil {
			done <- false
			return
		}
		done <- cur.open && cur.gen == gen && cur.appStage.appOpGen == opGen && cur.client == client && r.remoteDesktopIsAppMode(cur)
	})
	select {
	case ok := <-done:
		return ok
	case <-ctx.Done():
		return false
	}
}

// rdWindowWaitEvery is how often an app operation checks the remote
// host's windows while it waits for one; rdNewWindowWait bounds the wait
// for an app's new window.
const (
	rdWindowWaitEvery = 150 * time.Millisecond
	rdNewWindowWait   = 10 * time.Second
)

// remoteDesktopAwaitWindow checks the remote host's windows on the
// scheduler every rdWindowWaitEvery, for up to limit, until one matches. It
// returns the match and the window list it came from; stale reports that
// the app operation was superseded while it waited.
func (r *Controller) remoteDesktopAwaitWindow(
	feature string, gen, opGen uint64, client *kongrpc.Client, limit time.Duration, match func(kongproto.RemoteHostWindow) bool,
) (found *kongproto.RemoteHostWindow, windows []kongproto.RemoteHostWindow, stale bool) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	kongrpc.PollUntil(ctx, feature, rdWindowWaitEvery, limit, func(ctx context.Context) (bool, error) {
		if !r.remoteDesktopIsAppOpCurrent(ctx, gen, opGen, client) {
			stale = ctx.Err() == nil
			return stale, nil
		}
		var out struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		if err := client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &out); err != nil {
			return false, err
		}
		for i := range out.Windows {
			if match(out.Windows[i]) {
				found, windows = &out.Windows[i], out.Windows
				return true, nil
			}
		}
		return false, nil
	})
	return found, windows, stale
}

func (r *Controller) remoteDesktopEnsureFocusVirtualDisplay(
	ctx context.Context, plan rdFocusWindowPlan, isCurrent func() bool,
) (uint32, int, int, int, bool) {
	tx := r.host.Msg()
	vdID, curW, curH := plan.prevVDID, plan.prevVDW, plan.prevVDH
	baseW, baseH := plan.prevBaseW, plan.prevBaseH
	if baseW <= 0 || baseH <= 0 {
		baseW, baseH = plan.desiredBaseW, plan.desiredBaseH
	}

	needEnsure := !plan.prevVDOn || vdID == 0 || curW <= 0 || curH <= 0
	wantW, wantH := baseW, baseH
	if plan.samePlaced && plan.prevPlacedW > baseW && baseW > 0 && baseH > 0 {
		wantW = plan.prevPlacedW
		wantH = int(math.Round(float64(wantW)*float64(baseH)/float64(baseW))) &^ 1
	}
	if !needEnsure && (absInt(curW-wantW) > 6 || absInt(curH-wantH) > 6) {
		needEnsure = true
	}

	if needEnsure {
		var vdOut struct {
			Display kongproto.RemoteHostDisplay `json:"display"`
		}
		vdErr := plan.client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
			"width": wantW, "height": wantH, "hidpi": true,
		}, &vdOut)
		if vdErr != nil || vdOut.Display.ID == 0 {
			r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != plan.opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				head, det := tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), ""
				if vdErr != nil {
					det = vdErr.Error()
				}
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return 0, 0, 0, 0, false
		}
		vdID = vdOut.Display.ID
		curW = vdOut.Display.Width
		curH = vdOut.Display.Height
		if curW <= 0 || curH <= 0 {
			curW, curH = wantW, wantH
		}
		r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != plan.opGen {
				return
			}
			cur.avDisplay.virtualDisplayOn = true
			cur.avDisplay.virtualDisplayID = vdID
			cur.avDisplay.virtualDisplayW = curW
			cur.avDisplay.virtualDisplayH = curH
			cur.avDisplay.virtualBaseW = baseW
			cur.avDisplay.virtualBaseH = baseH
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == vdID {
					cur.displays[i] = vdOut.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, vdOut.Display)
			}
			if cur.target.Kind != "display" || cur.target.DisplayID != vdID || (cur.stream == nil && !cur.busy) {
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
			} else if cur.stream != nil {
				stream := cur.stream
				go func() {
					time.Sleep(120 * time.Millisecond)
					_ = stream.RequestKeyframe()
				}()
			}
		})
		// Short beat for macOS NSScreen to observe the newly active virtual display dimensions.
		time.Sleep(150 * time.Millisecond)
	} else if vdID == 0 {
		vdID = plan.fallbackDispID
	} else {
		r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != plan.opGen {
				return
			}
			if cur.target.Kind != "display" || cur.target.DisplayID != vdID || (cur.stream == nil && !cur.busy) {
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
			}
		})
	}
	if !isCurrent() {
		return 0, 0, 0, 0, false
	}
	return vdID, curW, curH, baseW, true
}

func (r *Controller) remoteDesktopStepFocusMinWidth(
	ctx context.Context, plan rdFocusWindowPlan, vdID uint32, curW, curH int,
	placement kongproto.RemoteHostWindowPlacement, isCurrent func() bool,
) (int, kongproto.RemoteHostWindowPlacement, bool) {
	tx := r.host.Msg()
	finalW := curW
	if !placement.MinWidthExceeded || placement.ActualWidth <= 0 || curW <= 0 || curH <= 0 {
		return finalW, placement, true
	}
	areaW, areaH := placement.AreaWidth, placement.AreaHeight
	if areaW <= 0 || areaH <= 0 {
		areaW, areaH = curW, curH
	}
	targetW := rdScreenFitWidth(placement.ActualWidth, placement.ActualHeight, areaW, areaH, curW)
	if targetW <= curW+2 {
		return finalW, placement, true
	}
	aspect := float64(curH) / float64(curW)
	targetH := int(math.Round(float64(targetW)*aspect)) &^ 1
	if targetH < 526 {
		targetH = 526
	}
	r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
		if cur.appStage.appOpGen == plan.opGen {
			cur.appStage.appBusyStatus = tx.RemoteDesktopAppAdjustingScreen()
		}
	})
	var stepOut struct {
		Display kongproto.RemoteHostDisplay `json:"display"`
	}
	if stepErr := plan.client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
		"width": targetW, "height": targetH, "hidpi": true,
	}, &stepOut); stepErr == nil && stepOut.Display.ID != 0 {
		oldVD := vdID
		vdID = stepOut.Display.ID
		finalW = targetW
		r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != plan.opGen {
				return
			}
			cur.avDisplay.virtualDisplayID = vdID
			cur.avDisplay.virtualDisplayW = targetW
			cur.avDisplay.virtualDisplayH = targetH
			replaced := false
			for i := range cur.displays {
				if cur.displays[i].ID == vdID {
					cur.displays[i] = stepOut.Display
					replaced = true
					break
				}
			}
			if !replaced {
				cur.displays = append(cur.displays, stepOut.Display)
			}
			if vdID != oldVD {
				r.startRemoteDesktopTargetSession(cur, kongproto.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
			} else if cur.stream != nil {
				stream := cur.stream
				go func() {
					time.Sleep(120 * time.Millisecond)
					_ = stream.RequestKeyframe()
				}()
			}
		})
		time.Sleep(260 * time.Millisecond)
		if !isCurrent() {
			return 0, placement, false
		}
		var refitOut struct {
			Placement kongproto.RemoteHostWindowPlacement `json:"placement"`
		}
		if rErr := plan.client.Call(ctx, "remotehost.window.focus", map[string]any{
			"pid": plan.win.PID, "window_id": plan.win.ID, "display_id": vdID, "fit": true,
		}, &refitOut); rErr == nil && refitOut.Placement.Fitted {
			placement = refitOut.Placement
		}
	}
	return finalW, placement, true
}

// appDidNotOpen ends the wait for an app. A phone that has no other app to show
// goes back to the whole computer, where the app was asked for.
func (r *Controller) appDidNotOpen(st *remoteDesktopState) {
	remoteDesktopClearAppBusy(st)
	if r.isActiveSession(st) && !r.host.IsDesktopPlatform() && r.remoteDesktopIsAppMode(st) &&
		!st.appLib.appModeHome && st.appLib.activeAppWindow == nil {
		r.remoteDesktopSetViewMode(rdViewModeDesktop)
	}
}

func (r *Controller) remoteDesktopFocusAppWindow(win kongproto.RemoteHostWindow) {
	st := r.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appLib.appSelectedKey = ""
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	st.phone.useDockApp(rdAppKey(win.BundleID, win.PID), win.AppName, win.ID, time.Now())
	if st.client == nil || win.PID <= 0 {
		winCopy := win
		st.appLib.activeAppWindow = &winCopy
		st.appStage.activeAppZoomable = rdIsZoomableApp(win.BundleID)
		st.appLib.appModeHome = false
		st.appLib.appOrderLocked = false
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}

	tx := r.host.Msg()
	st.appStage.appOpGen++
	iconKey := strings.ToLower(strings.TrimSpace(win.BundleID))
	if iconKey == "" {
		iconKey = fmt.Sprintf("pid:%d", win.PID)
	}
	title := strings.TrimSpace(win.Title)
	if strings.EqualFold(title, strings.TrimSpace(win.AppName)) {
		title = ""
	}
	remoteDesktopSetAppBusy(st, win.AppName, title, tx.RemoteDesktopAppOpening(), iconKey)
	desiredBaseW, desiredBaseH := r.remoteDesktopAppModeDesiredVirtualSize(st)
	plan := rdFocusWindowPlan{
		win: win, client: st.client, gen: st.gen, opGen: st.appStage.appOpGen,
		canUseVirtual: st.status.RemoteDesktopControl && st.status.AccessibilityReady,
		desiredBaseW:  desiredBaseW, desiredBaseH: desiredBaseH,
		prevVDOn: st.avDisplay.virtualDisplayOn, prevVDID: st.avDisplay.virtualDisplayID,
		prevVDW: st.avDisplay.virtualDisplayW, prevVDH: st.avDisplay.virtualDisplayH,
		prevBaseW: st.avDisplay.virtualBaseW, prevBaseH: st.avDisplay.virtualBaseH,
		samePlaced:  st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.ID == win.ID,
		prevPlacedW: st.appStage.activeAppWidth, fallbackDispID: st.target.DisplayID,
	}
	r.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		completed := false
		defer func() {
			if completed {
				return
			}
			r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen == plan.opGen {
					r.appDidNotOpen(cur)
				}
			})
		}()

		isCurrent := func() bool {
			return r.remoteDesktopIsAppOpCurrent(ctx, plan.gen, plan.opGen, plan.client)
		}

		if !plan.canUseVirtual {
			r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != plan.opGen {
					return
				}
				r.appDidNotOpen(cur)
				remoteDesktopSetAppNotice(cur, "error", tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), tx.RemoteDesktopAppNoticeAccessibility(), 0, "")
			})
			completed = true
			return
		}

		vdID, curW, curH, baseW, ok := r.remoteDesktopEnsureFocusVirtualDisplay(ctx, plan, isCurrent)
		if !ok {
			return
		}

		var out struct {
			Placement kongproto.RemoteHostWindowPlacement `json:"placement"`
		}
		err := plan.client.Call(ctx, "remotehost.window.focus", map[string]any{
			"pid": win.PID, "window_id": win.ID, "display_id": vdID, "fit": true,
		}, &out)
		if err != nil || !out.Placement.Fitted {
			r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != plan.opGen {
					return
				}
				r.appDidNotOpen(cur)
				head, det := rdFormatAppErrorNotice(tx, win.AppName, err)
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			completed = true
			return
		}

		finalW, finalPlacement, keepGoing := r.remoteDesktopStepFocusMinWidth(ctx, plan, vdID, curW, curH, out.Placement, isCurrent)
		if !keepGoing {
			return
		}

		r.remoteDesktopApply(plan.gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != plan.opGen {
				return
			}
			winCopy := win
			if finalPlacement.WindowID != 0 {
				winCopy.ID = finalPlacement.WindowID
			}
			if finalPlacement.ActualWidth > 0 && finalPlacement.ActualHeight > 0 {
				winCopy.Width = finalPlacement.ActualWidth
				winCopy.Height = finalPlacement.ActualHeight
			}
			cur.appLib.activeAppWindow = &winCopy
			cur.appStage.activeAppZoom = finalPlacement.ZoomSteps
			cur.appStage.activeAppZoomable = finalPlacement.Zoomable || rdIsZoomableApp(winCopy.BundleID)
			cur.appStage.activeAppWidth = finalW
			cur.appLib.appModeHome = false
			cur.appLib.appOrderLocked = false
			cur.appLib.appModeUsed = true
			remoteDesktopClearAppBusy(cur)
			if r.isActiveSession(cur) && cur.leaseID == "" && r.remoteDesktopCanAutoAcquire(cur) {
				r.remoteDesktopAcquireControl()
			}
			if finalW > baseW+2 && r.isActiveSession(cur) {
				r.remoteDesktopShowToastSession(cur, tx.RemoteDesktopAppToastMinWidthFit())
			}
		})
		completed = true
	}()
}

// remoteDesktopOpenRemoteApp implements Snug AppList.action + DeskSet.openWindow:
// if already running with a standard window, immediately pulls its frontmost window;
// otherwise launches/reopens the app, polls every 150ms (up to 30s cold start / 10s
// already running) for a newly shown window, and fits it onto the mobile virtual display.
func (r *Controller) remoteDesktopOpenRemoteApp(appEntry kongproto.RemoteHostApp) {
	st := r.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	for _, w := range st.windows {
		if (appEntry.PID > 0 && w.PID == appEntry.PID) ||
			(appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) {
			if w.Width >= 80 && w.Height >= 60 {
				r.remoteDesktopFocusAppWindow(w)
				return
			}
		}
	}
	if st.client == nil {
		return
	}
	tx := r.host.Msg()
	client := st.client
	gen := st.gen
	st.appStage.appOpGen++
	opGen := st.appStage.appOpGen
	iconKey := strings.ToLower(strings.TrimSpace(appEntry.BundleID))
	if iconKey == "" {
		iconKey = strings.ToLower(strings.TrimSpace(appEntry.Name))
	}
	remoteDesktopSetAppBusy(st, appEntry.Name, "", tx.RemoteDesktopAppOpening(), iconKey)
	waitLimit := 30 * time.Second
	if appEntry.Running {
		waitLimit = 10 * time.Second
	}
	r.host.InvalidateAllWindows()

	go func() {
		completed := false
		defer func() {
			if completed {
				return
			}
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen == opGen {
					remoteDesktopClearAppBusy(cur)
				}
			})
		}()

		// Snapshot currently on-screen windows of this app BEFORE opening so we recognize
		// both newly created windows AND unhidden existing windows (Snug DeskSet.openWindow).
		beforeShown := map[uint32]bool{}
		{
			bCtx := context.Background()
			var pre struct {
				Windows []kongproto.RemoteHostWindow `json:"windows"`
			}
			if err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.IsOnScreen && !w.Minimized &&
						((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
							strings.EqualFold(w.AppName, appEntry.Name)) {
						beforeShown[w.ID] = true
					}
				}
			}
		}

		openCtx := context.Background()
		openErr := client.Call(openCtx, "remotehost.app.open", map[string]any{
			"bundle_id": appEntry.BundleID,
			"path":      appEntry.Path,
		}, nil)
		if openErr != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeOpenFailed(), appEntry.Name), "", 0, "")
			})
			completed = true
			return
		}

		matched, windows, stale := r.remoteDesktopAwaitWindow("remotedesktop.app_open", gen, opGen, client, waitLimit, func(w kongproto.RemoteHostWindow) bool {
			if w.Width < 80 || w.Height < 60 || w.Minimized {
				return false
			}
			if !((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
				strings.EqualFold(w.AppName, appEntry.Name)) {
				return false
			}
			return len(beforeShown) == 0 || !beforeShown[w.ID]
		})
		if stale {
			return
		}
		if matched != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				cur.windows = windows
				r.remoteDesktopFocusAppWindow(*matched)
			})
			completed = true
			return
		}

		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), appEntry.Name), "", 0, "")
			r.remoteDesktopRefreshAppLibrarySession(cur)
		})
		completed = true
	}()
}

// remoteDesktopNewAppWindow implements Snug DeskSet.newWindow: inspects the app's
// menu bar for New Window, polls up to 10s for the newly created window, and
// immediately fits it onto the mobile virtual display.
func (r *Controller) remoteDesktopNewAppWindow(grp rdRunningAppGroup) {
	st := r.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	if st.client == nil || grp.pid <= 0 {
		return
	}
	tx := r.host.Msg()
	client := st.client
	gen := st.gen
	st.appStage.appOpGen++
	opGen := st.appStage.appOpGen
	remoteDesktopSetAppBusy(st, grp.appName, "", tx.RemoteDesktopAppOpening(), grp.key)
	r.host.InvalidateAllWindows()

	go func() {
		completed := false
		defer func() {
			if completed {
				return
			}
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen == opGen {
					remoteDesktopClearAppBusy(cur)
				}
			})
		}()

		beforeShown := map[uint32]bool{}
		{
			bCtx := context.Background()
			var pre struct {
				Windows []kongproto.RemoteHostWindow `json:"windows"`
			}
			if err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.PID == grp.pid && w.IsOnScreen && !w.Minimized {
						beforeShown[w.ID] = true
					}
				}
			}
		}

		actCtx := context.Background()
		actErr := client.Call(actCtx, "remotehost.window.action", map[string]any{
			"pid":       grp.pid,
			"window_id": uint32(0),
			"action":    "new_window",
		}, nil)
		if actErr != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				head := fmt.Sprintf(tx.RemoteDesktopAppNoticeNoNewWindow(), grp.appName)
				det := ""
				if strings.Contains(strings.ToLower(actErr.Error()), "permission") {
					head, det = rdFormatAppErrorNotice(tx, grp.appName, actErr)
				}
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			completed = true
			return
		}

		matched, windows, stale := r.remoteDesktopAwaitWindow("remotedesktop.app_new_window", gen, opGen, client, rdNewWindowWait, func(w kongproto.RemoteHostWindow) bool {
			return w.PID == grp.pid && !w.Minimized && w.Width >= 80 && w.Height >= 60 && !beforeShown[w.ID]
		})
		if stale {
			return
		}
		if matched != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				cur.windows = windows
				r.remoteDesktopFocusAppWindow(*matched)
			})
			completed = true
			return
		}

		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), grp.appName), "", 0, "")
			r.remoteDesktopRefreshAppLibrarySession(cur)
		})
		completed = true
	}()
}

// remoteDesktopForgetWindow optimistically removes a closed window from the
// library and bumps appForgetGen so stale in-flight refreshes cannot resurrect it.
func remoteDesktopForgetWindow(st *remoteDesktopState, windowID uint32) {
	if st == nil || windowID == 0 {
		return
	}
	st.appLib.appForgetGen++
	filtered := make([]kongproto.RemoteHostWindow, 0, len(st.windows))
	for _, w := range st.windows {
		if w.ID != windowID {
			filtered = append(filtered, w)
		}
	}
	st.windows = filtered
	if st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.ID == windowID {
		st.appLib.activeAppWindow = nil
	}
}

// remoteDesktopForgetApp optimistically removes a quit app's windows and clears
// its running flag while bumping appForgetGen (Snug AppCatalog.forget).
func remoteDesktopForgetApp(st *remoteDesktopState, pid int) {
	if st == nil || pid <= 0 {
		return
	}
	st.appLib.appForgetGen++
	filtered := make([]kongproto.RemoteHostWindow, 0, len(st.windows))
	for _, w := range st.windows {
		if w.PID != pid {
			filtered = append(filtered, w)
		}
	}
	st.windows = filtered
	for i := range st.appLib.remoteApps {
		if st.appLib.remoteApps[i].PID == pid {
			st.appLib.remoteApps[i].Running = false
			st.appLib.remoteApps[i].PID = 0
		}
	}
	if st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.PID == pid {
		st.appLib.activeAppWindow = nil
	}
}
