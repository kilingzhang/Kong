package main

import (
	"bytes"
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"image"
	"image/draw"
	"image/png"
	"kong/internal/kongd"
	"kong/locales"
	"math"
	"time"
)

func (a *app) remoteDesktopRunWindowAction(pid int, windowID uint32, action string) {
	st := a.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	remoteDesktopClearAppNotice(st)
	tx := a.msg()
	gen := st.gen

	appName := ""
	wasOnScreen := false
	for _, w := range st.windows {
		if (windowID != 0 && w.ID == windowID) || (windowID == 0 && w.PID == pid) {
			if appName == "" {
				appName = w.AppName
			}
			if windowID != 0 && w.ID == windowID {
				wasOnScreen = w.IsOnScreen
			}
		}
	}
	if appName == "" {
		for _, ap := range st.appLib.remoteApps {
			if ap.PID == pid {
				appName = ap.Name
				break
			}
		}
	}
	if appName == "" {
		appName = "App"
	}

	prevActive := st.appLib.activeAppWindow
	prevZoom := st.appStage.activeAppZoom
	prevZoomable := st.appStage.activeAppZoomable
	prevWidth := st.appStage.activeAppWidth

	switch action {
	case "put_back":
		if st.appLib.activeAppWindow != nil && (windowID == 0 || st.appLib.activeAppWindow.ID == windowID) {
			st.appLib.activeAppWindow = nil
			st.appStage.activeAppZoom = 0
			st.appStage.activeAppZoomable = false
			st.appStage.activeAppWidth = 0
		}
	case "zoom_in":
		if st.appStage.activeAppZoom < 8 {
			st.appStage.activeAppZoom++
		}
	case "zoom_out":
		if st.appStage.activeAppZoom > -4 {
			st.appStage.activeAppZoom--
		}
	case "zoom_reset":
		st.appStage.activeAppZoom = 0
	case "close":
		// Snug DeskSet.close: keep the row visible with "Closing…" until confirmed closed!
		if st.appStage.appClosingWinIDs == nil {
			st.appStage.appClosingWinIDs = map[uint32]time.Time{}
		}
		if windowID != 0 {
			st.appStage.appClosingWinIDs[windowID] = time.Now()
		}
	case "quit":
		// Snug DeskSet.quit: keep the card visible with "Quitting…" until confirmed gone or stalled!
		if st.appStage.appQuittingPIDs == nil {
			st.appStage.appQuittingPIDs = map[int]time.Time{}
		}
		if pid > 0 {
			st.appStage.appQuittingPIDs[pid] = time.Now()
		}
	case "force_quit":
		delete(st.appStage.appQuittingPIDs, pid)
	}
	a.invalidateAllWindows()
	if st.client == nil || pid <= 0 {
		if action == "close" && windowID != 0 {
			delete(st.appStage.appClosingWinIDs, windowID)
			remoteDesktopForgetWindow(st, windowID)
		} else if action == "quit" || action == "force_quit" {
			delete(st.appStage.appQuittingPIDs, pid)
			remoteDesktopForgetApp(st, pid)
		} else if action == "put_back" {
			a.remoteDesktopShowToast(tx.RemoteDesktopAppToastRestored())
		}
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       pid,
			"window_id": windowID,
			"action":    action,
		}, nil)
		cancel()

		if err != nil {
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				switch action {
				case "close":
					delete(cur.appStage.appClosingWinIDs, windowID)
				case "quit":
					delete(cur.appStage.appQuittingPIDs, pid)
				case "zoom_in", "zoom_out", "zoom_reset":
					// Snug Desk.changeZoom: roll back optimistic zoom step on host failure.
					cur.appStage.activeAppZoom = prevZoom
				case "put_back":
					// Snug Desk.putBackPlaced: keep window marked placed if host could not restore it.
					if prevActive != nil && cur.appLib.activeAppWindow == nil {
						cur.appLib.activeAppWindow = prevActive
						cur.appStage.activeAppZoom = prevZoom
						cur.appStage.activeAppZoomable = prevZoomable
						cur.appStage.activeAppWidth = prevWidth
					}
				}
				head, det := rdFormatAppErrorNotice(tx, appName, err)
				remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
			})
			return
		}

		switch action {
		case "close":
			// Snug RequestWatcher.awaitAnswer: poll every 250ms up to 5s; if an
			// AXDialog/AXSheet ("Save changes?") appears on this PID, immediately
			// reveal the virtual display so the user can answer it, pause timeout
			// while asking, then wait 2s answerGrace after dismissal (done vs canceled).
			deadline := time.Now().Add(5 * time.Second)
			var askedID uint32
			var answeredAt time.Time
			for {
				time.Sleep(250 * time.Millisecond)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var winOut struct {
					Windows []kongd.RemoteHostWindow `json:"windows"`
				}
				_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
				pCancel()
				if wErr != nil {
					if askedID == 0 && time.Now().After(deadline) {
						break
					}
					continue
				}
				stillOpen := false
				var askingWin *kongd.RemoteHostWindow
				for i := range winOut.Windows {
					w := winOut.Windows[i]
					if w.ID == windowID {
						// Apps like WeChat/Lark hide on close instead of destroying the window.
						if !wasOnScreen || w.IsOnScreen {
							stillOpen = true
						}
					}
					if w.PID == pid && w.Asking && askingWin == nil {
						wCopy := w
						askingWin = &wCopy
					}
				}
				if !stillOpen {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appStage.appClosingWinIDs, windowID)
						wasActive := cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.ID == windowID
						remoteDesktopForgetWindow(cur, windowID)
						if wasActive {
							cur.appStage.activeAppZoom = 0
							cur.appStage.activeAppZoomable = false
							cur.appStage.activeAppWidth = 0
						}
					})
					return
				}
				if askingWin != nil {
					answeredAt = time.Time{}
					if askingWin.ID != askedID {
						askedID = askingWin.ID
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.appLib.appModeHome {
								cur.appLib.appModeHome = false
								a.syncRemoteDesktopNativeInteraction()
							}
							a.remoteDesktopShowToast(fmt.Sprintf(tx.RemoteDesktopAppDialogToast(), appName))
						})
					}
					continue
				}
				if askedID != 0 {
					if answeredAt.IsZero() {
						answeredAt = time.Now()
					}
					if time.Since(answeredAt) >= 2*time.Second {
						// User clicked Cancel in the confirmation dialog -> clear Closing cleanly.
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							delete(cur.appStage.appClosingWinIDs, windowID)
						})
						return
					}
					continue
				}
				if time.Now().After(deadline) {
					break
				}
			}
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appClosingWinIDs, windowID)
				remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(tx.RemoteDesktopAppNoticeWindowUnresponsive(), appName), "", 0, "")
			})

		case "quit":
			// Snug RequestWatcher + DeskSet.watchQuit: poll up to 10s while watching
			// for Save/Confirm dialogs (AXDialog/AXSheet). Reveal dialog immediately on
			// the virtual display; if dismissed with Cancel, clear Quitting without
			// falsely flagging Quit Stalled.
			deadline := time.Now().Add(10 * time.Second)
			var askedID uint32
			var answeredAt time.Time
			for {
				time.Sleep(300 * time.Millisecond)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var appOut struct {
					Apps []kongd.RemoteHostApp `json:"apps"`
				}
				_, aErr := client.Call(pCtx, "remotehost.apps", map[string]any{}, &appOut)
				var winOut struct {
					Windows []kongd.RemoteHostWindow `json:"windows"`
				}
				_, wErr := client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
				pCancel()
				if aErr != nil {
					if askedID == 0 && time.Now().After(deadline) {
						break
					}
					continue
				}
				stillRunning := false
				for _, ap := range appOut.Apps {
					if ap.Running && ap.PID == pid {
						stillRunning = true
						break
					}
				}
				if !stillRunning {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appStage.appQuittingPIDs, pid)
						if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == pid {
							remoteDesktopClearAppNotice(cur)
						}
						if cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.PID == pid {
							cur.appStage.activeAppZoom = 0
							cur.appStage.activeAppZoomable = false
							cur.appStage.activeAppWidth = 0
						}
						remoteDesktopForgetApp(cur, pid)
					})
					return
				}
				var askingWin *kongd.RemoteHostWindow
				if wErr == nil {
					for i := range winOut.Windows {
						if winOut.Windows[i].PID == pid && winOut.Windows[i].Asking {
							wCopy := winOut.Windows[i]
							askingWin = &wCopy
							break
						}
					}
				}
				if askingWin != nil {
					answeredAt = time.Time{}
					if askingWin.ID != askedID {
						askedID = askingWin.ID
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.appLib.appModeHome {
								cur.appLib.appModeHome = false
								a.syncRemoteDesktopNativeInteraction()
							}
							a.remoteDesktopShowToast(fmt.Sprintf(tx.RemoteDesktopAppDialogToast(), appName))
						})
					}
					continue
				}
				if askedID != 0 {
					if answeredAt.IsZero() {
						answeredAt = time.Now()
					}
					if time.Since(answeredAt) >= 2*time.Second {
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							delete(cur.appStage.appQuittingPIDs, pid)
						})
						return
					}
					continue
				}
				if time.Now().After(deadline) {
					break
				}
			}
			// Snug DeskSet.watchQuit: after 10s without exit, offer Force Quit in NoticeBanner
			// and keep checking for 60s in case a large app finishes exiting on its own.
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, pid)
				remoteDesktopSetAppNotice(
					cur,
					"quit_stalled",
					fmt.Sprintf(tx.RemoteDesktopAppNoticeQuitStalled(), appName),
					tx.RemoteDesktopAppNoticeQuitStalledDetail(),
					pid,
					appName,
				)
			})
			followUntil := time.Now().Add(60 * time.Second)
			for time.Now().Before(followUntil) {
				time.Sleep(1 * time.Second)
				pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
				var appOut struct {
					Apps []kongd.RemoteHostApp `json:"apps"`
				}
				_, aErr := client.Call(pCtx, "remotehost.apps", map[string]any{}, &appOut)
				pCancel()
				if aErr != nil {
					continue
				}
				stillRunning := false
				for _, ap := range appOut.Apps {
					if ap.Running && ap.PID == pid {
						stillRunning = true
						break
					}
				}
				if !stillRunning {
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						delete(cur.appStage.appQuittingPIDs, pid)
						if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == pid {
							remoteDesktopClearAppNotice(cur)
						}
						remoteDesktopForgetApp(cur, pid)
					})
					return
				}
			}

		case "force_quit":
			time.Sleep(350 * time.Millisecond)
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, pid)
				if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == pid {
					remoteDesktopClearAppNotice(cur)
				}
				remoteDesktopForgetApp(cur, pid)
			})
			a.remoteDesktopRefreshAppLibrary()

		case "put_back":
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				a.remoteDesktopShowToast(tx.RemoteDesktopAppToastRestored())
				if cur.avDisplay.virtualDisplayOn && cur.avDisplay.virtualDisplayID != 0 && cur.client != nil &&
					cur.avDisplay.virtualBaseW > 0 && cur.avDisplay.virtualBaseH > 0 &&
					(absInt(cur.avDisplay.virtualDisplayW-cur.avDisplay.virtualBaseW) > 8 || absInt(cur.avDisplay.virtualDisplayH-cur.avDisplay.virtualBaseH) > 8) {
					cur.avDisplay.virtualResizeGen++
					rGen := cur.avDisplay.virtualResizeGen
					a.remoteDesktopResizeVirtualDisplay(cur.gen, rGen, cur.avDisplay.virtualBaseW, cur.avDisplay.virtualBaseH)
				}
			})
			time.Sleep(350 * time.Millisecond)
			a.remoteDesktopRefreshAppLibrary()
		}
	}()
}

func (a *app) remoteDesktopRestoreAppWindows(showToast bool) {
	st := a.remoteDesktopState()
	st.appLib.appModeUsed = false
	st.appLib.activeAppWindow = nil
	if showToast {
		a.remoteDesktopShowToast(a.msg().RemoteDesktopAppToastRestored())
	}
	if st.client == nil {
		a.invalidateAllWindows()
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
	}()
}

// Snug CropGeometry (1:1 port of SnugCore/Screens/CropGeometry.swift):
// normalized 0..1 selection rect, 8 interactive handles (4 corners + 4 edges),
// aspect-fitted preview calculation, and lossless PNG cropping.
type rdCropHandle int

const (
	rdCropHandleNone rdCropHandle = iota
	rdCropHandleTopLeft
	rdCropHandleTop
	rdCropHandleTopRight
	rdCropHandleLeft
	rdCropHandleRight
	rdCropHandleBottomLeft
	rdCropHandleBottom
	rdCropHandleBottomRight
)

type rdCropRect struct {
	X, Y, W, H float64
}

func rdCropFittedRect(imgW, imgH float64, area rdCropRect) rdCropRect {
	if imgW <= 0 || imgH <= 0 || area.W <= 0 || area.H <= 0 {
		return rdCropRect{}
	}
	scale := math.Min(area.W/imgW, area.H/imgH)
	w := imgW * scale
	h := imgH * scale
	return rdCropRect{
		X: area.X + (area.W-w)*0.5,
		Y: area.Y + (area.H-h)*0.5,
		W: w,
		H: h,
	}
}

func rdCropUnitRect(r, shown rdCropRect) rdCropRect {
	if shown.W <= 0 || shown.H <= 0 {
		return rdCropRect{X: 0, Y: 0, W: 1, H: 1}
	}
	return rdCropRect{
		X: (r.X - shown.X) / shown.W,
		Y: (r.Y - shown.Y) / shown.H,
		W: r.W / shown.W,
		H: r.H / shown.H,
	}
}

func rdCropViewRect(unit, shown rdCropRect) rdCropRect {
	return rdCropRect{
		X: shown.X + unit.X*shown.W,
		Y: shown.Y + unit.Y*shown.H,
		W: unit.W * shown.W,
		H: unit.H * shown.H,
	}
}

func rdCropPixelRect(unit rdCropRect, imgW, imgH int) image.Rectangle {
	if imgW <= 0 || imgH <= 0 {
		return image.Rectangle{}
	}
	x0 := math.Max(0, math.Min(1, unit.X))
	y0 := math.Max(0, math.Min(1, unit.Y))
	x1 := math.Max(0, math.Min(1, unit.X+unit.W))
	y1 := math.Max(0, math.Min(1, unit.Y+unit.H))
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	minX := int(math.Round(x0 * float64(imgW)))
	minY := int(math.Round(y0 * float64(imgH)))
	maxX := int(math.Round(x1 * float64(imgW)))
	maxY := int(math.Round(y1 * float64(imgH)))
	if maxX > imgW {
		maxX = imgW
	}
	if maxY > imgH {
		maxY = imgH
	}
	if maxX <= minX || maxY <= minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

func rdCropHitHandle(px, py float64, sel rdCropRect, radius float64) rdCropHandle {
	if px < sel.X-radius || px > sel.X+sel.W+radius || py < sel.Y-radius || py > sel.Y+sel.H+radius {
		return rdCropHandleNone
	}
	nearer := func(v, lo, hi float64) int {
		dLo := math.Abs(v - lo)
		dHi := math.Abs(v - hi)
		if math.Min(dLo, dHi) > radius {
			return 0
		}
		if dLo <= dHi {
			return -1
		}
		return 1
	}
	hx := nearer(px, sel.X, sel.X+sel.W)
	hy := nearer(py, sel.Y, sel.Y+sel.H)
	switch {
	case hx == -1 && hy == -1:
		return rdCropHandleTopLeft
	case hx == 1 && hy == -1:
		return rdCropHandleTopRight
	case hx == -1 && hy == 1:
		return rdCropHandleBottomLeft
	case hx == 1 && hy == 1:
		return rdCropHandleBottomRight
	case hx == -1 && hy == 0:
		return rdCropHandleLeft
	case hx == 1 && hy == 0:
		return rdCropHandleRight
	case hx == 0 && hy == -1:
		return rdCropHandleTop
	case hx == 0 && hy == 1:
		return rdCropHandleBottom
	default:
		return rdCropHandleNone
	}
}

func rdCropResize(start rdCropRect, handle rdCropHandle, dx, dy float64, bounds rdCropRect, minSide float64) rdCropRect {
	minX := start.X
	maxX := start.X + start.W
	minY := start.Y
	maxY := start.Y + start.H
	if minSide > bounds.W {
		minSide = bounds.W
	}
	if minSide > bounds.H {
		minSide = bounds.H
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleLeft, rdCropHandleBottomLeft:
		minX = math.Min(math.Max(start.X+dx, bounds.X), maxX-minSide)
	case rdCropHandleTopRight, rdCropHandleRight, rdCropHandleBottomRight:
		maxX = math.Max(math.Min(start.X+start.W+dx, bounds.X+bounds.W), minX+minSide)
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleTop, rdCropHandleTopRight:
		minY = math.Min(math.Max(start.Y+dy, bounds.Y), maxY-minSide)
	case rdCropHandleBottomLeft, rdCropHandleBottom, rdCropHandleBottomRight:
		maxY = math.Max(math.Min(start.Y+start.H+dy, bounds.Y+bounds.H), minY+minSide)
	}
	return rdCropRect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

func rdCropPNG(src image.Image, unit rdCropRect) ([]byte, error) {
	if src == nil {
		return nil, fmt.Errorf("no source image")
	}
	b := src.Bounds()
	rect := rdCropPixelRect(unit, b.Dx(), b.Dy())
	if rect.Empty() {
		return nil, fmt.Errorf("empty crop selection")
	}
	rect = rect.Add(b.Min)
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func remoteDesktopDismissAppScreenshot(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appShot.appShotGen++
	st.appShot.appShotPNG = nil
	st.appShot.appShotImg = nil
	st.appShot.appShotBmp = nil
	st.appShot.appShotW = 0
	st.appShot.appShotH = 0
	st.appShot.appShotCropping = false
	st.appShot.appShotNotice = ""
	st.appShot.appShotNoticeIsErr = false
	st.appShot.appShotDragHandle = rdCropHandleNone
}

func (a *app) remoteDesktopScheduleShotExpire(gen, shotGen uint64, dur time.Duration) {
	go func() {
		time.Sleep(dur)
		a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
				return
			}
			remoteDesktopDismissAppScreenshot(cur)
		})
	}()
}

// remoteDesktopTakeLosslessSnapshot implements Snug Screenshots.take:
// captures the placed window at native Retina resolution via remotehost.window.snapshot
// (copying the full PNG to Mac pasteboard immediately), then floats Snug's 5-second
// thumbnail preview ("Tap to crop") above the Home Bar.
func (a *app) remoteDesktopTakeLosslessSnapshot() {
	st := a.remoteDesktopState()
	if st.appShot.appShotCropping {
		return
	}
	tx := a.msg()
	if a.remoteDesktopIsAppMode(st) && st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.PID > 0 && st.appLib.activeAppWindow.ID != 0 && st.client != nil {
		client := st.client
		gen := st.gen
		pid := st.appLib.activeAppWindow.PID
		wid := st.appLib.activeAppWindow.ID
		st.appShot.appShotGen++
		shotGen := st.appShot.appShotGen
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var out struct {
				PNG []byte `json:"png"`
			}
			_, err := client.Call(ctx, "remotehost.window.snapshot", map[string]any{
				"window_id": wid,
			}, &out)
			if err != nil {
				// Graceful fallback for older hosts without remotehost.window.snapshot.
				_, fbErr := client.Call(ctx, "remotehost.window.action", map[string]any{
					"pid":       pid,
					"window_id": wid,
					"action":    "snapshot",
				}, nil)
				a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
						return
					}
					if fbErr != nil {
						cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
						cur.appShot.appShotNoticeIsErr = true
						a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
						return
					}
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShot.appShotNoticeIsErr = false
					a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
				})
				return
			}
			img, decErr := png.Decode(bytes.NewReader(out.PNG))
			a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
					return
				}
				if decErr != nil || img == nil {
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShot.appShotNoticeIsErr = false
					a.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
					return
				}
				cur.appShot.appShotPNG = out.PNG
				cur.appShot.appShotImg = img
				cur.appShot.appShotBmp = ui.NewBitmap(img)
				cur.appShot.appShotW = img.Bounds().Dx()
				cur.appShot.appShotH = img.Bounds().Dy()
				cur.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
				cur.appShot.appShotCropping = false
				cur.appShot.appShotNotice = ""
				cur.appShot.appShotNoticeIsErr = false
				a.remoteDesktopScheduleShotExpire(gen, shotGen, 5*time.Second)
			})
		}()
		return
	}
	if st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" {
		a.remoteDesktopSendKeyTap("3", "cmd", "ctrl", "shift")
	}
	a.remoteDesktopShowToast(tx.RemoteDesktopAppSnapshotCopied())
}

// remoteDesktopFinishAppCrop implements Snug Screenshots.finishCrop: crops the
// lossless PNG by the normalized selection rect, replaces the Mac pasteboard
// image via the live stream, and shows Snug's 3-second "Selection copied" pill.
func (a *app) remoteDesktopFinishAppCrop() {
	st := a.remoteDesktopState()
	if !st.appShot.appShotCropping || st.appShot.appShotImg == nil {
		return
	}
	tx := a.msg()
	cropped, err := rdCropPNG(st.appShot.appShotImg, st.appShot.appShotCropRect)
	st.appShot.appShotGen++
	shotGen := st.appShot.appShotGen
	st.appShot.appShotCropping = false
	st.appShot.appShotPNG = nil
	st.appShot.appShotImg = nil
	st.appShot.appShotBmp = nil
	st.appShot.appShotDragHandle = rdCropHandleNone
	if err != nil || len(cropped) == 0 {
		st.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
		st.appShot.appShotNoticeIsErr = true
		a.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
		a.invalidateAllWindows()
		return
	}
	if st.stream != nil && st.leaseID != "" {
		stream := st.stream
		leaseID := st.leaseID
		go func() {
			_ = stream.SetClipboardImage(leaseID, cropped)
		}()
	}
	st.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCropped()
	st.appShot.appShotNoticeIsErr = false
	a.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
	a.invalidateAllWindows()
}

// renderRDSnugScreenshotOverlays renders Snug's floating screenshot thumbnail
// (above left of Home Bar), 3s result pill, or full-screen 8-handle CropView.
func (a *app) renderRDSnugScreenshotOverlays(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, safeTop, safeRight, safeBottom, safeLeft float32) {
	st := a.remoteDesktopState()
	if st.appShot.appShotCropping && st.appShot.appShotBmp != nil {
		a.renderRDSnugCropView(c, p, tx, st, safeTop, safeRight, safeBottom, safeLeft)
		return
	}
	botOffset := max(float32(52), safeBottom+48)
	if st.appShot.appShotBmp != nil {
		// Snug ScreenshotThumbnail: floating dark rounded card above left of Home Bar (5s).
		thumbBtn := ui.ButtonBase(c.Key("rd-snug-shot-thumb")).Absolute().
			Left(max(12, safeLeft+12)).Bottom(botOffset).
			Padding(8, 12, 8, 8).Radius(14).
			Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5)).
			Label(tx.RemoteDesktopAppSnapshotTapToCrop())
		thumbBtn.Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(44, 44).Radius(8).Clip().Background(ui.Hex("#000000")).Shrink(0).Children(func() {
					ui.Image(c, st.appShot.appShotBmp).Fill().Fit(ui.Cover)
				})
				ui.Column(c).Gap(2).AlignItems(ui.Start).Children(func() {
					ui.Text(c, tx.RemoteDesktopAppSnapshotCopied()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					ui.Text(c, tx.RemoteDesktopAppSnapshotTapToCrop()).FontSize(11.5).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine()
				})
			})
		})
		thumbBtn.OnClick(func() {
			playTouchHapticSelection(c)
			st.appShot.appShotGen++ // stop 5s auto-expire while cropping
			st.appShot.appShotCropping = true
			st.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
			st.appShot.appShotDragHandle = rdCropHandleNone
			a.invalidateAllWindows()
		})
		return
	}
	if st.appShot.appShotNotice != "" {
		ui.Row(c.Key("rd-snug-shot-notice")).Absolute().Left(16).Right(16).Bottom(botOffset).Justify(ui.Center).Children(func() {
			dotCol := p.Success
			if st.appShot.appShotNoticeIsErr {
				dotCol = p.Danger
			}
			ui.Row(c).Padding(9, 14).Gap(8).Radius(14).AlignItems(ui.Center).
				Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(c, st.appShot.appShotNotice).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
		})
	}
}

func (a *app) renderRDSnugCropView(c *ui.Context, p uiPalette, tx locales.Messages, st *remoteDesktopState, safeTop, safeRight, safeBottom, safeLeft float32) {
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	topBarH := max(float32(52), safeTop+44)
	margin := float32(22)
	area := rdCropRect{
		X: float64(max(margin, safeLeft+margin)),
		Y: float64(topBarH + 8),
		W: float64(max(40, viewW-max(margin, safeLeft+margin)-max(margin, safeRight+margin))),
		H: float64(max(40, viewH-topBarH-8-max(margin, safeBottom+margin))),
	}
	shown := rdCropFittedRect(float64(st.appShot.appShotW), float64(st.appShot.appShotH), area)
	st.appShot.appShotShownRect = shown
	sel := rdCropViewRect(st.appShot.appShotCropRect, shown)

	ui.Box(c.Key("rd-snug-crop-root")).Absolute().Fill().Background(ui.Hex("#000000")).Children(func() {
		// Drag-handle & background input sink sits behind the top bar so Cancel/Done remain clickable.
		ui.Box(c.Key("rd-crop-gesture")).Absolute().Fill().HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				h := rdCropHitHandle(float64(ev.X), float64(ev.Y), sel, 34)
				if h != rdCropHandleNone {
					st.appShot.appShotDragHandle = h
					st.appShot.appShotDragStart = sel
					st.appShot.appShotDragOriginX = ev.X
					st.appShot.appShotDragOriginY = ev.Y
					return true
				}
				return true
			case ui.InputPointerMove:
				if st.appShot.appShotDragHandle == rdCropHandleNone {
					return false
				}
				dx := float64(ev.X - st.appShot.appShotDragOriginX)
				dy := float64(ev.Y - st.appShot.appShotDragOriginY)
				moved := rdCropResize(st.appShot.appShotDragStart, st.appShot.appShotDragHandle, dx, dy, st.appShot.appShotShownRect, 44)
				st.appShot.appShotCropRect = rdCropUnitRect(moved, st.appShot.appShotShownRect)
				a.invalidateAllWindows()
				return true
			case ui.InputPointerUp:
				if st.appShot.appShotDragHandle != rdCropHandleNone {
					st.appShot.appShotDragHandle = rdCropHandleNone
					return true
				}
			}
			return false
		})
		// Fitted full screenshot image.
		ui.Box(c.Key("rd-crop-img")).Absolute().
			Left(float32(shown.X)).Top(float32(shown.Y)).
			Size(float32(shown.W), float32(shown.H)).Children(func() {
			ui.Image(c, st.appShot.appShotBmp).Fill().Fit(ui.FillBox)
		})

		// 4 dimmed surround masks outside selection rect (Snug CropView 0.55 black).
		dim := ui.RGBA(0, 0, 0, 0.56)
		sx, sy, sw, sh := float32(sel.X), float32(sel.Y), float32(sel.W), float32(sel.H)
		if sy > 0 {
			ui.Box(c).Absolute().Left(0).Top(0).Size(viewW, sy).Background(dim)
		}
		if botY := sy + sh; botY < viewH {
			ui.Box(c).Absolute().Left(0).Top(botY).Size(viewW, viewH-botY).Background(dim)
		}
		if sx > 0 {
			ui.Box(c).Absolute().Left(0).Top(sy).Size(sx, sh).Background(dim)
		}
		if rightX := sx + sw; rightX < viewW {
			ui.Box(c).Absolute().Left(rightX).Top(sy).Size(viewW-rightX, sh).Background(dim)
		}

		// Crisp white selection outline + 8 corner/edge drag handles (Snug CropView.handles).
		ui.Box(c.Key("rd-crop-border")).Absolute().Left(sx).Top(sy).Size(sw, sh).
			Border(1.5, ui.RGBA(255, 255, 255, 0.9))

		arm := min(float32(20), min(sw/3, sh/3))
		thick := float32(3.5)
		white := ui.Hex("#FFFFFF")
		// 4 L-shaped corners.
		ui.Box(c).Absolute().Left(sx-1).Top(sy-1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy-1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-arm+1).Top(sy-1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy-1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+sh-thick+1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+sh-arm+1).Size(thick, arm).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-arm+1).Top(sy+sh-thick+1).Size(arm, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy+sh-arm+1).Size(thick, arm).Radius(1.5).Background(white)
		// 4 edge midpoint ticks.
		tick := min(float32(20), sw/4)
		ui.Box(c).Absolute().Left(sx+(sw-tick)/2).Top(sy-1).Size(tick, thick).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+(sw-tick)/2).Top(sy+sh-thick+1).Size(tick, thick).Radius(1.5).Background(white)
		tickV := min(float32(20), sh/4)
		ui.Box(c).Absolute().Left(sx-1).Top(sy+(sh-tickV)/2).Size(thick, tickV).Radius(1.5).Background(white)
		ui.Box(c).Absolute().Left(sx+sw-thick+1).Top(sy+(sh-tickV)/2).Size(thick, tickV).Radius(1.5).Background(white)

		// Top bar: Cancel (left) and Done (right).
		ui.Row(c.Key("rd-crop-topbar")).Absolute().Left(0).Right(0).Top(0).Height(topBarH).
			Padding(max(8, safeTop+4), max(16, safeRight+16), 4, max(16, safeLeft+16)).
			AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("rd-crop-cancel")).Height(36).Padding(0, 12).Radius(10).Center().
				Label(tx.RemoteDesktopAppConfirmCancel())
			cancelBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppConfirmCancel()).FontSize(15).FontWeight(500).TextColor(white).SingleLine()
			})
			cancelBtn.OnClick(func() {
				playTouchHapticLight(c)
				st.appShot.appShotCropping = false
				st.appShot.appShotGen++
				a.remoteDesktopScheduleShotExpire(st.gen, st.appShot.appShotGen, 5*time.Second)
				a.invalidateAllWindows()
			})

			ui.Box(c).Grow(1)

			doneBtn := ui.ButtonBase(c.Key("rd-crop-done")).Height(36).Padding(0, 14).Radius(10).Center().
				Background(p.Accent).Label(tx.RemoteDesktopAppSnapshotCropDone())
			doneBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppSnapshotCropDone()).FontSize(15).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			})
			doneBtn.OnClick(func() {
				playTouchHapticSelection(c)
				a.remoteDesktopFinishAppCrop()
			})
		})
	})
}
