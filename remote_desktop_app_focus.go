package main

import (
	"context"
	"fmt"
	"kong/internal/kongd"
	"math"
	"strings"
	"time"
)

func (a *app) remoteDesktopFocusAppWindow(win kongd.RemoteHostWindow) {
	st := a.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appLib.appSelectedKey = ""
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	if st.client == nil || win.PID <= 0 {
		// Allow local UI focus transitions in headless tests without a live host.
		winCopy := win
		st.appLib.activeAppWindow = &winCopy
		st.appStage.activeAppZoomable = rdIsZoomableApp(win.BundleID)
		st.appLib.appModeHome = false
		st.appLib.appOrderLocked = false
		a.syncRemoteDesktopNativeInteraction()
		a.invalidateAllWindows()
		return
	}

	tx := a.msg()
	client := st.client
	gen := st.gen
	st.appStage.appOpGen++
	opGen := st.appStage.appOpGen
	iconKey := strings.ToLower(strings.TrimSpace(win.BundleID))
	if iconKey == "" {
		iconKey = fmt.Sprintf("pid:%d", win.PID)
	}
	title := strings.TrimSpace(win.Title)
	if strings.EqualFold(title, strings.TrimSpace(win.AppName)) {
		title = ""
	}
	// Snug Desk.place: keep App Library covered with BusyView ("Opening…") while
	// ensuring virtual display, restoring previous window, fitting, min-width stepping,
	// and applying ZoomBook auto-zoom. Reveal ONLY once the window is ready on screen!
	remoteDesktopSetAppBusy(st, win.AppName, title, tx.RemoteDesktopAppOpening(), iconKey)
	desiredBaseW, desiredBaseH := a.remoteDesktopAppModeDesiredVirtualSize(st)
	prevVDOn := st.avDisplay.virtualDisplayOn
	prevVDID := st.avDisplay.virtualDisplayID
	prevVDW := st.avDisplay.virtualDisplayW
	prevVDH := st.avDisplay.virtualDisplayH
	prevBaseW := st.avDisplay.virtualBaseW
	prevBaseH := st.avDisplay.virtualBaseH
	samePlaced := st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.ID == win.ID
	prevPlacedW := st.appStage.activeAppWidth
	canUseVirtual := st.status.RemoteDesktopControl && st.status.AccessibilityReady
	fallbackDispID := st.target.DisplayID
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()

		isCurrent := func() bool {
			ok := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				ok = cur.open && cur.gen == gen && cur.appStage.appOpGen == opGen && cur.client == client
			})
			return ok
		}

		if !canUseVirtual {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				remoteDesktopSetAppNotice(cur, "error", tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), tx.RemoteDesktopAppNoticeAccessibility(), 0, "")
			})
			return
		}

		// Step 1: Ensure mobile virtual display exists BEFORE moving/fitting any window.
		vdID := prevVDID
		curW := prevVDW
		curH := prevVDH
		baseW := prevBaseW
		baseH := prevBaseH
		if baseW <= 0 || baseH <= 0 {
			baseW, baseH = desiredBaseW, desiredBaseH
		}

		needEnsure := !prevVDOn || vdID == 0 || curW <= 0 || curH <= 0
		wantW, wantH := baseW, baseH
		if samePlaced && prevPlacedW > baseW && baseW > 0 && baseH > 0 {
			wantW = prevPlacedW
			wantH = int(math.Round(float64(wantW)*float64(baseH)/float64(baseW))) &^ 1
		}
		if !needEnsure && (absInt(curW-wantW) > 6 || absInt(curH-wantH) > 6) {
			needEnsure = true
		}

		if needEnsure {
			var vdOut struct {
				Display kongd.RemoteHostDisplay `json:"display"`
			}
			_, vdErr := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
				"width": wantW, "height": wantH, "hidpi": true,
			}, &vdOut)
			if vdErr != nil || vdOut.Display.ID == 0 {
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appStage.appOpGen != opGen {
						return
					}
					remoteDesktopClearAppBusy(cur)
					head, det := tx.RemoteDesktopAppNoticeVirtualDisplayFailed(), ""
					if vdErr != nil {
						det = vdErr.Error()
					}
					remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
				})
				return
			}
			vdID = vdOut.Display.ID
			curW = vdOut.Display.Width
			curH = vdOut.Display.Height
			if curW <= 0 || curH <= 0 {
				curW, curH = wantW, wantH
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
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
				if cur.target.Kind != "display" || cur.target.DisplayID != vdID || cur.stream == nil {
					a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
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
			vdID = fallbackDispID
		} else {
			// Ensure live stream is attached to the virtual display.
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				if cur.target.Kind != "display" || cur.target.DisplayID != vdID || cur.stream == nil {
					a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
				}
			})
		}

		if !isCurrent() {
			return
		}

		// Step 2: Move, fit, unminimize/exit-fullscreen, and apply ZoomBook on the virtual display.
		var out struct {
			Placement kongd.RemoteHostWindowPlacement `json:"placement"`
		}
		_, err := client.Call(ctx, "remotehost.window.focus", map[string]any{
			"pid":        win.PID,
			"window_id":  win.ID,
			"display_id": vdID,
			"fit":        true,
		}, &out)
		if err != nil || !out.Placement.Fitted {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				head, det := rdFormatAppErrorNotice(tx, win.AppName, err)
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return
		}

		finalW := curW
		finalPlacement := out.Placement

		// Step 3: Snug ScreenFit — if the macOS app enforces a minimum width or height
		// larger than our mobile virtual display's usable area, step up the virtual
		// display width in-place (preserving exact aspect ratio) and refit cleanly
		// BEFORE revealing the window!
		if out.Placement.MinWidthExceeded && out.Placement.ActualWidth > 0 && curW > 0 && curH > 0 {
			areaW := out.Placement.AreaWidth
			areaH := out.Placement.AreaHeight
			if areaW <= 0 || areaH <= 0 {
				areaW, areaH = curW, curH
			}
			targetW := rdScreenFitWidth(out.Placement.ActualWidth, out.Placement.ActualHeight, areaW, areaH, curW)
			if targetW > curW+2 {
				aspect := float64(curH) / float64(curW)
				targetH := int(math.Round(float64(targetW)*aspect)) &^ 1
				if targetH < 526 {
					targetH = 526
				}
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appStage.appOpGen == opGen {
						cur.appStage.appBusyStatus = tx.RemoteDesktopAppAdjustingScreen()
					}
				})
				var stepOut struct {
					Display kongd.RemoteHostDisplay `json:"display"`
				}
				if _, stepErr := client.Call(ctx, "remotehost.display.virtual.ensure", map[string]any{
					"width": targetW, "height": targetH, "hidpi": true,
				}, &stepOut); stepErr == nil && stepOut.Display.ID != 0 {
					oldVD := vdID
					vdID = stepOut.Display.ID
					finalW = targetW
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.appStage.appOpGen != opGen {
							return
						}
						cur.avDisplay.virtualDisplayID = vdID
						cur.avDisplay.virtualDisplayW = targetW
						cur.avDisplay.virtualDisplayH = targetH
						for i := range cur.displays {
							if cur.displays[i].ID == vdID {
								cur.displays[i] = stepOut.Display
							}
						}
						if vdID != oldVD {
							a.startRemoteDesktopTarget(kongd.RemoteHostTarget{Kind: "display", DisplayID: vdID}, false)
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
						return
					}
					var refitOut struct {
						Placement kongd.RemoteHostWindowPlacement `json:"placement"`
					}
					if _, rErr := client.Call(ctx, "remotehost.window.focus", map[string]any{
						"pid":        win.PID,
						"window_id":  win.ID,
						"display_id": vdID,
						"fit":        true,
					}, &refitOut); rErr == nil && refitOut.Placement.Fitted {
						finalPlacement = refitOut.Placement
					}
				}
			}
		}

		// Step 4: Reveal the crisp, mobile-adapted window on screen!
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != opGen {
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
			if cur.leaseID == "" && a.remoteDesktopCanAutoAcquire(cur) {
				a.remoteDesktopAcquireControl()
			}
			if finalW > baseW+2 {
				a.remoteDesktopShowToast(tx.RemoteDesktopAppToastMinWidthFit())
			}
		})
	}()
}

// remoteDesktopOpenRemoteApp implements Snug AppList.action + DeskSet.openWindow:
// if already running with a standard window, immediately pulls its frontmost window;
// otherwise launches/reopens the app, polls every 150ms (up to 30s cold start / 10s
// already running) for a newly shown window, and fits it onto the mobile virtual display.
func (a *app) remoteDesktopOpenRemoteApp(appEntry kongd.RemoteHostApp) {
	st := a.remoteDesktopState()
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
				a.remoteDesktopFocusAppWindow(w)
				return
			}
		}
	}
	if st.client == nil {
		return
	}
	tx := a.msg()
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
	a.invalidateAllWindows()

	go func() {
		// Snapshot currently on-screen windows of this app BEFORE opening so we recognize
		// both newly created windows AND unhidden existing windows (Snug DeskSet.openWindow).
		beforeShown := map[uint32]bool{}
		{
			bCtx, bCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var pre struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.IsOnScreen && !w.Minimized &&
						((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
							strings.EqualFold(w.AppName, appEntry.Name)) {
						beforeShown[w.ID] = true
					}
				}
			}
			bCancel()
		}

		openCtx, openCancel := context.WithTimeout(context.Background(), 12*time.Second)
		_, openErr := client.Call(openCtx, "remotehost.app.open", map[string]any{
			"bundle_id": appEntry.BundleID,
			"path":      appEntry.Path,
		}, nil)
		openCancel()
		if openErr != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.appOpGen != opGen {
					return
				}
				remoteDesktopClearAppBusy(cur)
				remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeOpenFailed(), appEntry.Name), "", 0, "")
			})
			return
		}

		deadline := time.Now().Add(waitLimit)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			stillCurrent := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				stillCurrent = cur.open && cur.gen == gen && cur.appStage.appOpGen == opGen && cur.client == client
			})
			if !stillCurrent {
				return
			}
			pCtx, pCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var winOut struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
			pCancel()
			if wErr != nil {
				continue
			}
			var matched *kongd.RemoteHostWindow
			for i := range winOut.Windows {
				w := winOut.Windows[i]
				if w.Width < 80 || w.Height < 60 || w.Minimized {
					continue
				}
				if !((appEntry.BundleID != "" && strings.EqualFold(w.BundleID, appEntry.BundleID)) ||
					strings.EqualFold(w.AppName, appEntry.Name)) {
					continue
				}
				if len(beforeShown) == 0 || !beforeShown[w.ID] {
					wCopy := w
					matched = &wCopy
					break
				}
			}
			if matched != nil {
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appStage.appOpGen != opGen {
						return
					}
					cur.windows = winOut.Windows
					a.remoteDesktopFocusAppWindow(*matched)
				})
				return
			}
		}

		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), appEntry.Name), "", 0, "")
		})
		a.remoteDesktopRefreshAppLibrary()
	}()
}

// remoteDesktopNewAppWindow implements Snug DeskSet.newWindow: inspects the app's
// menu bar for New Window, polls up to 10s for the newly created window, and
// immediately fits it onto the mobile virtual display.
func (a *app) remoteDesktopNewAppWindow(grp rdRunningAppGroup) {
	st := a.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	st.appStage.appReplacePID = 0
	st.appStage.appReplaceKnown = nil
	st.appStage.appReplaceUntil = time.Time{}
	remoteDesktopClearAppNotice(st)
	if st.client == nil || grp.pid <= 0 {
		return
	}
	tx := a.msg()
	client := st.client
	gen := st.gen
	st.appStage.appOpGen++
	opGen := st.appStage.appOpGen
	remoteDesktopSetAppBusy(st, grp.appName, "", tx.RemoteDesktopAppOpening(), grp.key)
	a.invalidateAllWindows()

	go func() {
		beforeShown := map[uint32]bool{}
		{
			bCtx, bCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var pre struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, err := client.Call(bCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &pre); err == nil {
				for _, w := range pre.Windows {
					if w.PID == grp.pid && w.IsOnScreen && !w.Minimized {
						beforeShown[w.ID] = true
					}
				}
			}
			bCancel()
		}

		actCtx, actCancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, actErr := client.Call(actCtx, "remotehost.window.action", map[string]any{
			"pid":       grp.pid,
			"window_id": uint32(0),
			"action":    "new_window",
		}, nil)
		actCancel()
		if actErr != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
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
			return
		}

		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			stillCurrent := false
			a.runHubUIUpdate(func() {
				cur := a.remoteDesktopState()
				stillCurrent = cur.open && cur.gen == gen && cur.appStage.appOpGen == opGen && cur.client == client
			})
			if !stillCurrent {
				return
			}
			pCtx, pCancel := context.WithTimeout(context.Background(), 4*time.Second)
			var winOut struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
			pCancel()
			if wErr != nil {
				continue
			}
			for i := range winOut.Windows {
				w := winOut.Windows[i]
				if w.PID == grp.pid && !w.Minimized && w.Width >= 80 && w.Height >= 60 && !beforeShown[w.ID] {
					matched := w
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.appStage.appOpGen != opGen {
							return
						}
						cur.windows = winOut.Windows
						a.remoteDesktopFocusAppWindow(matched)
					})
					return
				}
			}
		}

		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appStage.appOpGen != opGen {
				return
			}
			remoteDesktopClearAppBusy(cur)
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeNoWindow(), grp.appName), "", 0, "")
		})
		a.remoteDesktopRefreshAppLibrary()
	}()
}

// remoteDesktopForgetWindow optimistically removes a closed window from the
// library and bumps appForgetGen so stale in-flight refreshes cannot resurrect it.
func remoteDesktopForgetWindow(st *remoteDesktopState, windowID uint32) {
	if st == nil || windowID == 0 {
		return
	}
	st.appLib.appForgetGen++
	filtered := make([]kongd.RemoteHostWindow, 0, len(st.windows))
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
	filtered := make([]kongd.RemoteHostWindow, 0, len(st.windows))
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
